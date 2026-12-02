// Package delivery decides, per recipient and channel, whether a notification
// is delivered now, held back, or dropped, and keeps the inbox it is stored
// in.
//
// Every notification runs through one gate chain per channel, in order, and
// each gate can stop it:
//
//  1. Can this recipient receive on the channel at all?
//  2. Is the channel locked for the type? Then deliver, skipping 3 and 4.
//  3. Did the recipient switch it off? No stored row means the type's
//     default, not off.
//  4. Does the application's [SuppressionPolicy] say this is a bad moment?
//     Asked only for quietable channels the recipient has not set to Always.
//
// The inbox is a channel like any other, locked in every type: it stores the
// notification and broadcasts it, and the live channel decides whether that
// broadcast also shows a toast. Send a notification with [Send]; read and
// manage the inbox with [List], [CountUnread], [MarkAsRead] and
// [MarkAllAsRead]; and build a settings page with [ListPreferences] and
// [SetPreference].
//
// Install the package in bootstrap/app.go:
//
//	Packages: []laravel.Package{
//		delivery.New(func(cfg *delivery.Config) {
//			cfg.Types = append(cfg.Types, notifications.MemberInvited)
//		}),
//	},
package delivery

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	"github.com/kirchDev/laravel-go-notification-delivery/migrations"
)

// Delivery is the package. Install it with laravel.Options.Packages, and
// reach it from a context with [From].
type Delivery struct {
	configure []func(cfg *Config)
	cfg       Config
	channels  []Channel
}

// Config is the package's settings. [Delivery.Register] reads them from the
// environment, then runs the functions passed to [New].
//
// Tables, NotifiableMorphKey and Keys shape the schema: set them before the
// migrations run, because the migrations write them into the tables.
type Config struct {
	// Tables names the package's two tables.
	Tables Tables
	// NotifiableMorphKey is the column holding a recipient's key in both
	// tables. NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY sets it,
	// notifiable_id by default. The type column beside it is always
	// notifiable_type.
	NotifiableMorphKey string
	// Keys are the key types of the package's tables and of the recipients.
	Keys Keys
	// Channels are every channel a settings page offers, including those no
	// notification was sent on yet. [Inbox], [Live] and [Mail] by default.
	// Where two share a key the first wins, so an application that replaces
	// a core channel lists its own first.
	Channels []Channel
	// Types are every type a settings page lists. Registration is explicit,
	// because a settings page has to show types nobody received yet.
	Types []Type
	// Suppression configures the last gate.
	Suppression Suppression
	// Prune configures notification-delivery:prune.
	Prune Prune
}

// Tables names the package's tables.
type Tables struct {
	// Notifications holds the inbox. NOTIFICATION_DELIVERY_TABLE_NOTIFICATIONS
	// sets it, delivered_notifications by default.
	Notifications string
	// Preferences holds each recipient's channel preferences.
	// NOTIFICATION_DELIVERY_TABLE_PREFERENCES sets it, notification_preferences
	// by default.
	Preferences string
}

// Keys are the key types of the package's tables and of the recipients.
type Keys struct {
	// Primary is the key type of both tables' id column: id, uuid or ulid.
	// NOTIFICATION_DELIVERY_PRIMARY_KEY_TYPE sets it, id by default.
	Primary migrations.KeyType
	// Notifiable must match the key type of the models that receive
	// notifications. NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY_TYPE sets it,
	// id by default.
	Notifiable migrations.KeyType
}

// Suppression configures the last gate of the chain.
type Suppression struct {
	// Policy decides whether a quietable channel is delivered now, held back
	// or dropped. NOTIFICATION_DELIVERY_SUPPRESSION_POLICY sets it to never
	// ([NeverSuppress], the default) or device_sessions
	// ([DeviceSessionSuppression]); set an application's own policy in code.
	Policy SuppressionPolicy
	// PresenceWindow is how recently a device must have been seen for
	// [DeviceSessionSuppression] to count its user as present.
	// NOTIFICATION_DELIVERY_SUPPRESSION_PRESENCE_WINDOW sets it in seconds,
	// 300 by default.
	PresenceWindow time.Duration
	// Delay is how long [DeviceSessionSuppression] holds a channel back.
	// NOTIFICATION_DELIVERY_SUPPRESSION_DEFER sets it in seconds, 120 by
	// default. Zero sends straight away.
	Delay time.Duration
	// DevicesTable is the device-sessions table [DeviceSessionSuppression]
	// reads. DEVICE_SESSIONS_TABLE_DEVICES sets it, user_devices by default,
	// the same variable the device-sessions package reads.
	DevicesTable string
	// DevicesUserForeignKey is the devices table's column holding the user's
	// key. DEVICE_SESSIONS_USER_FOREIGN_KEY sets it, user_id by default.
	DevicesUserForeignKey string
}

// Prune configures notification-delivery:prune.
//
// Both windows are nil by default, meaning never delete. A record of who was
// invited when can be the reason somebody still has access years later, so
// deciding that for every application is not the package's call.
type Prune struct {
	// RetentionDays deletes every stored notification older than this many
	// days. NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS sets it.
	RetentionDays *int
	// ReadRetentionDays deletes read notifications read more than this many
	// days ago, usually a shorter window.
	// NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS_READ sets it.
	ReadRetentionDays *int
}

// New returns the package. Each configure function changes the settings that
// the package read from the environment.
func New(configure ...func(cfg *Config)) *Delivery {
	return &Delivery{configure: configure}
}

// From returns the package that ctx's application installed.
func From(ctx context.Context) *Delivery {
	return laravel.ServicesOf[*Delivery](ctx)
}

// Register installs the package in an application.
func (d *Delivery) Register(app *laravel.Registrar) error {
	cfg := configFromEnv(app.Env())
	for _, change := range d.configure {
		change(&cfg)
	}
	if err := cfg.check(); err != nil {
		return err
	}

	d.cfg = cfg
	d.channels = registry(cfg.Channels)

	app.Services(d)
	app.Migrations(migrations.For(cfg.schema())...)
	app.Commands(&PruneCommand{delivery: d})
	app.Jobs(DeliverDeferred{})

	return nil
}

// Config returns the settings the package was registered with.
func (d *Delivery) Config() Config {
	return d.cfg
}

// Channels returns every registered channel, in the order a settings page
// shows them.
func (d *Delivery) Channels() []Channel {
	return slices.Clone(d.channels)
}

// Channel returns the registered channel with key.
func (d *Delivery) Channel(key string) (Channel, bool) {
	i := slices.IndexFunc(d.channels, func(c Channel) bool { return c.key == key })
	if i < 0 {
		return Channel{}, false
	}

	return d.channels[i], true
}

// Types returns every registered type, in the order they were registered.
func (d *Delivery) Types() []Type {
	return slices.Clone(d.cfg.Types)
}

// Type returns the registered type with key.
func (d *Delivery) Type(key string) (Type, bool) {
	i := slices.IndexFunc(d.cfg.Types, func(t Type) bool { return t.Key == key })
	if i < 0 {
		return Type{}, false
	}

	return d.cfg.Types[i], true
}

func (d *Delivery) policy() SuppressionPolicy {
	if d.cfg.Suppression.Policy == nil {
		return NeverSuppress{}
	}

	return d.cfg.Suppression.Policy
}

// registry settles colliding keys in registration order, before sorting:
// otherwise which of two channels wins would depend on their order.
func registry(configured []Channel) []Channel {
	var channels []Channel
	for _, channel := range configured {
		if !containsChannel(channels, channel) {
			channels = append(channels, channel)
		}
	}
	slices.SortStableFunc(channels, func(a, b Channel) int { return a.order - b.order })

	return channels
}

func configFromEnv(env *config.Env) Config {
	return Config{
		Tables: Tables{
			Notifications: env.String("NOTIFICATION_DELIVERY_TABLE_NOTIFICATIONS", "delivered_notifications"),
			Preferences:   env.String("NOTIFICATION_DELIVERY_TABLE_PREFERENCES", "notification_preferences"),
		},
		NotifiableMorphKey: env.String("NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY", "notifiable_id"),
		Keys: Keys{
			Primary:    env.Value("NOTIFICATION_DELIVERY_PRIMARY_KEY_TYPE", migrations.ID, parseKeyType),
			Notifiable: env.Value("NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY_TYPE", migrations.ID, parseKeyType),
		},
		Channels: []Channel{Inbox, Live, Mail},
		Suppression: Suppression{
			Policy:                env.Value("NOTIFICATION_DELIVERY_SUPPRESSION_POLICY", SuppressionPolicy(NeverSuppress{}), parsePolicy),
			PresenceWindow:        env.Value("NOTIFICATION_DELIVERY_SUPPRESSION_PRESENCE_WINDOW", 300*time.Second, parseSeconds),
			Delay:                 env.Value("NOTIFICATION_DELIVERY_SUPPRESSION_DEFER", 120*time.Second, parseSeconds),
			DevicesTable:          env.String("DEVICE_SESSIONS_TABLE_DEVICES", "user_devices"),
			DevicesUserForeignKey: env.String("DEVICE_SESSIONS_USER_FOREIGN_KEY", "user_id"),
		},
		Prune: Prune{
			RetentionDays:     env.Value("NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS", (*int)(nil), parseDays),
			ReadRetentionDays: env.Value("NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS_READ", (*int)(nil), parseDays),
		},
	}
}

func parseKeyType(value string) (migrations.KeyType, error) {
	keyType := migrations.KeyType(value)
	if !keyType.Valid() {
		return "", errors.New("want id, uuid or ulid")
	}

	return keyType, nil
}

func parsePolicy(value string) (SuppressionPolicy, error) {
	switch value {
	case "never":
		return NeverSuppress{}, nil
	case "device_sessions":
		return DeviceSessionSuppression{}, nil
	default:
		return nil, errors.New("want never or device_sessions")
	}
}

func parseSeconds(value string) (time.Duration, error) {
	seconds, err := strconv.Atoi(value)
	if err != nil {
		return 0, errors.New("want a whole number of seconds")
	}

	return time.Duration(seconds) * time.Second, nil
}

func parseDays(value string) (*int, error) {
	days, err := strconv.Atoi(value)
	if err != nil {
		return nil, errors.New("want a whole number of days")
	}

	return &days, nil
}

// identifier is a table or column name the package writes into SQL unquoted
// in places, such as an index definition, so it must be a plain name.
var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// check refuses settings that would fail later, on a migration or a send,
// rather than at deploy time.
func (cfg Config) check() error {
	names := []struct{ setting, value string }{
		{"Tables.Notifications (NOTIFICATION_DELIVERY_TABLE_NOTIFICATIONS)", cfg.Tables.Notifications},
		{"Tables.Preferences (NOTIFICATION_DELIVERY_TABLE_PREFERENCES)", cfg.Tables.Preferences},
		{"NotifiableMorphKey (NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY)", cfg.NotifiableMorphKey},
		{"Suppression.DevicesTable (DEVICE_SESSIONS_TABLE_DEVICES)", cfg.Suppression.DevicesTable},
		{"Suppression.DevicesUserForeignKey (DEVICE_SESSIONS_USER_FOREIGN_KEY)", cfg.Suppression.DevicesUserForeignKey},
	}
	var errs []error
	for _, name := range names {
		if !identifier.MatchString(name.value) {
			errs = append(errs, fmt.Errorf("delivery: %s is %q, but it must be a plain table or column name", name.setting, name.value))
		}
	}
	if cfg.Tables.Notifications == cfg.Tables.Preferences {
		errs = append(errs, fmt.Errorf("delivery: the notifications and preferences tables are both %q", cfg.Tables.Notifications))
	}
	if !cfg.Keys.Primary.Valid() {
		errs = append(errs, fmt.Errorf("delivery: Keys.Primary is %q, but it must be id, uuid or ulid", cfg.Keys.Primary))
	}
	if !cfg.Keys.Notifiable.Valid() {
		errs = append(errs, fmt.Errorf("delivery: Keys.Notifiable is %q, but it must be id, uuid or ulid", cfg.Keys.Notifiable))
	}
	if cfg.Suppression.PresenceWindow < 0 || cfg.Suppression.Delay < 0 {
		errs = append(errs, errors.New("delivery: the suppression's presence window and delay must not be negative"))
	}
	for _, window := range []*int{cfg.Prune.RetentionDays, cfg.Prune.ReadRetentionDays} {
		if window != nil && *window < 0 {
			// Clamping to zero would read as "delete everything older than
			// now", the one outcome a typo in a retention setting must never
			// produce.
			errs = append(errs, fmt.Errorf("delivery: a retention window must not be negative, got %d", *window))
		}
	}
	errs = append(errs, cfg.checkRegistries()...)

	return errors.Join(errs...)
}

func (cfg Config) checkRegistries() []error {
	var errs []error
	for _, channel := range cfg.Channels {
		if channel.key == "" {
			errs = append(errs, errors.New("delivery: a registered channel has no key: build it with delivery.NewChannel"))
		}
	}
	seen := map[string]bool{}
	for _, t := range cfg.Types {
		switch {
		case t.Key == "":
			errs = append(errs, errors.New("delivery: a registered type has no key"))
		case seen[t.Key]:
			errs = append(errs, fmt.Errorf("delivery: the type %q is registered twice", t.Key))
		}
		seen[t.Key] = true
		for _, channel := range t.Definition.Channels() {
			if channel.key == "" {
				errs = append(errs, fmt.Errorf("delivery: the type %q names a channel without a key", t.Key))
			}
		}
	}

	return errs
}

func (cfg Config) schema() migrations.Settings {
	return migrations.Settings{
		NotificationsTable: cfg.Tables.Notifications,
		PreferencesTable:   cfg.Tables.Preferences,
		MorphKey:           cfg.NotifiableMorphKey,
		PrimaryKey:         cfg.Keys.Primary,
		MorphKeyType:       cfg.Keys.Notifiable,
	}
}
