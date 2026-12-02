package delivery_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
)

type preferenceColumns struct {
	Type              string `db:"type"`
	Channel           string `db:"channel"`
	Enabled           bool   `db:"enabled"`
	BypassSuppression *bool  `db:"bypass_suppression"`
}

func solePreference(t *testing.T, client *laraveltest.Client) preferenceColumns {
	t.Helper()

	row, err := db.Table("notification_preferences").Sole[preferenceColumns](client.Context())
	if err != nil {
		t.Fatalf("reading the preference row: %v", err)
	}

	return row
}

func setting(t *testing.T, client *laraveltest.Client, user *User, typ, channel string) delivery.PreferenceSetting {
	t.Helper()

	settings, err := delivery.ListPreferences(client.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range settings {
		if s.Type == typ && s.Channel == channel {
			return s
		}
	}
	t.Fatalf("no setting for %s on %s in %+v", typ, channel, settings)

	return delivery.PreferenceSetting{}
}

func TestTheFinestTierWithAnAnswerResolves(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)

	if s := setting(t, client, user, Invited.Key, "mail"); s.Preference != delivery.WhenAway || s.Source != delivery.SourceDefault {
		t.Errorf("got %+v, want the default", s)
	}
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.Off)
	if s := setting(t, client, user, Invited.Key, "mail"); s.Preference != delivery.Off || s.Source != delivery.SourceGroup {
		t.Errorf("got %+v, want the group row", s)
	}
	storePreference(t, client, user, Invited, delivery.Mail, delivery.WhenAway)
	if s := setting(t, client, user, Invited.Key, "mail"); s.Preference != delivery.WhenAway || s.Source != delivery.SourceType {
		t.Errorf("got %+v, want the type row", s)
	}
}

func TestAnUngroupedTypeIgnoresEveryGroupRow(t *testing.T) {
	client := newApp(t, withConfig(func(cfg *delivery.Config) { cfg.Types = append(cfg.Types, Plain) }))
	user := newUser(t, client)
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.Off)

	if s := setting(t, client, user, Plain.Key, "mail"); s.Source != delivery.SourceDefault || s.Group != "" {
		t.Errorf("got %+v, want the default of an ungrouped type", s)
	}
}

func TestOnlyWhatDeviatesIsStored(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)

	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)
	if n := countRows(t, client, "notification_preferences"); n != 1 {
		t.Fatalf("stored %d rows, want 1", n)
	}

	// Clearing is not switching off: it puts the recipient back on the type's
	// default, which is what lets a changed default reach them.
	if err := delivery.ClearPreference(client.Context(), user, Invited, delivery.Mail); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, client, "notification_preferences"); n != 0 {
		t.Errorf("kept %d rows after clearing, want none", n)
	}
	if s := setting(t, client, user, Invited.Key, "mail"); s.Source != delivery.SourceDefault {
		t.Errorf("got %+v after clearing, want the default", s)
	}
}

func TestAnExistingRowIsUpdatedRatherThanDuplicated(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.WhenAway)

	row := solePreference(t, client)
	if !row.Enabled || row.Type != Invited.Key || row.Channel != "mail" {
		t.Errorf("got %+v", row)
	}
}

func TestAPreferenceForAnUnsavedRecipientIsRefused(t *testing.T) {
	client := newApp(t)

	err := delivery.SetPreference(client.Context(), &User{Name: "Ghost"}, Invited, delivery.Mail, delivery.Off)

	var refused *delivery.UnsavedNotifiableError
	if !errorsAs(err, &refused) || refused.StatusCode() != 422 {
		t.Fatalf("got %v, want an UnsavedNotifiableError", err)
	}
	if err := delivery.ClearPreference(client.Context(), &User{Name: "Ghost"}, Invited, delivery.Mail); !errorsAs(err, &refused) {
		t.Errorf("clearing got %v, want an UnsavedNotifiableError", err)
	}
}

func TestOneSendReadsTheRecipientsPreferencesWithOneQuery(t *testing.T) {
	var reads atomic.Int32
	client := newApp(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.QueryListener = func(_ context.Context, q db.ExecutedQuery) {
			if strings.Contains(q.SQL, "notification_preferences") && strings.HasPrefix(strings.ToLower(q.SQL), "select") {
				reads.Add(1)
			}
		}
	}))
	user := newUser(t, client)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)
	reads.Store(0)

	send(t, client, notificationOf(Invited), user)
	if _, err := delivery.ListPreferences(client.Context(), user); err != nil {
		t.Fatal(err)
	}

	if got := reads.Load(); got != 2 {
		t.Errorf("read the preferences %d times, want once for the send and once for the grid", got)
	}
}

func TestAnUnsavedRecipientCostsNoPreferenceQuery(t *testing.T) {
	var reads atomic.Int32
	client := newApp(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.QueryListener = func(_ context.Context, q db.ExecutedQuery) {
			if strings.Contains(q.SQL, "notification_preferences") {
				reads.Add(1)
			}
		}
	}))
	reads.Store(0) // the migrations ran their own

	decide(t, client, &User{Name: "Ghost", Email: "ghost@example.com"}, Invited)

	if got := reads.Load(); got != 0 {
		t.Errorf("ran %d preference queries for an unsaved recipient, want none", got)
	}
}

func TestTheSettingsGrid(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.Off)

	want := delivery.PreferenceSetting{
		Type: Invited.Key, Group: Organisation, Channel: "inbox", Preference: delivery.On,
		Locked: true, Configurable: false, Quietable: false, Source: delivery.SourceDefault,
	}
	if got := setting(t, client, user, Invited.Key, "inbox"); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got := setting(t, client, user, Invited.Key, "mail"); got.Preference != delivery.Off || !got.Quietable || got.Source != delivery.SourceGroup || !got.Configurable {
		t.Errorf("got %+v for invited mail", got)
	}
	if got := setting(t, client, user, OptIn.Key, "mail"); got.Preference != delivery.Off || got.Source != delivery.SourceGroup {
		t.Errorf("got %+v for opt-in mail", got)
	}
}

func TestTheSettingsGridReportsWhatEachChannelIsSetTo(t *testing.T) {
	client := newApp(t, withConfig(func(cfg *delivery.Config) { cfg.Types = append(cfg.Types, SecurityAlert) }))
	user := newUser(t, client)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Always)
	storePreference(t, client, user, Invited, delivery.Live, delivery.Off)

	cases := []struct {
		typ, channel string
		preference   delivery.Preference
		source       delivery.Source
	}{
		{Invited.Key, "mail", delivery.Always, delivery.SourceType},
		{Invited.Key, "live", delivery.Off, delivery.SourceType},
		{Digest.Key, "mail", delivery.WhenAway, delivery.SourceDefault},
		{SecurityAlert.Key, "mail", delivery.Always, delivery.SourceDefault},
		{SecurityAlert.Key, "live", delivery.On, delivery.SourceDefault},
	}
	for _, c := range cases {
		if got := setting(t, client, user, c.typ, c.channel); got.Preference != c.preference || got.Source != c.source {
			t.Errorf("%s on %s: got %s from %s, want %s from %s", c.typ, c.channel, got.Preference, got.Source, c.preference, c.source)
		}
	}

	// A group row outranks the type's own always default.
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.WhenAway)
	if got := setting(t, client, user, SecurityAlert.Key, "mail"); got.Preference != delivery.WhenAway || got.Source != delivery.SourceGroup {
		t.Errorf("got %+v, want the group's when away", got)
	}
}

func TestAStoredRowIsOneAnswerBypassIncluded(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.Always)

	if got := setting(t, client, user, Invited.Key, "mail"); got.Preference != delivery.Always {
		t.Errorf("got %s, want the group's always", got.Preference)
	}
	storePreference(t, client, user, Invited, delivery.Mail, delivery.WhenAway)
	if got := setting(t, client, user, Invited.Key, "mail"); got.Preference != delivery.WhenAway {
		t.Errorf("got %s, want the type row's when away, bypass and all", got.Preference)
	}
}

func TestTheGridLeavesOutAChannelTheRecipientCannotReceiveOn(t *testing.T) {
	client := newApp(t, withConfig(func(cfg *delivery.Config) { cfg.Types = []delivery.Type{PushAlert} }))
	channels := func(user *User) []string {
		settings, err := delivery.ListPreferences(client.Context(), user)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, s := range settings {
			out = append(out, s.Channel)
		}

		return out
	}

	assertKeys(t, channels(makeUser(t, client, "a@example.com", "")), "inbox")
	assertKeys(t, channels(makeUser(t, client, "b@example.com", "Named")), "inbox", "push")
}

func TestAQuietableChannelIsStoredAsOffWhenAwayOrAlways(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	check := func(enabled bool, bypass *bool) {
		t.Helper()
		row := solePreference(t, client)
		if row.Enabled != enabled || (row.BypassSuppression == nil) != (bypass == nil) ||
			(bypass != nil && *row.BypassSuppression != *bypass) {
			t.Errorf("stored %+v, want enabled %v and bypass %v", row, enabled, bypass)
		}
	}

	storePreference(t, client, user, Invited, delivery.Mail, delivery.Always)
	check(true, new(true))
	// Stepping back from always has to clear the bypass, not leave it on the
	// row it updates.
	storePreference(t, client, user, Invited, delivery.Mail, delivery.WhenAway)
	check(true, nil)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)
	check(false, nil)
}

func TestAChannelThatIsNeverQuietIsStoredAsOffOrOn(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storePreference(t, client, user, Invited, delivery.Live, delivery.On)

	if row := solePreference(t, client); !row.Enabled || row.BypassSuppression != nil {
		t.Errorf("stored %+v", row)
	}
	if got := setting(t, client, user, Invited.Key, "live"); got.Preference != delivery.On || got.Source != delivery.SourceType {
		t.Errorf("got %+v", got)
	}
}

func TestAPreferenceTheChannelCannotExpressIsRefused(t *testing.T) {
	cases := map[string]struct {
		channel    delivery.Channel
		preference delivery.Preference
	}{
		"on for a quietable channel":                  {delivery.Mail, delivery.On},
		"when away for a channel that is never quiet": {delivery.Live, delivery.WhenAway},
		"always for a channel that is never quiet":    {delivery.Live, delivery.Always},
		"a value that is no preference":               {delivery.Mail, delivery.Preference("sometimes")},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			client := newApp(t)

			err := delivery.SetPreference(client.Context(), newUser(t, client), Invited, c.channel, c.preference)

			var refused *delivery.UnacceptedPreferenceError
			if !errorsAs(err, &refused) || refused.StatusCode() != 422 {
				t.Fatalf("got %v, want an UnacceptedPreferenceError", err)
			}
			if n := countRows(t, client, "notification_preferences"); n != 0 {
				t.Errorf("stored %d rows, want none", n)
			}
		})
	}
}

func TestTheChannelsAPreferenceAccepts(t *testing.T) {
	if got := delivery.PreferencesFor(delivery.Mail); len(got) != 3 || got[0] != delivery.Off || got[1] != delivery.WhenAway || got[2] != delivery.Always {
		t.Errorf("mail accepts %v", got)
	}
	if got := delivery.PreferencesFor(delivery.Live); len(got) != 2 || got[0] != delivery.Off || got[1] != delivery.On {
		t.Errorf("live accepts %v", got)
	}
	if delivery.Off.Delivers() || !delivery.WhenAway.Delivers() || !delivery.Always.BypassesSuppression() || delivery.On.BypassesSuppression() {
		t.Error("a preference misreports what it does")
	}
}
