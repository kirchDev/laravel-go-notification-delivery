package delivery

import "slices"

// Preference is what a recipient can say about one channel: the four answers
// a settings page offers.
//
// Which of them a channel accepts follows from whether the suppression policy
// applies to it. A quietable channel has three: off, when away (the policy
// decides) and always (the policy is skipped). A channel that is never quiet
// has nothing for a policy to decide, so it has two: off and on.
//
// A preference is stored as two columns rather than one, so every reader
// that predates the bypass keeps reading the enabled column right: enabled is
// off-or-not, and bypass_suppression is true only for Always and NULL
// otherwise.
type Preference string

const (
	// Off switches the channel off.
	Off Preference = "off"
	// On switches a channel that is never quiet on.
	On Preference = "on"
	// WhenAway delivers a quietable channel subject to the suppression
	// policy.
	WhenAway Preference = "when_away"
	// Always delivers a quietable channel without asking the policy at all.
	Always Preference = "always"
)

// PreferencesFor returns the preferences channel can express.
func PreferencesFor(channel Channel) []Preference {
	if channel.quietable {
		return []Preference{Off, WhenAway, Always}
	}

	return []Preference{Off, On}
}

// AcceptedBy reports whether channel can express p.
func (p Preference) AcceptedBy(channel Channel) bool {
	return slices.Contains(PreferencesFor(channel), p)
}

// Delivers reports whether the channel is on.
func (p Preference) Delivers() bool {
	return p != Off
}

// BypassesSuppression reports whether the suppression policy is skipped.
func (p Preference) BypassesSuppression() bool {
	return p == Always
}

// storedPreference reads a stored row back as the preference it expresses on
// channel.
func storedPreference(enabled bool, bypassSuppression *bool, channel Channel) Preference {
	switch {
	case !enabled:
		return Off
	case !channel.quietable:
		return On
	case bypassSuppression != nil && *bypassSuppression:
		return Always
	default:
		return WhenAway
	}
}

// Source is the tier that answered for a channel: a row for the type, a row
// for its group, or nothing stored.
//
// A settings page needs it as well as the value: a switch that is on because
// the recipient said so and one that is on because nobody said anything look
// the same, and only the second follows the type's default when that
// changes.
type Source string

const (
	// SourceType is a row stored for the type.
	SourceType Source = "type"
	// SourceGroup is a row stored for the type's group.
	SourceGroup Source = "group"
	// SourceDefault means nothing was stored: the type's default applies.
	SourceDefault Source = "default"
)
