package delivery

import (
	"context"
	"time"
)

// Decision is what the gate chain decided for one notification to one
// recipient: which channels deliver now, which are held back and for how
// long, and which were dropped.
type Decision struct {
	// Immediate channels deliver now.
	Immediate []Channel
	// Deferred channels are held back, each for its own delay.
	Deferred []Deferral
	// Dropped channels are left out.
	Dropped []Channel
}

// Deferral is one channel the suppression policy held back.
type Deferral struct {
	Channel Channel
	Delay   time.Duration
}

// Delivers reports whether channel delivers now.
func (d Decision) Delivers(channel Channel) bool {
	return containsChannel(d.Immediate, channel)
}

// Announces reports whether the delivery interrupts with a toast, as opposed
// to the bell quietly moving. The data sync happens either way; only the
// interruption is something anybody would want to switch off.
func (d Decision) Announces() bool {
	return d.Delivers(Live)
}

// Decide runs the gate chain for a notification of type t to notifiable.
//
// [Send] runs it once per recipient and uses the one decision for the inbox
// and every channel, so a policy that reads the clock can't disagree with
// itself within one send.
func Decide(ctx context.Context, notifiable any, t Type) (Decision, error) {
	d := From(ctx)
	stored, err := d.loadPreferences(ctx, notifiable)
	if err != nil {
		return Decision{}, err
	}

	return d.decide(ctx, notifiable, t, stored), nil
}

func (d *Delivery) decide(ctx context.Context, notifiable any, t Type, stored preferences) Decision {
	var decision Decision
	for _, channel := range t.Definition.Channels() {
		// Gate 1: the type knows the channel by construction here; what is
		// still open is whether this recipient can receive on it at all.
		if !channel.AvailableFor(ctx, notifiable) {
			decision.Dropped = append(decision.Dropped, channel)

			continue
		}

		// Gate 2: locked wins over everything after it. This is the inbox, a
		// notification nobody can switch off, because the alternative is
		// losing it.
		if t.Definition.IsLocked(channel) {
			decision.Immediate = append(decision.Immediate, channel)

			continue
		}

		// Gate 3: a stored row answers; no row falls back to the type's
		// default.
		preference, _ := stored.effective(t, channel)
		if !preference.Delivers() {
			decision.Dropped = append(decision.Dropped, channel)

			continue
		}

		// Gate 4: only channels that interrupt out of band are asked, and not
		// when the recipient, or the type's default, wants them always.
		if !channel.quietable || preference.BypassesSuppression() {
			decision.Immediate = append(decision.Immediate, channel)

			continue
		}
		verdict := d.policy().Decide(ctx, notifiable, t, channel)
		switch {
		case verdict.Drops():
			decision.Dropped = append(decision.Dropped, channel)
		case verdict.Defers():
			decision.Deferred = append(decision.Deferred, Deferral{Channel: channel, Delay: verdict.Delay()})
		default:
			decision.Immediate = append(decision.Immediate, channel)
		}
	}

	return decision
}

// recheck runs gates 1 to 3 for one held-back channel when its delay
// expires.
//
// The policy is deliberately not asked again. The hold already was its
// verdict; asking a second time would defer a recipient who stays present
// past the delay once more, and a second deferral has nowhere to go but a
// discard. What can still have changed is gates 1 to 3: the channel becoming
// unavailable, or the recipient switching it off.
func (d *Delivery) recheck(ctx context.Context, notifiable any, t Type, channel Channel) (bool, error) {
	if !t.Definition.Knows(channel) || !channel.AvailableFor(ctx, notifiable) {
		return false, nil
	}
	if t.Definition.IsLocked(channel) {
		return true, nil
	}
	stored, err := d.loadPreferences(ctx, notifiable)
	if err != nil {
		return false, err
	}
	preference, _ := stored.effective(t, channel)

	return preference.Delivers(), nil
}
