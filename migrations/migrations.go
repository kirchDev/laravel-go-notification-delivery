// Package migrations creates the two tables the delivery package stores its
// inbox and its preferences in.
//
// The migrations carry the names, tables, columns and indexes of the PHP
// package kirchdev/laravel-notification-delivery for the same settings, so an
// application in either language can migrate a shared database first and the
// other finds the migrations recorded.
//
// The table names, the morph key column and the key types are baked into the
// schema when the migrations run, which is why [For] takes them as [Settings]
// rather than reading them later. The delivery package registers For with the
// application's settings; [All] is the list for the default settings.
package migrations

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

// KeyType is the column type of a key: an auto-incrementing integer, a UUID
// or a ULID.
type KeyType string

const (
	// ID is an unsigned big integer, auto-incrementing as a primary key.
	ID KeyType = "id"
	// UUID is a UUID column.
	UUID KeyType = "uuid"
	// ULID is a 26-character ULID column.
	ULID KeyType = "ulid"
)

// Valid reports whether k is one of the three supported key types.
func (k KeyType) Valid() bool {
	return k == ID || k == UUID || k == ULID
}

// Settings are the parts of the schema an application chooses before it
// migrates.
type Settings struct {
	// NotificationsTable holds the inbox. It is deliberately not called
	// "notifications", which Laravel's own database channel claims.
	NotificationsTable string
	// PreferencesTable holds each recipient's channel preferences.
	PreferencesTable string
	// MorphKey is the column holding the recipient's key. The type column
	// beside it is always notifiable_type.
	MorphKey string
	// PrimaryKey is the key type of both tables' id column.
	PrimaryKey KeyType
	// MorphKeyType is the key type of the models that receive notifications.
	MorphKeyType KeyType
}

// Defaults returns the settings an application gets when it changes nothing.
func Defaults() Settings {
	return Settings{
		NotificationsTable: "delivered_notifications",
		PreferencesTable:   "notification_preferences",
		MorphKey:           "notifiable_id",
		PrimaryKey:         ID,
		MorphKeyType:       ID,
	}
}

// All is the package's migrations for the default settings.
var All = For(Defaults())

// For returns the package's migrations for s, in the order they run.
//
// The names keep the sentinel date the PHP package's migration files carry,
// so both packages record the same names in a shared migrations table. A new
// migration takes the next sequence number; renaming one that has shipped
// makes it run a second time.
func For(s Settings) []db.Migration {
	return []db.Migration{
		{Name: "0001_01_01_000001_create_delivered_notifications_table", Run: s.createDeliveredNotifications},
		{Name: "0001_01_01_000002_create_notification_preferences_table", Run: s.createNotificationPreferences},
		{Name: "0001_01_01_000003_add_bypass_suppression_to_notification_preferences_table", Run: s.addBypassSuppression},
	}
}

func (s Settings) createDeliveredNotifications(ctx context.Context) error {
	return schema.Create(ctx, s.NotificationsTable, func(table *schema.Blueprint) {
		primaryKey(table, s.PrimaryKey)

		// No foreign key on the recipient: it is polymorphic, and deliberately
		// not a user_id, because an invitation sent to an address without an
		// account still needs a row.
		table.String("notifiable_type")
		keyColumn(table, s.MorphKey, s.MorphKeyType)

		table.String("type").Index()
		table.JSON("payload")
		table.Timestamp("read_at").Nullable()
		table.Timestamps()

		// The bell: the unread count and the list, both scoped to one
		// recipient. The index names are fixed rather than derived from the
		// table, so a renamed table keeps the names a shared database expects.
		table.Index("notifiable_type", s.MorphKey, "read_at").Name("delivered_notifications_inbox_index")
		table.Index("notifiable_type", s.MorphKey, "created_at").Name("delivered_notifications_recent_index")
	})
}

func (s Settings) createNotificationPreferences(ctx context.Context) error {
	return schema.Create(ctx, s.PreferencesTable, func(table *schema.Blueprint) {
		primaryKey(table, s.PrimaryKey)

		table.String("notifiable_type")
		keyColumn(table, s.MorphKey, s.MorphKeyType)

		// Either a type key ("organisation.member.invited") or a group key
		// ("group:organisation"): one prefix rather than a second schema.
		table.String("type")
		table.String("channel").Length(channelLength(s.MorphKeyType))
		table.Boolean("enabled")
		table.Timestamps()

		table.Unique("notifiable_type", s.MorphKey, "type", "channel").Name("notification_preferences_unique")
		table.Index("notifiable_type", s.MorphKey).Name("notification_preferences_notifiable_index")
	})
}

func (s Settings) addBypassSuppression(ctx context.Context) error {
	return schema.Alter(ctx, s.PreferencesTable, func(table *schema.Blueprint) {
		// NULL follows the suppression policy and true skips it. Nullable, so
		// every row stored before the column existed keeps its meaning without
		// a backfill.
		table.Boolean("bypass_suppression").Nullable().After("enabled")
	})
}

// channelLength returns the length of the preferences' channel column.
//
// MySQL allows 3072 bytes in an index and counts four for a character. Three
// columns of 255 leave notification_preferences_unique room for an integer
// key, but not for the 36 or 26 characters of a UUID or a ULID.
func channelLength(morphKey KeyType) int {
	if morphKey == ID {
		return 255
	}

	return 191
}

func primaryKey(table *schema.Blueprint, keyType KeyType) {
	switch keyType {
	case UUID:
		table.UUID("id").Primary()
	case ULID:
		table.ULID("id").Primary()
	default:
		table.ID()
	}
}

func keyColumn(table *schema.Blueprint, column string, keyType KeyType) {
	switch keyType {
	case UUID:
		table.UUID(column)
	case ULID:
		table.ULID(column)
	default:
		table.BigInteger(column).Unsigned()
	}
}
