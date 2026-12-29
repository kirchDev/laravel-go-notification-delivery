package delivery

import (
	"context"
	"strconv"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/event"
	"go.laravel.com/str"

	"github.com/kirchDev/laravel-go-notification-delivery/migrations"
)

// Stored is a notification in a recipient's inbox.
type Stored struct {
	// ID is the row's key as text: the public ID a frontend merges a live
	// message with the list by, and the one [MarkAsRead] takes.
	ID string
	// NotifiableType is the recipient's morph type.
	NotifiableType string
	// NotifiableID is the recipient's key: an integer, or a string for a UUID or
	// a ULID.
	NotifiableID any
	// Type is the notification's type key.
	Type string
	// Payload is what was stored, without a public ID or a toast verdict.
	Payload Payload
	// ReadAt is when the recipient read it, or nil while it is unread.
	ReadAt *time.Time
	// CreatedAt is when it was stored.
	CreatedAt time.Time
	// UpdatedAt is when it was last changed.
	UpdatedAt time.Time
}

// IsRead reports whether the recipient read the notification.
func (s Stored) IsRead() bool {
	return s.ReadAt != nil
}

type storedRow struct {
	ID             any              `db:"id"`
	NotifiableType string           `db:"notifiable_type"`
	NotifiableKey  any              `db:"notifiable_key"`
	Type           string           `db:"type"`
	Payload        db.JSON[Payload] `db:"payload"`
	ReadAt         *time.Time       `db:"read_at"`
	CreatedAt      *time.Time       `db:"created_at"`
	UpdatedAt      *time.Time       `db:"updated_at"`
}

func (r storedRow) stored() Stored {
	s := Stored{
		ID:             keyString(r.ID),
		NotifiableType: r.NotifiableType,
		NotifiableID:   r.NotifiableKey,
		Type:           r.Type,
		Payload:        r.Payload.V,
		ReadAt:         r.ReadAt,
	}
	// MySQL returns a UUID or a ULID as bytes when the target has no type.
	if text, ok := r.NotifiableKey.([]byte); ok {
		s.NotifiableID = string(text)
	}
	if r.CreatedAt != nil {
		s.CreatedAt = *r.CreatedAt
	}
	if r.UpdatedAt != nil {
		s.UpdatedAt = *r.UpdatedAt
	}

	return s
}

// ListOptions narrow [List].
type ListOptions struct {
	// Limit caps the number of notifications; zero or less means 20.
	Limit int
	// UnreadOnly leaves out what the recipient already read.
	UnreadOnly bool
}

// List returns notifiable's inbox, newest first. The application decides how
// to present it and owns the route: the package ships none.
func List(ctx context.Context, notifiable any, options ListOptions) ([]Stored, error) {
	d := From(ctx)
	query, ok := d.notifications(notifiable)
	if !ok {
		return []Stored{}, nil
	}
	limit := options.Limit
	if limit <= 0 {
		limit = 20
	}
	if options.UnreadOnly {
		query = query.WhereNull("read_at")
	}

	rows, err := query.
		Select("id", "notifiable_type", d.cfg.NotifiableMorphKey+" as notifiable_key", "type", "payload", "read_at", "created_at", "updated_at").
		OrderByDesc("created_at").
		OrderByDesc("id").
		Limit(limit).
		Get[storedRow](ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Stored, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.stored())
	}

	return out, nil
}

// CountUnread returns the number on the bell. It is its own query because it
// is asked for on nearly every page, and loading the list to count it is the
// mistake it exists to prevent.
func CountUnread(ctx context.Context, notifiable any) (int, error) {
	query, ok := From(ctx).notifications(notifiable)
	if !ok {
		return 0, nil
	}

	return query.WhereNull("read_at").Count(ctx)
}

// MarkAsRead marks one notification read and reports whether it moved.
//
// It is scoped to notifiable, so an ID arriving from a request can't reach
// another recipient's row. It returns false for an unknown ID and for one
// that was already read, whose read time stays put. Only a row that moved
// dispatches [NotificationRead], so a repeated click broadcasts nothing.
func MarkAsRead(ctx context.Context, notifiable any, id string) (bool, error) {
	d := From(ctx)
	query, ok := d.notifications(notifiable)
	if !ok {
		return false, nil
	}
	key, ok := d.rowKey(id)
	if !ok {
		return false, nil
	}

	now := date.Now(ctx)
	moved, err := query.WhereEq("id", key).WhereNull("read_at").Update(ctx, db.Values{"read_at": now, "updated_at": now})
	if err != nil || moved == 0 {
		return false, err
	}

	return true, announceRead(ctx, notifiable, &id)
}

// MarkAllAsRead marks everything unread as read and returns how many rows
// moved.
//
// It is one UPDATE rather than a loop: marking all read is pressed on an
// inbox with hundreds of rows. It dispatches one [NotificationRead] without a
// public ID when at least one row moved, and nothing otherwise.
func MarkAllAsRead(ctx context.Context, notifiable any) (int, error) {
	query, ok := From(ctx).notifications(notifiable)
	if !ok {
		return 0, nil
	}

	now := date.Now(ctx)
	moved, err := query.WhereNull("read_at").Update(ctx, db.Values{"read_at": now, "updated_at": now})
	if err != nil || moved == 0 {
		return 0, err
	}

	return int(moved), announceRead(ctx, notifiable, nil)
}

func announceRead(ctx context.Context, notifiable any, id *string) error {
	unread, err := CountUnread(ctx, notifiable)
	if err != nil {
		return err
	}

	return event.Dispatch(ctx, NotificationRead{Notifiable: notifiable, PublicID: id, UnreadCount: unread})
}

// notifications returns the inbox query scoped to notifiable, or false for a
// notifiable that has nothing stored against it.
func (d *Delivery) notifications(notifiable any) (*db.Query, bool) {
	return d.scoped(d.cfg.Tables.Notifications, notifiable)
}

func (d *Delivery) scoped(table string, notifiable any) (*db.Query, bool) {
	morphType, key := identify(notifiable)
	if key == nil {
		return nil, false
	}

	return db.Table(table).WhereEq("notifiable_type", morphType).WhereEq(d.cfg.NotifiableMorphKey, key), true
}

// rowKey turns a public ID back into the key it was made from. An integer
// key that does not parse matches no row.
func (d *Delivery) rowKey(id string) (any, bool) {
	if d.cfg.Keys.Primary != migrations.ID {
		return id, id != ""
	}
	key, err := strconv.ParseInt(id, 10, 64)

	return key, err == nil
}

// newRowValues adds a fresh key to values for a table whose keys the
// application, not the database, assigns.
func (d *Delivery) insert(ctx context.Context, table string, values db.Values) (string, error) {
	switch d.cfg.Keys.Primary {
	case migrations.UUID:
		values["id"] = str.UUID7()
	case migrations.ULID:
		values["id"] = str.ULID()
	default:
		id, err := db.Table(table).InsertGetID(ctx, values)

		return strconv.FormatInt(id, 10), err
	}

	return values["id"].(string), db.Table(table).Insert(ctx, values)
}

// store writes one notification to notifiable's inbox and returns its public
// ID, or false for a notifiable that has nothing to store against: an
// on-demand route or an unsaved model, deliverable by mail but not storable.
func (d *Delivery) store(ctx context.Context, notifiable any, t Type, payload Payload) (string, bool, error) {
	morphType, key := identify(notifiable)
	if key == nil {
		return "", false, nil
	}
	encoded, err := payload.stored()
	if err != nil {
		return "", false, err
	}

	now := date.Now(ctx)
	id, err := d.insert(ctx, d.cfg.Tables.Notifications, db.Values{
		"notifiable_type":        morphType,
		d.cfg.NotifiableMorphKey: key,
		"type":                   t.Key,
		"payload":                string(encoded),
		"created_at":             now,
		"updated_at":             now,
	})
	if err != nil {
		return "", false, err
	}

	return id, true, nil
}
