package delivery

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/event"
	"go.laravel.com/lang"
	"go.laravel.com/notification"
	"go.laravel.com/queue"
)

// Send delivers n to each notifiable through the channels the gate chain lets
// through:
//
//	err := delivery.Send(ctx, notifications.MemberInvited{Organisation: org}, invitee)
//
// For each recipient it runs the chain once, stores the notification in the
// inbox and dispatches [NotificationBroadcasted] when the inbox survived,
// sends the messages of every other channel that survived through the
// notification package, and dispatches a [DeliverDeferred] job for each
// channel the suppression policy held back.
//
// n's Messages builds what each channel would send; Send passes on only the
// parts of the channels that survived. A message for a channel the type does
// not know is never sent.
//
// Each recipient with a PreferredLocale() string method, as [lang.Localized]
// describes, is written to in that language, and the others in ctx's. Choose
// the language yourself with [Locale].
//
// The job of a held-back channel is tried and retried like the mail and
// notifications the framework queues. Give n a JobOptions() queue.Options
// method to choose its queue, tries, backoff, timeout, retry window and
// maximum of errors.
func Send[N any](ctx context.Context, n Notification[N], notifiables ...N) error {
	return Sender{}.Send(ctx, n, notifiables...)
}

// Sender sends notifications in a language chosen with [Locale], and queues
// what the suppression policy holds back where [OnConnection] and [OnQueue]
// say. The zero Sender sends as [Send] does.
type Sender struct {
	locale     string
	connection string
	queue      string
}

// Locale returns a [Sender] that writes every message in the language locale,
// whichever language the recipients prefer. An empty locale leaves the choice
// to the recipients:
//
//	err := delivery.Locale("es").Send(ctx, notifications.MemberInvited{Organisation: org}, invitee)
//
// A channel the suppression policy holds back keeps the language.
func Locale(locale string) Sender {
	return Sender{locale: locale}
}

// OnConnection returns a [Sender] that puts the jobs of held-back channels on
// the named queue connection. Everything else is sent as [Send] does.
func OnConnection(name string) Sender {
	return Sender{}.OnConnection(name)
}

// OnQueue returns a [Sender] that puts the jobs of held-back channels on the
// named queue, whichever queue the notification's JobOptions names.
// Everything else is sent as [Send] does.
func OnQueue(name string) Sender {
	return Sender{}.OnQueue(name)
}

// OnConnection returns a copy of s that puts the jobs of held-back channels on
// the named queue connection.
func (s Sender) OnConnection(name string) Sender {
	s.connection = name

	return s
}

// OnQueue returns a copy of s that puts the jobs of held-back channels on the
// named queue.
func (s Sender) OnQueue(name string) Sender {
	s.queue = name

	return s
}

// Send delivers n to each notifiable, as the package's [Send] does.
func (s Sender) Send[N any](ctx context.Context, n Notification[N], notifiables ...N) error {
	d := From(ctx)
	for _, notifiable := range notifiables {
		// The language covers what is written to the recipient. The gates, the
		// suppression policy and the event's listeners keep the sender's.
		localized := lang.WithLocale(ctx, cmp.Or(s.locale, preferredLocale(notifiable)))
		if err := d.sendOne(ctx, n.Type(), notifiable, s, func() Payload { return n.Payload(localized, notifiable) }, func() (notification.Messages, error) {
			return n.Messages(localized, notifiable)
		}, n); err != nil {
			return fmt.Errorf("delivery: %T for %T: %w", n, notifiable, err)
		}
	}

	return nil
}

// preferredLocale returns the language notifiable prefers, or "" when it does
// not say. A model passed by value lacks the methods of its pointer, so it is
// asked through one, as the notification package asks it.
func preferredLocale(notifiable any) string {
	if localized, ok := notifiable.(lang.Localized); ok {
		return localized.PreferredLocale()
	}
	v := reflect.ValueOf(notifiable)
	if !v.IsValid() || v.Kind() == reflect.Pointer {
		return ""
	}
	p := reflect.New(v.Type())
	p.Elem().Set(v)
	if localized, ok := p.Interface().(lang.Localized); ok {
		return localized.PreferredLocale()
	}

	return ""
}

func (d *Delivery) sendOne(ctx context.Context, t Type, notifiable any, s Sender, payload func() Payload, build func() (notification.Messages, error), original any) error {
	stored, err := d.loadPreferences(ctx, notifiable)
	if err != nil {
		return err
	}
	decision := d.decide(ctx, notifiable, t, stored)

	if decision.Delivers(Inbox) {
		if err := d.toInbox(ctx, notifiable, t, payload(), decision.Announces()); err != nil {
			return err
		}
	}

	var now notification.Messages
	var delivered []string
	var messages notification.Messages
	built := false
	for _, channel := range decision.Immediate {
		if channel.pick == nil {
			continue
		}
		if !built {
			if messages, err = build(); err != nil {
				return err
			}
			built = true
		}
		part := channel.part(messages)
		if part.Mail != nil {
			now.Mail = part.Mail
		}
		now.Channels = append(now.Channels, part.Channels...)
		delivered = append(delivered, channel.key)
	}
	if now.Mail != nil || len(now.Channels) > 0 {
		gated := Gated{Notification: original, Type: t, Channels: delivered, messages: now}
		if err := notification.Locale(s.locale).Send(ctx, gated, notifiable); err != nil {
			return err
		}
	}

	for _, deferral := range decision.Deferred {
		if deferral.Channel.defer_ == nil {
			continue
		}
		if !built {
			if messages, err = build(); err != nil {
				return err
			}
			built = true
		}
		if err := d.hold(ctx, notifiable, t, s, deferral, messages, original); err != nil {
			return err
		}
	}

	return nil
}

func (d *Delivery) toInbox(ctx context.Context, notifiable any, t Type, payload Payload, announce bool) error {
	id, ok, err := d.store(ctx, notifiable, t, payload)
	if err != nil || !ok || t.Definition.NoBroadcast {
		return err
	}

	return event.Dispatch(ctx, NotificationBroadcasted{Notifiable: notifiable, Notification: payload.forDelivery(id, announce)})
}

// hold dispatches the job that delivers one held-back channel when its delay
// expires. The channel's part is captured now, while the notification is at
// hand: a worker can rebuild the recipient from the database, but not the
// notification.
func (d *Delivery) hold(ctx context.Context, notifiable any, t Type, s Sender, deferral Deferral, messages notification.Messages, original any) error {
	part := deferral.Channel.part(messages)
	if part.Mail == nil && len(part.Channels) == 0 {
		return nil
	}
	localized := lang.WithLocale(ctx, cmp.Or(s.locale, preferredLocale(notifiable)))
	h, err := deferral.Channel.defer_(localized, notifiable, part)
	if err != nil || h.empty() {
		return err
	}

	job := DeliverDeferred{
		Type:    t.Key,
		Group:   t.Group,
		Default: t.Definition.DefaultPreference(deferral.Channel),
		Locked:  t.Definition.IsLocked(deferral.Channel),
		Channel: deferral.Channel.key,
		Locale:  s.locale,
		Options: heldOptions(ctx, original, h, deferral.Delay),
	}
	content := sealed{Held: h}
	morphType, key := identify(notifiable)
	if key != nil {
		job.NotifiableType, job.NotifiableID = morphType, keyString(key)
	} else if address, ok := mailRecipient(notifiable); ok && h.Email != nil {
		// A recipient without a key can't be loaded back, so the job keeps
		// the address it is sent to. Nothing can be stored against such a
		// recipient, so there is nothing for the job to re-check either.
		content.MailTo = &address
	} else {
		// Neither loadable nor addressable later: deliver now rather than
		// lose the channel.
		return notification.Locale(s.locale).Send(ctx, Gated{Notification: original, Type: t, Channels: []string{deferral.Channel.key}, messages: part}, notifiable)
	}

	if job.Sealed, err = content.seal(ctx); err != nil {
		return err
	}
	pending := queue.Delay(deferral.Delay)
	if s.connection != "" {
		pending = pending.OnConnection(s.connection)
	}
	if s.queue != "" {
		pending = pending.OnQueue(s.queue)
	}
	_, err = pending.Dispatch(ctx, job)

	return err
}

// heldOptions returns the queue options of the job for one held-back channel:
// those of the notification's own JobOptions method, if it has one, with the
// tries and backoff the framework gives the mail and notifications it queues
// where it sets none.
//
// It leaves out what makes a job unique or debounces it. Each recipient and
// channel has a job of its own under one job name, so either would drop
// deliveries.
func heldOptions(ctx context.Context, original any, h held, delay time.Duration) queue.Options {
	defaults := defaultOptions()
	if h.Email != nil {
		settings := config.From(ctx).Mail
		defaults.Tries, defaults.Backoff = settings.Tries, settings.Backoff
	}
	configured, ok := original.(interface{ JobOptions() queue.Options })
	if !ok {
		return defaults
	}

	own := configured.JobOptions()
	options := queue.Options{
		Queue:     own.Queue,
		Tries:     cmp.Or(own.Tries, defaults.Tries),
		Backoff:   own.Backoff,
		Timeout:   own.Timeout,
		RetryFor:  own.RetryFor,
		MaxErrors: own.MaxErrors,
	}
	if options.Backoff == nil {
		options.Backoff = defaults.Backoff
	}
	if options.RetryFor > 0 {
		// The queue counts from the dispatch, and the job waits first.
		options.RetryFor += delay
	}

	return options
}

// defaultOptions are the tries and backoff of the framework's queued
// notifications.
func defaultOptions() queue.Options {
	return queue.Options{Tries: 3, Backoff: []time.Duration{10 * time.Second, time.Minute}}
}

// Gated is the notification [Send] hands the notification package: the
// application's notification and the messages the gate chain let through.
//
// In a test with notificationtest, assert on it rather than on the
// application's own type:
//
//	sent.AssertSentTo(user, func(s notificationtest.Sent[delivery.Gated]) bool {
//		return s.Notification.Type.Key == "organisation.member.invited" && s.Mail != nil
//	})
type Gated struct {
	// Notification is the application's notification, or nil for a channel a
	// [DeliverDeferred] job delivers after its delay.
	Notification any
	// Type is the notification's type.
	Type Type
	// Channels are the keys of the channels the messages are for.
	Channels []string
	// Deferred reports a delivery a [DeliverDeferred] job made.
	Deferred bool

	messages notification.Messages
}

// Messages returns the messages the gate chain let through.
func (g Gated) Messages(context.Context, any) (notification.Messages, error) {
	return g.messages, nil
}
