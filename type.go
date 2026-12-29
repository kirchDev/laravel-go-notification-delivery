package delivery

import (
	"context"
	"slices"

	"go.laravel.com/notification"
)

// groupPrefix turns a group into a preference key. One prefix rather than a
// second schema: the preferences table's type column carries either a type
// key or a prefixed group key.
const groupPrefix = "group:"

// Group is a coarse category of types, such as "organisation", that a
// recipient can configure in one go. A row stored for the group answers for
// every type in it that has no row of its own.
type Group string

// Type is a kind of notification: the stable key it is stored and configured
// under, the group it belongs to, and what it says about its channels.
//
// The key is a contract with the database. It is written to every stored
// notification and every preference row, so renaming it orphans both.
//
//	var MemberInvited = delivery.Type{
//		Key:   "organisation.member.invited",
//		Group: "organisation",
//		Definition: delivery.Definition{
//			Locked:  []delivery.Channel{delivery.Inbox},
//			Default: []delivery.Channel{delivery.Live, delivery.Mail},
//		},
//	}
type Type struct {
	// Key identifies the type in the database, such as
	// "organisation.member.invited".
	Key string
	// Group is the category whose preference rows the type falls back to.
	// Empty means the type belongs to no group.
	Group Group
	// Definition says which channels the type knows and which are on.
	Definition Definition
}

// Target is what a preference is stored against: a [Type], the fine tier, or
// a [Group], the coarse one. An application decides which of them its
// settings page offers; refining later costs a row in the UI and no
// migration.
type Target interface {
	preferenceKey() string
}

func (t Type) preferenceKey() string { return t.Key }

func (g Group) preferenceKey() string { return groupPrefix + string(g) }

// Definition is what a type says about its channels.
type Definition struct {
	// Default channels are on unless the recipient says otherwise.
	Default []Channel
	// Locked channels are always on: the preference and the suppression
	// policy are never asked about them. Lock the inbox in every type.
	Locked []Channel
	// Available lists which channels the type offers beyond its locked and
	// always ones. Nil means the defaults, the usual case; name a channel
	// here to offer it switched off by default. A non-nil empty list offers
	// nothing beyond the locked and always channels.
	//
	// Locked channels are known whether or not this list repeats them: a list
	// that could forget one would drop the notification it exists to
	// guarantee.
	Available []Channel
	// Always channels are on and skip the suppression policy unless the
	// recipient says otherwise: a security alert that should not wait for the
	// recipient to be away. Unlike a locked channel, a stored type or group
	// row still wins. On a channel that is never quiet it is plain Default.
	Always []Channel
	// NoBroadcast switches off the [NotificationBroadcasted] event for the
	// type: a bulk send must not produce ten thousand WebSocket messages. It
	// belongs to the type, never to a recipient's preference.
	NoBroadcast bool
}

// Channels returns every channel the type knows, in the order a settings
// page shows them.
func (d Definition) Channels() []Channel {
	available := d.Available
	if available == nil {
		available = d.Default
	}

	var channels []Channel
	for _, channel := range slices.Concat(d.Locked, d.Always, available) {
		if !containsChannel(channels, channel) {
			channels = append(channels, channel)
		}
	}
	slices.SortStableFunc(channels, func(a, b Channel) int { return a.order - b.order })

	return channels
}

// Knows reports whether the type offers channel at all.
func (d Definition) Knows(channel Channel) bool {
	return containsChannel(d.Channels(), channel)
}

// IsLocked reports whether channel is always on for the type.
func (d Definition) IsLocked(channel Channel) bool {
	return containsChannel(d.Locked, channel)
}

// IsDefault reports whether channel is on for a recipient who has said
// nothing. A locked or an always channel is on by definition, whether or not
// it is also listed as a default.
func (d Definition) IsDefault(channel Channel) bool {
	return d.IsLocked(channel) || containsChannel(d.Always, channel) || containsChannel(d.Default, channel)
}

// DefaultPreference returns what a recipient who has said nothing gets on
// channel.
//
// A locked channel skips the suppression policy as well as the preference, so
// on a quietable channel it reads as [Always].
func (d Definition) DefaultPreference(channel Channel) Preference {
	switch {
	case !d.IsDefault(channel):
		return Off
	case !channel.quietable:
		return On
	case d.IsLocked(channel) || containsChannel(d.Always, channel):
		return Always
	default:
		return WhenAway
	}
}

func containsChannel(channels []Channel, channel Channel) bool {
	return slices.ContainsFunc(channels, channel.is)
}

// Notification is a notification the gate chain decides for. It is an
// ordinary notification of the notification package, whose Messages builds
// what each channel sends, plus the type it is stored and configured under
// and the payload the inbox stores.
//
// Send it with [Send]: sending it with notification.Send skips the gate chain
// and the inbox.
type Notification[N any] interface {
	notification.Notification[N]
	// Type returns the notification's type.
	Type() Type
	// Payload returns what the inbox stores and the frontend renders for
	// notifiable. It receives the same ctx as Messages, to build a URL or to
	// read a service with.
	Payload(ctx context.Context, notifiable N) Payload
}
