package delivery

import (
	"strings"

	"go.laravel.com/broadcast"
)

// NotificationBroadcasted reports that one notification reached one
// recipient's inbox, and broadcasts it on the recipient's private channels.
//
// It is dispatched for every stored notification unless the type sets
// NoBroadcast, because it carries the data sync as well as the interruption.
// Announce on the payload separates the two: false updates the bell, true
// also shows the toast.
type NotificationBroadcasted struct {
	// Notifiable is the recipient.
	Notifiable any
	// Notification is the stored payload, with its public ID and the live
	// channel's verdict.
	Notification Payload
}

// BroadcastOn returns the recipient's private channels.
func (e NotificationBroadcasted) BroadcastOn() []broadcast.Channel {
	return privateChannels(e.Notifiable)
}

// BroadcastWith returns the payload a frontend merges into its inbox.
func (e NotificationBroadcasted) BroadcastWith() any {
	return e.Notification
}

// BroadcastAs names the event after what it is rather than where it lives,
// so the frontend listens for NotificationBroadcasted.
func (NotificationBroadcasted) BroadcastAs() string {
	return "NotificationBroadcasted"
}

// NotificationRead reports that a recipient read one notification, or all of
// them at once, and broadcasts it so a second open tab's badge stays honest.
//
// It is dispatched by [MarkAsRead] and [MarkAllAsRead], and only when a row
// actually moved. A type's NoBroadcast does not silence it: the unread count
// covers rows of every type, and marking all read spans types anyway.
//
// The count is taken at dispatch and the broadcast is queued, so a newer
// delivery's broadcast can overtake it; a listener then shows one too few
// until the next event.
type NotificationRead struct {
	// Notifiable is the recipient.
	Notifiable any
	// PublicID is the row that was read, or nil when everything was marked
	// read at once.
	PublicID *string
	// UnreadCount is the recipient's unread count after the read, so a
	// listener need not ask.
	UnreadCount int
}

// BroadcastOn returns the recipient's private channels.
func (e NotificationRead) BroadcastOn() []broadcast.Channel {
	return privateChannels(e.Notifiable)
}

// BroadcastWith returns the read row and the new count.
func (e NotificationRead) BroadcastWith() any {
	return map[string]any{"publicId": e.PublicID, "unreadCount": e.UnreadCount}
}

// BroadcastAs names the event after what it is, so the frontend listens for
// NotificationRead.
func (NotificationRead) BroadcastAs() string {
	return "NotificationRead"
}

// ChannelNames returns the private channels, without their private- prefix,
// that the package's events reach notifiable on: what its
// ReceivesBroadcastNotificationsOn method returns, a string or a []string, or
// its morph type and key joined by a dot, such as "user.1". A recipient that
// names no channel gets no broadcast.
//
// Both events go out on these channels, so a delivery and a read can never
// end up on different channels for the same recipient. An application
// authorises each with its own channel route, such as
// channel.Private("user.{id}", ...).
func ChannelNames(notifiable any) []string {
	switch named := notifiable.(type) {
	case interface{ ReceivesBroadcastNotificationsOn() string }:
		return []string{named.ReceivesBroadcastNotificationsOn()}
	case interface{ ReceivesBroadcastNotificationsOn() []string }:
		return named.ReceivesBroadcastNotificationsOn()
	}
	morphType, key := identify(notifiable)

	return []string{strings.Join([]string{morphType, keyString(key)}, ".")}
}

// ChannelName returns the first of [ChannelNames], or "" when there is none.
func ChannelName(notifiable any) string {
	names := ChannelNames(notifiable)
	if len(names) == 0 {
		return ""
	}

	return names[0]
}

func privateChannels(notifiable any) []broadcast.Channel {
	names := ChannelNames(notifiable)
	channels := make([]broadcast.Channel, len(names))
	for i, name := range names {
		channels[i] = broadcast.Private(name)
	}

	return channels
}
