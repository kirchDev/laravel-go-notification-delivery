package delivery

import (
	"context"
	"fmt"

	"go.laravel.com/event"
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
func Send[N any](ctx context.Context, n Notification[N], notifiables ...N) error {
	d := From(ctx)
	for _, notifiable := range notifiables {
		if err := d.sendOne(ctx, n.Type(), notifiable, func() Payload { return n.Payload(notifiable) }, func() (notification.Messages, error) {
			return n.Messages(notifiable)
		}, n); err != nil {
			return fmt.Errorf("delivery: %T for %T: %w", n, notifiable, err)
		}
	}

	return nil
}

func (d *Delivery) sendOne(ctx context.Context, t Type, notifiable any, payload func() Payload, build func() (notification.Messages, error), original any) error {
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
		if err := notification.Send(ctx, gated, notifiable); err != nil {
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
		if err := d.hold(ctx, notifiable, t, deferral, messages, original); err != nil {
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
func (d *Delivery) hold(ctx context.Context, notifiable any, t Type, deferral Deferral, messages notification.Messages, original any) error {
	part := deferral.Channel.part(messages)
	if part.Mail == nil && len(part.Channels) == 0 {
		return nil
	}
	h, err := deferral.Channel.defer_(ctx, notifiable, part)
	if err != nil || h.empty() {
		return err
	}

	job := DeliverDeferred{
		Type:    t.Key,
		Group:   t.Group,
		Default: t.Definition.DefaultPreference(deferral.Channel),
		Locked:  t.Definition.IsLocked(deferral.Channel),
		Channel: deferral.Channel.key,
		Held:    h,
	}
	morphType, key := identify(notifiable)
	if key != nil {
		job.NotifiableType, job.NotifiableID = morphType, keyString(key)
	} else if address, ok := mailRecipient(notifiable); ok && h.Email != nil {
		// A recipient without a key can't be loaded back, so the job keeps
		// the address it is sent to. Nothing can be stored against such a
		// recipient, so there is nothing for the job to re-check either.
		job.MailTo = &address
	} else {
		// Neither loadable nor addressable later: deliver now rather than
		// lose the channel.
		return notification.Send(ctx, Gated{Notification: original, Type: t, Channels: []string{deferral.Channel.key}, messages: part}, notifiable)
	}

	_, err = queue.Delay(deferral.Delay).Dispatch(ctx, job)

	return err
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
func (g Gated) Messages(any) (notification.Messages, error) {
	return g.messages, nil
}
