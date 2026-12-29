package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/mail"
	"go.laravel.com/model"
	"go.laravel.com/notification"
	"go.laravel.com/queue"
)

// DeliverDeferred delivers one channel the suppression policy held back when
// its delay expires, or drops it.
//
// The if-unread rule lives here, and it is what makes "inbox always, toast
// when online, otherwise mail" fall out of the gates with no escalation logic
// anywhere: whoever saw the toast has read the notification by now, and
// whoever was away has not.
//
// The job carries the channel's part of the notification, rendered when it
// was held back, and loads the recipient back by its morph type and key. That
// takes the recipient's model in laravel.Options.Morphs. It delivers only the
// held-back channel, so the inbox never gets a second row.
//
// The channel's part and an address are encrypted with the application's key,
// as the framework encrypts the mail and notifications it queues: a mail can
// carry a sign-in code, and the queue and the failed jobs are read by more
// people than the mail is for.
type DeliverDeferred struct {
	// NotifiableType and NotifiableID load the recipient back.
	NotifiableType string `json:"notifiable_type,omitempty"`
	NotifiableID   string `json:"notifiable_id,omitempty"`
	// Type, Group, Default and Locked describe the type as it was when the
	// channel was held back, for a type the application no longer registers.
	Type    string     `json:"type"`
	Group   Group      `json:"group,omitempty"`
	Default Preference `json:"default"`
	Locked  bool       `json:"locked,omitempty"`
	// Channel is the held-back channel's key.
	Channel string `json:"channel"`
	// Locale is the language [Locale] chose for the send, or empty to follow
	// the recipient's.
	Locale string `json:"locale,omitempty"`
	// Options are the queue options the job was dispatched with.
	Options queue.Options `json:"options,omitzero"`
	// Sealed is the channel's part of the notification, and the address of a
	// recipient that can't be loaded back, encrypted.
	Sealed string `json:"sealed,omitempty"`
	// MailTo and Held are what Sealed holds, in the clear. Only a job queued
	// by version 0.2 or older has them.
	MailTo *mail.Address `json:"mail_to,omitempty"`
	Held   held          `json:"held,omitzero"`
}

// sealed is what [DeliverDeferred.Sealed] encrypts.
type sealed struct {
	MailTo *mail.Address `json:"mail_to,omitempty"`
	Held   held          `json:"held"`
}

func (s sealed) seal(ctx context.Context) (string, error) {
	encoded, err := json.Marshal(s)
	if err != nil {
		return "", err
	}

	return crypt.EncryptString(ctx, string(encoded))
}

// open decrypts what the job holds. A payload that can't be decrypted fails
// the job for good; an unreadable key may be fixed before the next attempt.
func (j DeliverDeferred) open(ctx context.Context) (sealed, error) {
	if j.Sealed == "" {
		return sealed{MailTo: j.MailTo, Held: j.Held}, nil
	}
	decrypted, err := crypt.DecryptString(ctx, j.Sealed)
	if errors.Is(err, crypt.ErrInvalidPayload) || errors.Is(err, crypt.ErrInvalidMAC) || errors.Is(err, crypt.ErrDecrypt) {
		return sealed{}, queue.Fail(err)
	}
	if err != nil {
		return sealed{}, err
	}
	var s sealed
	if err := json.Unmarshal([]byte(decrypted), &s); err != nil {
		return sealed{}, queue.Fail(err)
	}

	return s, nil
}

// JobName keeps queued jobs decodable when the package's import path or the
// type's name changes.
func (DeliverDeferred) JobName() string {
	return "notification-delivery:deliver-deferred"
}

// JobOptions returns the options the job was dispatched with, or the
// framework's for a job queued by version 0.2 or older, which has none.
func (j DeliverDeferred) JobOptions() queue.Options {
	if j.Options.Tries == 0 {
		return defaultOptions()
	}

	return j.Options
}

// Handle delivers the held-back channel unless the notification was read in
// the meantime, or gates 1 to 3 turn it down now.
func (j DeliverDeferred) Handle(ctx context.Context) error {
	d := From(ctx)
	t, channel, err := d.held(j)
	if err != nil {
		return err
	}
	content, err := j.open(ctx)
	if err != nil {
		return err
	}

	var notifiable any
	switch {
	case j.NotifiableID != "":
		found, err := findNotifiable(ctx, j.NotifiableType, j.NotifiableID)
		if _, gone := errors.AsType[*db.NotFoundError](err); gone {
			// The recipient is gone; there is nobody left to deliver to.
			return nil
		}
		if err != nil {
			return err
		}
		if read, err := d.wasRead(ctx, found, t); err != nil || read {
			return err
		}
		notifiable = found
	case content.MailTo != nil:
		notifiable = notification.Routes{"mail": *content.MailTo}
	default:
		return nil
	}

	if deliver, err := d.recheck(ctx, notifiable, t, channel); err != nil || !deliver {
		return err
	}
	messages, err := channel.resume(content.Held)
	if err != nil {
		return err
	}

	err = notification.Locale(j.Locale).Send(ctx, Gated{Type: t, Channels: []string{channel.key}, Deferred: true, messages: messages}, notifiable)
	if permanent(err) {
		return queue.Fail(err)
	}

	return err
}

// permanent reports whether err is a refusal that a retry can't change, such
// as a mail provider rejecting the address. The framework asks the same of the
// mail and notifications it queues.
func permanent(err error) bool {
	switch err := err.(type) {
	case interface{ Permanent() bool }:
		return err.Permanent()
	case interface{ Unwrap() error }:
		return permanent(err.Unwrap())
	case interface{ Unwrap() []error }:
		// One that may still succeed is worth the retry.
		errs := err.Unwrap()

		return len(errs) > 0 && !slices.ContainsFunc(errs, func(err error) bool { return !permanent(err) })
	}

	return false
}

// wasRead reports whether notifiable read a notification of type t.
//
// It reads the newest stored row of the type: the one this delivery created,
// unless a second notification of the same type arrived in the meantime, in
// which case reading that one answers "did they see it" just as well. A type
// that stores nothing has no row, and no row is not read.
func (d *Delivery) wasRead(ctx context.Context, notifiable any, t Type) (bool, error) {
	query, ok := d.notifications(notifiable)
	if !ok {
		return false, nil
	}
	rows, err := query.
		WhereEq("type", t.Key).
		OrderByDesc("created_at").
		OrderByDesc("id").
		Limit(1).
		Pluck[*time.Time](ctx, "read_at")
	if err != nil || len(rows) == 0 {
		return false, err
	}

	return rows[0] != nil, nil
}

// held resolves the job's type and channel: the type as the application
// registers it now, and its channel by key, from the type's own channels
// first and then from the registry. A type the application no longer
// registers is rebuilt from what the job recorded about it.
func (d *Delivery) held(j DeliverDeferred) (Type, Channel, error) {
	t, registered := d.Type(j.Type)
	var channel Channel
	found := false
	if registered {
		i := slices.IndexFunc(t.Definition.Channels(), func(c Channel) bool { return c.key == j.Channel })
		if i >= 0 {
			channel, found = t.Definition.Channels()[i], true
		}
	}
	if !found {
		channel, found = d.Channel(j.Channel)
	}
	if !found || channel.resume == nil {
		return Type{}, Channel{}, fmt.Errorf("delivery: the held-back channel %q is no longer registered", j.Channel)
	}
	if registered {
		return t, channel, nil
	}

	definition := Definition{Available: []Channel{channel}}
	switch {
	case j.Locked:
		definition.Locked = []Channel{channel}
	case j.Default == Always:
		definition.Always = []Channel{channel}
	case j.Default.Delivers():
		definition.Default = []Channel{channel}
	}

	return Type{Key: j.Type, Group: j.Group, Definition: definition}, channel, nil
}

// findNotifiable loads a recipient by its morph type and key from the models
// the application lists in laravel.Options.Morphs.
func findNotifiable(ctx context.Context, morphType, key string) (notifiable any, err error) {
	defer func() {
		// FindMorph panics when the application lists no morphs at all, a
		// setup mistake a failing job reports better than a crashed worker.
		if recovered := recover(); recovered != nil {
			notifiable, err = nil, fmt.Errorf("delivery: can't load the %s recipient %s back: list its model in laravel.Options.Morphs: %v", morphType, key, recovered)
		}
	}()

	return model.FindMorph[any](ctx, morphType, key)
}
