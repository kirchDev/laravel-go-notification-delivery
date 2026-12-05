package delivery

import (
	"context"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
)

// SuppressionPolicy is the gate chain's last gate, and the one the
// application owns: whether this is a bad moment to interrupt a recipient on
// a quietable channel.
//
// It is asked only about quietable channels the recipient has not set to
// [Always]. A policy that reads the clock or a presence table is asked once
// per send and channel, so its answer for one notification never disagrees
// with itself.
type SuppressionPolicy interface {
	Decide(ctx context.Context, notifiable any, t Type, channel Channel) Verdict
}

// Verdict is what the suppression policy decided for one channel: deliver
// now, drop it, or hold it back.
type Verdict struct {
	verdict verdict
	delay   time.Duration
}

type verdict int

const (
	sendVerdict verdict = iota
	dropVerdict
	deferVerdict
)

// SendNow delivers the channel now.
func SendNow() Verdict { return Verdict{verdict: sendVerdict} }

// Drop leaves the channel out.
func Drop() Verdict { return Verdict{verdict: dropVerdict} }

// Defer holds the channel back for delay. A job delivers it when the delay
// expires, unless the recipient read the notification by then.
//
// A delay of zero or less sends now: holding something back for no time at
// all only buys a queue round-trip and a second chance to lose it.
func Defer(delay time.Duration) Verdict {
	if delay <= 0 {
		return SendNow()
	}

	return Verdict{verdict: deferVerdict, delay: delay}
}

// Sends reports whether the channel is delivered now.
func (v Verdict) Sends() bool { return v.verdict == sendVerdict }

// Drops reports whether the channel is left out.
func (v Verdict) Drops() bool { return v.verdict == dropVerdict }

// Defers reports whether the channel is held back.
func (v Verdict) Defers() bool { return v.verdict == deferVerdict }

// Delay returns how long a deferred channel is held back, or zero.
func (v Verdict) Delay() time.Duration { return v.delay }

// NeverSuppress is the default policy: every channel the recipient wants is
// delivered now.
type NeverSuppress struct{}

// Decide sends now.
func (NeverSuppress) Decide(context.Context, any, Type, Channel) Verdict {
	return SendNow()
}

// DeviceSessionSuppression is a presence-aware policy for applications that
// track devices with `laravel-go-device-sessions`, or share a database with an
// application that does.
//
// Somebody with a device seen moments ago is looking at the application right
// now, so a quietable channel is held back long enough for them to see the
// toast and read the notification. The job that runs when the delay expires
// drops it if the notification was read by then, and sends it otherwise.
//
// It reads the devices table's last_seen_at, never a column of the users
// table: that one belongs to the application, and a policy that depended on
// it would silently never hold anything back where nobody writes it. The
// presence window, the delay and the devices table come from [Suppression].
type DeviceSessionSuppression struct{}

// Decide holds a quietable channel back while the recipient has a device
// that is not revoked and was seen within the presence window.
func (DeviceSessionSuppression) Decide(ctx context.Context, notifiable any, _ Type, channel Channel) Verdict {
	if !channel.quietable {
		return SendNow()
	}
	settings := From(ctx).cfg.Suppression
	_, key := identify(notifiable)
	if key == nil {
		return SendNow()
	}

	present, err := db.Table(settings.DevicesTable).
		WhereEq(settings.DevicesUserForeignKey, key).
		WhereNull("revoked_at").
		WhereGe("last_seen_at", date.Now(ctx).Add(-settings.PresenceWindow)).
		Exists(ctx)
	if err != nil || !present {
		// A presence lookup that fails sends rather than holds: a mail that
		// arrives while somebody is looking costs less than one that is lost.
		return SendNow()
	}

	return Defer(settings.Delay)
}
