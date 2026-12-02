package delivery_test

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
	"github.com/kirchDev/laravel-go-notification-delivery/migrations"
)

func TestTheMigrationsKeepTheNamesASharedDatabaseRecords(t *testing.T) {
	var names []string
	for _, m := range migrations.All {
		names = append(names, m.Name)
	}

	want := []string{
		"0001_01_01_000001_create_delivered_notifications_table",
		"0001_01_01_000002_create_notification_preferences_table",
		"0001_01_01_000003_add_bypass_suppression_to_notification_preferences_table",
	}
	if !slices.Equal(names, want) {
		t.Errorf("got %v, want %v", names, want)
	}
}

func TestTheMigrationsCreateTheTablesAndIndexesASharedDatabaseExpects(t *testing.T) {
	client := newApp(t)
	ctx := client.Context()

	indexes, err := db.Table("sqlite_master").WhereEq("type", "index").Pluck[string](ctx, "name")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"delivered_notifications_type_index",
		"delivered_notifications_inbox_index",
		"delivered_notifications_recent_index",
		"notification_preferences_unique",
		"notification_preferences_notifiable_index",
	} {
		if !slices.Contains(indexes, want) {
			t.Errorf("no index %s among %v", want, indexes)
		}
	}

	for table, columns := range map[string][]string{
		"delivered_notifications":  {"id", "notifiable_type", "notifiable_id", "type", "payload", "read_at", "created_at", "updated_at"},
		"notification_preferences": {"id", "notifiable_type", "notifiable_id", "type", "channel", "enabled", "bypass_suppression", "created_at", "updated_at"},
	} {
		rows, err := db.Select[struct {
			Name string `db:"name"`
		}](ctx, "select name from pragma_table_info(?)", table)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, row := range rows {
			got = append(got, row.Name)
		}
		// SQLite appends an added column whatever AFTER says, so only the set
		// of columns is compared.
		slices.Sort(got)
		slices.Sort(columns)
		if !slices.Equal(got, columns) {
			t.Errorf("%s has %v, want %v", table, got, columns)
		}
	}
}

func TestOneRecipientMayStoreOnePreferencePerTypeAndChannel(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	row := db.Values{"notifiable_type": "user", "notifiable_id": user.ID, "type": Invited.Key, "channel": "mail", "enabled": true}

	if err := db.Table("notification_preferences").Insert(client.Context(), row); err != nil {
		t.Fatal(err)
	}
	if err := db.Table("notification_preferences").Insert(client.Context(), row); err == nil {
		t.Error("a second row for the same preference was stored")
	}
}

func TestARenamedMorphKeyColumnHoldsTheRecipient(t *testing.T) {
	client := newApp(t, laraveltest.Env(map[string]string{"NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY": "recipient_id"}))
	ctx := client.Context()
	user := newUser(t, client)

	send(t, client, notificationOf(Invited), user)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)

	client.AssertDatabaseHas("delivered_notifications", db.Values{"recipient_id": user.ID, "type": Invited.Key})
	client.AssertDatabaseHas("notification_preferences", db.Values{"recipient_id": user.ID, "channel": "mail"})
	if list := stored(t, client, user, delivery.ListOptions{}); len(list) != 1 || list[0].NotifiableID != user.ID {
		t.Errorf("listed %+v", list)
	}
	assertKeys(t, immediate(t, client, user, Invited), "inbox", "live")
	if n, _ := delivery.CountUnread(ctx, user); n != 1 {
		t.Errorf("counted %d unread, want 1", n)
	}
}

func TestRenamedTablesHoldTheInboxAndThePreferences(t *testing.T) {
	client := newApp(t, laraveltest.Env(map[string]string{
		"NOTIFICATION_DELIVERY_TABLE_NOTIFICATIONS": "inbox_rows",
		"NOTIFICATION_DELIVERY_TABLE_PREFERENCES":   "inbox_preferences",
	}))
	user := newUser(t, client)

	send(t, client, notificationOf(Invited), user)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)

	if countRows(t, client, "inbox_rows") != 1 || countRows(t, client, "inbox_preferences") != 1 {
		t.Error("the renamed tables hold nothing")
	}
	if len(stored(t, client, user, delivery.ListOptions{})) != 1 {
		t.Error("the renamed inbox lists nothing")
	}
}

// KeyedUser is a recipient keyed by a UUID or a ULID.
type KeyedUser struct {
	ID        string `db:",uuid"`
	Name      string
	Email     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (*KeyedUser) TableName() string { return "keyed_users" }

func (u *KeyedUser) MailAddress() mail.Address { return mail.Address{Email: u.Email} }

// UlidUser is a recipient keyed by a ULID.
type UlidUser struct {
	ID        string `db:",ulid"`
	Name      string
	Email     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (*UlidUser) TableName() string { return "ulid_users" }

func (u *UlidUser) MailAddress() mail.Address { return mail.Address{Email: u.Email} }

var (
	uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
)

func keyedApp(t *testing.T, keyType string) *laraveltest.Client {
	t.Helper()

	table := map[string]string{"uuid": "keyed_users", "ulid": "ulid_users"}[keyType]
	users := db.Migration{Name: "2026_01_01_000002_create_" + table + "_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, table, func(t *schema.Blueprint) {
			if keyType == "uuid" {
				t.UUID("id").Primary()
			} else {
				t.ULID("id").Primary()
			}
			t.String("name")
			t.String("email")
			t.Timestamps()
		})
	}}

	return newApp(t,
		laraveltest.Env(map[string]string{
			"NOTIFICATION_DELIVERY_PRIMARY_KEY_TYPE":          keyType,
			"NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY_TYPE": keyType,
		}),
		laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
			options.Migrations = append(options.Migrations, users)
			options.Morphs = append(options.Morphs, KeyedUser{}, UlidUser{})
		}),
	)
}

func TestAUUIDSetupStoresAndReadsTheInboxAndPreferences(t *testing.T) {
	client := keyedApp(t, "uuid")
	ctx := client.Context()
	user := &KeyedUser{Name: "U", Email: "u@example.com"}
	if err := model.Create(ctx, user); err != nil {
		t.Fatal(err)
	}

	if err := delivery.Send(ctx, onDemand{notificationOf(Invited)}, any(user)); err != nil {
		t.Fatal(err)
	}
	if err := delivery.SetPreference(ctx, user, Invited, delivery.Mail, delivery.Off); err != nil {
		t.Fatal(err)
	}

	list, err := delivery.List(ctx, user, delivery.ListOptions{})
	if err != nil || len(list) != 1 || !uuidPattern.MatchString(list[0].ID) || list[0].NotifiableID != user.ID {
		t.Fatalf("listed %+v (%v)", list, err)
	}
	if moved, err := delivery.MarkAsRead(ctx, user, list[0].ID); err != nil || !moved {
		t.Errorf("marked %v (%v), want the row read", moved, err)
	}
	preferenceID, err := db.Table("notification_preferences").Value[string](ctx, "id")
	if err != nil || !uuidPattern.MatchString(preferenceID) {
		t.Errorf("stored the preference under %q (%v)", preferenceID, err)
	}
}

func TestAULIDSetupStoresAndReadsTheInboxAndPreferences(t *testing.T) {
	client := keyedApp(t, "ulid")
	ctx := client.Context()
	user := &UlidUser{Name: "U", Email: "u@example.com"}
	if err := model.Create(ctx, user); err != nil {
		t.Fatal(err)
	}

	if err := delivery.Send(ctx, onDemand{notificationOf(Invited)}, any(user)); err != nil {
		t.Fatal(err)
	}
	if err := delivery.SetPreference(ctx, user, Invited, delivery.Mail, delivery.Off); err != nil {
		t.Fatal(err)
	}

	list, err := delivery.List(ctx, user, delivery.ListOptions{})
	if err != nil || len(list) != 1 || !ulidPattern.MatchString(list[0].ID) || list[0].NotifiableType != "ulid_user" {
		t.Fatalf("listed %+v (%v)", list, err)
	}
	if n, _ := delivery.CountUnread(ctx, user); n != 1 {
		t.Errorf("counted %d unread, want 1", n)
	}
	if moved, _ := delivery.MarkAsRead(ctx, user, list[0].ID); !moved {
		t.Error("the row did not move")
	}
}

func startApp(env map[string]string, configure ...func(cfg *delivery.Config)) error {
	_, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(env),
		Packages: []laravel.Package{delivery.New(configure...)},
	})

	return err
}

func TestTheApplicationStartsWithTheDefaults(t *testing.T) {
	if err := startApp(nil); err != nil {
		t.Fatalf("the defaults stop the application: %v", err)
	}
}

func TestABadSettingStopsTheApplication(t *testing.T) {
	cases := map[string]struct {
		env       map[string]string
		configure func(cfg *delivery.Config)
		want      string
	}{
		"an unknown key type":          {env: map[string]string{"NOTIFICATION_DELIVERY_PRIMARY_KEY_TYPE": "serial"}, want: "NOTIFICATION_DELIVERY_PRIMARY_KEY_TYPE"},
		"an unknown morph key type":    {env: map[string]string{"NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY_TYPE": "int"}, want: "NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY_TYPE"},
		"an unknown policy":            {env: map[string]string{"NOTIFICATION_DELIVERY_SUPPRESSION_POLICY": "sometimes"}, want: "NOTIFICATION_DELIVERY_SUPPRESSION_POLICY"},
		"a delay that is no number":    {env: map[string]string{"NOTIFICATION_DELIVERY_SUPPRESSION_DEFER": "soon"}, want: "NOTIFICATION_DELIVERY_SUPPRESSION_DEFER"},
		"a window that is no number":   {env: map[string]string{"NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS": "forever"}, want: "NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS"},
		"a negative retention window":  {env: map[string]string{"NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS_READ": "-1"}, want: "must not be negative"},
		"a negative delay":             {env: map[string]string{"NOTIFICATION_DELIVERY_SUPPRESSION_DEFER": "-5"}, want: "must not be negative"},
		"a table name that is no name": {env: map[string]string{"NOTIFICATION_DELIVERY_TABLE_NOTIFICATIONS": "1st-inbox"}, want: "plain table or column name"},
		"an empty table set in code":   {configure: func(cfg *delivery.Config) { cfg.Tables.Notifications = "" }, want: "plain table or column name"},
		"a table name with SQL in it":  {configure: func(cfg *delivery.Config) { cfg.Tables.Preferences = "prefs; drop table users" }, want: "plain table or column name"},
		"one table for both":           {configure: func(cfg *delivery.Config) { cfg.Tables.Preferences = cfg.Tables.Notifications }, want: "both"},
		"a bad morph key column":       {env: map[string]string{"NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY": "recipient id"}, want: "NotifiableMorphKey"},
		"a key type set in code":       {configure: func(cfg *delivery.Config) { cfg.Keys.Primary = "serial" }, want: "Keys.Primary"},
		"a type registered twice":      {configure: func(cfg *delivery.Config) { cfg.Types = []delivery.Type{Invited, Invited} }, want: "registered twice"},
		"a type without a key":         {configure: func(cfg *delivery.Config) { cfg.Types = []delivery.Type{{}} }, want: "has no key"},
		"a channel without a key":      {configure: func(cfg *delivery.Config) { cfg.Channels = append(cfg.Channels, delivery.Channel{}) }, want: "delivery.NewChannel"},
		"a type naming a channel without a key": {configure: func(cfg *delivery.Config) {
			cfg.Types = []delivery.Type{{Key: "x", Definition: delivery.Definition{Default: []delivery.Channel{{}}}}}
		}, want: "without a key"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var configure []func(cfg *delivery.Config)
			if c.configure != nil {
				configure = append(configure, c.configure)
			}
			err := startApp(c.env, configure...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error about %s", err, c.want)
			}
		})
	}
}

func TestRegisteringTwiceSetsThePackageUpIdentically(t *testing.T) {
	d := delivery.New(defaults)
	for range 2 {
		if _, err := laravel.New(laravel.Options{Config: laraveltest.Config(), Env: config.NewEnv(nil), Packages: []laravel.Package{d}}); err != nil {
			t.Fatal(err)
		}
	}

	assertKeys(t, keys(d.Channels()), "inbox", "live", "mail", "push")
	if n := len(d.Types()); n != len(allTypes) {
		t.Errorf("registered %d types, want %d", n, len(allTypes))
	}
}

func TestThePackageIsReachableFromAContext(t *testing.T) {
	client := newApp(t)
	cfg := delivery.From(client.Context()).Config()

	if cfg.Tables.Notifications != "delivered_notifications" || cfg.Tables.Preferences != "notification_preferences" ||
		cfg.NotifiableMorphKey != "notifiable_id" || cfg.Keys.Primary != migrations.ID || cfg.Keys.Notifiable != migrations.ID ||
		cfg.Suppression.PresenceWindow != 300*time.Second || cfg.Suppression.Delay != 120*time.Second ||
		cfg.Suppression.DevicesTable != "user_devices" || cfg.Suppression.DevicesUserForeignKey != "user_id" ||
		cfg.Prune.RetentionDays != nil || cfg.Prune.ReadRetentionDays != nil {
		t.Errorf("got %+v", cfg)
	}
	if _, ok := cfg.Suppression.Policy.(delivery.NeverSuppress); !ok {
		t.Errorf("the default policy is %T, want NeverSuppress", cfg.Suppression.Policy)
	}
}
