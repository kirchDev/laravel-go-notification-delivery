package delivery

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"go.laravel.com/date"
	"go.laravel.com/db"
)

// stored rows are keyed by preference key and channel.
type rowKey struct{ target, channel string }

type preferenceRow struct {
	Type              string `db:"type"`
	Channel           string `db:"channel"`
	Enabled           bool   `db:"enabled"`
	BypassSuppression *bool  `db:"bypass_suppression"`
}

// preferences are one recipient's stored rows, loaded with one query and
// read for every type and channel of one send or one settings page.
//
// They live for one operation and are never cached across requests: a
// settings page that saves and renders again in one request shows what it
// just stored, and a long-running worker never answers one recipient with
// another's rows.
type preferences struct {
	rows map[rowKey]preferenceRow
}

func (d *Delivery) loadPreferences(ctx context.Context, notifiable any) (preferences, error) {
	query, ok := d.scoped(d.cfg.Tables.Preferences, notifiable)
	if !ok {
		// Nothing was ever stored against an unsaved or non-model notifiable,
		// so there is no query to waste on finding that out.
		return preferences{}, nil
	}
	rows, err := query.Select("type", "channel", "enabled", "bypass_suppression").Get[preferenceRow](ctx)
	if err != nil {
		return preferences{}, err
	}
	p := preferences{rows: make(map[rowKey]preferenceRow, len(rows))}
	for _, row := range rows {
		p.rows[rowKey{row.Type, row.Channel}] = row
	}

	return p, nil
}

// row returns the one stored row that answers for t and channel.
//
// A row for the type wins, a row for its group answers otherwise, and no row
// is undecided rather than off: the caller falls back to the type's default,
// which is what lets a new type take effect for every existing recipient with
// no backfill. Resolution is row-wise, never per column, so a type row set to
// WhenAway puts a channel back under the policy even when its group row says
// Always.
func (p preferences) row(t Type, channel Channel) (preferenceRow, Source) {
	if row, ok := p.rows[rowKey{t.preferenceKey(), channel.key}]; ok {
		return row, SourceType
	}
	if t.Group != "" {
		if row, ok := p.rows[rowKey{t.Group.preferenceKey(), channel.key}]; ok {
			return row, SourceGroup
		}
	}

	return preferenceRow{}, SourceDefault
}

// effective returns what applies to t and channel: the stored answer, or the
// type's default when nothing was stored.
func (p preferences) effective(t Type, channel Channel) (Preference, Source) {
	row, source := p.row(t, channel)
	if source == SourceDefault {
		return t.Definition.DefaultPreference(channel), source
	}

	return storedPreference(row.Enabled, row.BypassSuppression, channel), source
}

// PreferenceSetting is one cell of a settings page: one type on one channel.
type PreferenceSetting struct {
	// Type is the type's key.
	Type string `json:"type"`
	// Group is the type's group, or empty.
	Group Group `json:"group"`
	// Channel is the channel's key.
	Channel string `json:"channel"`
	// Preference is what applies today.
	Preference Preference `json:"preference"`
	// Locked reports a channel the type always delivers.
	Locked bool `json:"locked"`
	// Configurable reports whether the recipient may change the cell.
	Configurable bool `json:"configurable"`
	// Quietable tells the page which control to render: off, when away and
	// always for a quietable channel, off and on for the rest.
	Quietable bool `json:"quietable"`
	// Source is the tier Preference came from.
	Source Source `json:"source"`
}

// ListPreferences returns the settings grid: every registered type against
// every channel it knows, with what applies today and where that came from.
//
// A channel the recipient cannot receive on is left out rather than shown
// switched off: a push switch offered to somebody with no device registered
// is a switch that does nothing.
func ListPreferences(ctx context.Context, notifiable any) ([]PreferenceSetting, error) {
	d := From(ctx)
	stored, err := d.loadPreferences(ctx, notifiable)
	if err != nil {
		return nil, err
	}

	settings := []PreferenceSetting{}
	for _, t := range d.cfg.Types {
		for _, channel := range t.Definition.Channels() {
			if !channel.AvailableFor(ctx, notifiable) {
				continue
			}
			setting := PreferenceSetting{
				Type:      t.Key,
				Group:     t.Group,
				Channel:   channel.key,
				Locked:    t.Definition.IsLocked(channel),
				Quietable: channel.quietable,
			}
			if setting.Locked {
				setting.Preference, setting.Source = t.Definition.DefaultPreference(channel), SourceDefault
			} else {
				setting.Preference, setting.Source = stored.effective(t, channel)
				setting.Configurable = channel.configurable
			}
			settings = append(settings, setting)
		}
	}

	return settings, nil
}

// SetPreference stores notifiable's preference for channel on target, a
// [Type] or a [Group].
//
// A preference the channel cannot express is refused rather than coerced: On
// for a quietable channel would silently mean WhenAway or Always, and either
// of those on a channel the policy never asks about would store a
// distinction that does nothing.
func SetPreference(ctx context.Context, notifiable any, target Target, channel Channel, preference Preference) error {
	query, values, err := From(ctx).preferenceTarget(notifiable, target, channel, &preference)
	if err != nil {
		return err
	}

	// Both columns on every write: the row is one answer, so stepping back
	// from Always has to clear the bypass rather than leave it behind.
	var bypass *bool
	if preference.BypassesSuppression() {
		bypass = new(true)
	}
	now := date.Now(ctx)
	moved, err := query.Update(ctx, db.Values{"enabled": preference.Delivers(), "bypass_suppression": bypass, "updated_at": now})
	if err != nil || moved > 0 {
		return err
	}

	values["enabled"] = preference.Delivers()
	values["bypass_suppression"] = bypass
	values["created_at"] = now
	values["updated_at"] = now
	_, err = From(ctx).insert(ctx, From(ctx).cfg.Tables.Preferences, values)

	return err
}

// ClearPreference deletes notifiable's preference for channel on target.
//
// Clearing is not the same as storing [Off]: Off is "off", a cleared row is
// "I have no opinion, use the default". That keeps the table sparse, and lets
// a changed default reach everybody who never touched it.
func ClearPreference(ctx context.Context, notifiable any, target Target, channel Channel) error {
	query, _, err := From(ctx).preferenceTarget(notifiable, target, channel, nil)
	if err != nil {
		return err
	}
	_, err = query.Delete(ctx)

	return err
}

// preferenceTarget returns the query for the one row a preference is stored
// in, and the values that identify it for an insert. A nil preference clears
// the row.
func (d *Delivery) preferenceTarget(notifiable any, target Target, channel Channel, preference *Preference) (*db.Query, db.Values, error) {
	if !channel.configurable {
		return nil, nil, &NotConfigurableError{Channel: channel.key}
	}
	if preference != nil && !preference.AcceptedBy(channel) {
		return nil, nil, &UnacceptedPreferenceError{Channel: channel.key, Preference: *preference, Accepted: PreferencesFor(channel)}
	}
	morphType, key := identify(notifiable)
	if key == nil {
		return nil, nil, &UnsavedNotifiableError{Notifiable: fmt.Sprintf("%T", notifiable)}
	}
	query, _ := d.scoped(d.cfg.Tables.Preferences, notifiable)
	query = query.WhereEq("type", target.preferenceKey()).WhereEq("channel", channel.key)

	return query, db.Values{
		"notifiable_type":        morphType,
		d.cfg.NotifiableMorphKey: key,
		"type":                   target.preferenceKey(),
		"channel":                channel.key,
	}, nil
}

// NotConfigurableError refuses a preference for a channel a recipient may
// not switch, such as the inbox.
type NotConfigurableError struct {
	Channel string
}

func (e *NotConfigurableError) Error() string {
	return fmt.Sprintf("delivery: the %s channel is not user-configurable", e.Channel)
}

// StatusCode answers the request that asked with 422.
func (*NotConfigurableError) StatusCode() int { return http.StatusUnprocessableEntity }

// UnacceptedPreferenceError refuses a preference the channel cannot express.
type UnacceptedPreferenceError struct {
	Channel    string
	Preference Preference
	Accepted   []Preference
}

func (e *UnacceptedPreferenceError) Error() string {
	accepted := make([]string, len(e.Accepted))
	for i, p := range e.Accepted {
		accepted[i] = string(p)
	}

	return fmt.Sprintf("delivery: the %s channel accepts only %s, not %s", e.Channel, strings.Join(accepted, ", "), e.Preference)
}

// StatusCode answers the request that asked with 422.
func (*UnacceptedPreferenceError) StatusCode() int { return http.StatusUnprocessableEntity }

// UnsavedNotifiableError refuses a preference for a notifiable that has no
// key to store it against: an unsaved model, or one that is not a model.
type UnsavedNotifiableError struct {
	Notifiable string
}

func (e *UnsavedNotifiableError) Error() string {
	return fmt.Sprintf("delivery: preferences can only be stored for a saved model, not for this %s", e.Notifiable)
}

// StatusCode answers the request that asked with 422.
func (*UnsavedNotifiableError) StatusCode() int { return http.StatusUnprocessableEntity }
