package delivery

import (
	"context"
	"encoding/json"
	"fmt"

	"go.laravel.com/mail"
	"go.laravel.com/notification"
)

// Channel is a way a notification reaches its recipient: the inbox, the toast
// in an open tab, mail, or a channel the application adds, such as push.
//
// It is a value rather than a closed list so an application can add channels
// of its own with [NewChannel]. A channel knows which part of a notification's
// [notification.Messages] it delivers, so the gate chain can leave out exactly
// the parts it turned down.
type Channel struct {
	key          string
	configurable bool
	quietable    bool
	order        int
	available    func(ctx context.Context, notifiable any) bool
	pick         func(messages notification.Messages) notification.Messages
	defer_       func(ctx context.Context, notifiable any, messages notification.Messages) (held, error)
	resume       func(held held) (notification.Messages, error)
}

// held is a channel's part of a notification, stored for a deferred
// delivery: an email rendered when the notification was sent, or the
// channel's messages as JSON.
type held struct {
	Email *mail.Email `json:"email,omitempty"`
	// To are the addresses the mailable itself added beside the recipient,
	// whose own address is looked up again on delivery.
	To       []mail.Address    `json:"to,omitempty"`
	Messages []json.RawMessage `json:"messages,omitempty"`
}

func (h held) empty() bool {
	return h.Email == nil && len(h.Messages) == 0
}

// ChannelOptions describe a channel an application adds with [NewChannel].
type ChannelOptions struct {
	// Configurable lets a recipient switch the channel off.
	Configurable bool
	// Quietable puts the channel under the suppression policy: true for a
	// channel that interrupts out of band, such as push.
	Quietable bool
	// Order is the channel's column in a settings page. Lower sorts first;
	// the core channels use 0, 10 and 20.
	Order int
	// Available reports whether a recipient can receive on the channel at
	// all, such as whether they registered a device. Nil means everyone.
	Available func(ctx context.Context, notifiable any) bool
}

// NewChannel returns a channel named key that delivers the messages of type M
// in a notification's Channels, such as a push package's message type:
//
//	var WebPush = delivery.NewChannel[webpush.Message]("web_push", delivery.ChannelOptions{
//		Configurable: true,
//		Quietable:    true,
//		Order:        30,
//	})
//
// The package that sends M registers its own notification channel; this one
// only tells the gate chain how to treat it. A deferred delivery stores the
// message as JSON, so M must round-trip through encoding/json, as a queued
// notification's messages must.
func NewChannel[M any](key string, options ChannelOptions) Channel {
	return Channel{
		key:          key,
		configurable: options.Configurable,
		quietable:    options.Quietable,
		order:        options.Order,
		available:    options.Available,
		pick: func(messages notification.Messages) notification.Messages {
			var picked notification.Messages
			for _, message := range messages.Channels {
				if _, ok := message.(M); ok {
					picked.Channels = append(picked.Channels, message)
				}
			}

			return picked
		},
		defer_: func(_ context.Context, _ any, messages notification.Messages) (held, error) {
			var h held
			for _, message := range messages.Channels {
				if _, ok := message.(M); !ok {
					continue
				}
				encoded, err := json.Marshal(message)
				if err != nil {
					return held{}, fmt.Errorf("delivery: the %s message can't be held back: %w", key, err)
				}
				h.Messages = append(h.Messages, encoded)
			}

			return h, nil
		},
		resume: func(h held) (notification.Messages, error) {
			var messages notification.Messages
			for _, encoded := range h.Messages {
				var message M
				if err := json.Unmarshal(encoded, &message); err != nil {
					return notification.Messages{}, fmt.Errorf("delivery: the held-back %s message doesn't decode: %w", key, err)
				}
				messages.Channels = append(messages.Channels, message)
			}

			return messages, nil
		},
	}
}

var (
	// Inbox stores the notification and broadcasts it. It is the one channel
	// a recipient can never switch off: a store that can be switched off is
	// not a store, and the notification they switched it off for is the one
	// they come looking for later. Lock it in every type's definition.
	Inbox = Channel{key: "inbox", order: 0}

	// Live is the toast in an open tab. It delivers nothing of its own: the
	// inbox's broadcast carries the data sync either way, and Live only
	// decides whether that broadcast announces itself. Splitting it into a
	// second event would leave the bell stale for everybody who switched the
	// toast off.
	//
	// Live is not quietable. Holding back a toast for somebody whose tab is
	// open defeats the point of it; push, which interrupts through the
	// operating system, is the channel to quiet.
	Live = Channel{key: "live", configurable: true, order: 10}

	// Mail is the notification's email, the Mail field of its messages. It
	// is quietable, and available to a recipient with a mail address.
	Mail = Channel{
		key:          "mail",
		configurable: true,
		quietable:    true,
		order:        20,
		available:    hasMailAddress,
		pick: func(messages notification.Messages) notification.Messages {
			return notification.Messages{Mail: messages.Mail}
		},
		defer_: holdMail,
		resume: func(h held) (notification.Messages, error) {
			if h.Email == nil {
				return notification.Messages{}, nil
			}

			return notification.Messages{Mail: renderedMail{email: h.Email, to: h.To}}, nil
		},
	}
)

// Key returns the value stored for the channel, such as "mail".
func (c Channel) Key() string { return c.key }

// Configurable reports whether a recipient may switch the channel off.
func (c Channel) Configurable() bool { return c.configurable }

// Quietable reports whether the suppression policy applies to the channel.
func (c Channel) Quietable() bool { return c.quietable }

// Order returns the channel's column in a settings page; lower sorts first.
func (c Channel) Order() int { return c.order }

// AvailableFor reports whether notifiable can receive on the channel at all.
//
// The notification package skips a channel whose route is empty without an
// error, which is right for sending and wrong for a settings page: it would
// offer a switch that does nothing.
func (c Channel) AvailableFor(ctx context.Context, notifiable any) bool {
	return c.available == nil || c.available(ctx, notifiable)
}

func (c Channel) is(other Channel) bool {
	return c.key == other.key
}

// part returns the messages of the notification this channel delivers.
func (c Channel) part(messages notification.Messages) notification.Messages {
	if c.pick == nil {
		return notification.Messages{}
	}

	return c.pick(messages)
}

func hasMailAddress(_ context.Context, notifiable any) bool {
	_, ok := mailRecipient(notifiable)

	return ok
}

// mailRecipient returns the address notifiable receives mail at: a model's
// MailAddress, or the mail entry of an on-demand notification.Routes.
func mailRecipient(notifiable any) (mail.Address, bool) {
	var address mail.Address
	switch to := notifiable.(type) {
	case notification.Routes:
		address, _ = to["mail"].(mail.Address)
	case mail.Recipient:
		address = to.MailAddress()
	}

	return address, address.Email != ""
}

// holdMail renders the email now, while the notification's mailable is at
// hand: a worker can rebuild neither the mailable nor the notification, only
// the rendered email.
func holdMail(ctx context.Context, notifiable any, messages notification.Messages) (held, error) {
	recipient, ok := mailRecipient(notifiable)
	if messages.Mail == nil || !ok {
		return held{}, nil
	}
	email, err := mail.To(recipient).Render(ctx, messages.Mail)
	if err != nil {
		return held{}, err
	}

	// Render appends the recipient's own address to the mailable's.
	return held{Email: email, To: email.To[:len(email.To)-1]}, nil
}

// renderedMail sends an email that was rendered when the notification was
// held back. The recipient comes from the notifiable again, so an address
// that changed in the meantime is the one that receives it.
type renderedMail struct {
	email *mail.Email
	to    []mail.Address
}

func (m renderedMail) Build(context.Context) mail.Message {
	return mail.Message{
		From:        m.email.From,
		ReplyTo:     m.email.ReplyTo,
		To:          m.to,
		CC:          m.email.CC,
		BCC:         m.email.BCC,
		Subject:     m.email.Subject,
		HTML:        m.email.HTML,
		Text:        m.email.Text,
		Attachments: m.email.Attachments,
		Headers:     m.email.Headers,
		Tags:        m.email.Tags,
		Options:     m.email.Options,
	}
}
