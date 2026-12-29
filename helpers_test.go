package delivery_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/model"
	"go.laravel.com/notification"
	"go.laravel.com/schema"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
)

// User is the recipient every test sends to.
type User struct {
	ID        int64
	Name      string
	Email     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (u *User) MailAddress() mail.Address {
	return mail.Address{Email: u.Email, Name: u.Name}
}

// PushMessage stands in for a push package's message type.
type PushMessage struct {
	Title string `json:"title"`
}

// pushed records every push the test channel sent.
var pushed struct {
	sync.Mutex
	to []string
}

// pushChannel is the notification channel that sends PushMessage. The route
// is the user's name, standing in for a registered device.
var pushChannel = notification.NewChannel("push", func(u *User) string { return u.Name }, func(_ context.Context, to string, _ PushMessage) error {
	pushed.Lock()
	defer pushed.Unlock()
	pushed.to = append(pushed.to, to)

	return nil
})

// Push is the gate chain's view of pushChannel: quietable, after mail, and
// available only to a user with a name.
var Push = delivery.NewChannel[PushMessage]("push", delivery.ChannelOptions{
	Configurable: true,
	Quietable:    true,
	Order:        30,
	Available: func(_ context.Context, notifiable any) bool {
		u, ok := notifiable.(*User)

		return ok && u.Name != ""
	},
})

const Organisation delivery.Group = "organisation"

var (
	// Invited is on for live and mail, and always in the inbox.
	Invited = delivery.Type{Key: "test.member.invited", Group: Organisation, Definition: delivery.Definition{
		Default: []delivery.Channel{delivery.Live, delivery.Mail},
		Locked:  []delivery.Channel{delivery.Inbox},
	}}
	// Removed only reaches the inbox.
	Removed = delivery.Type{Key: "test.member.removed", Group: Organisation, Definition: delivery.Definition{
		Locked: []delivery.Channel{delivery.Inbox},
	}}
	// Digest mails, and stores without broadcasting.
	Digest = delivery.Type{Key: "test.digest", Group: Organisation, Definition: delivery.Definition{
		Default:     []delivery.Channel{delivery.Mail},
		Locked:      []delivery.Channel{delivery.Inbox},
		NoBroadcast: true,
	}}
	// OptIn offers mail switched off.
	OptIn = delivery.Type{Key: "test.opt.in", Group: Organisation, Definition: delivery.Definition{
		Locked:    []delivery.Channel{delivery.Inbox},
		Available: []delivery.Channel{delivery.Inbox, delivery.Mail},
	}}
	// SecurityAlert mails always, past the suppression policy.
	SecurityAlert = delivery.Type{Key: "test.security.alert", Group: Organisation, Definition: delivery.Definition{
		Default: []delivery.Channel{delivery.Live},
		Locked:  []delivery.Channel{delivery.Inbox},
		Always:  []delivery.Channel{delivery.Mail},
	}}
	// PushAlert pushes, to whoever can receive a push.
	PushAlert = delivery.Type{Key: "test.alert", Definition: delivery.Definition{
		Default: []delivery.Channel{Push},
		Locked:  []delivery.Channel{delivery.Inbox},
	}}
	// Plain belongs to no group.
	Plain = delivery.Type{Key: "test.plain", Definition: delivery.Definition{
		Default: []delivery.Channel{delivery.Live, delivery.Mail},
		Locked:  []delivery.Channel{delivery.Inbox},
	}}
)

var allTypes = []delivery.Type{Invited, Removed, Digest, OptIn}

// TestNotification builds a message for every channel; the gate chain
// decides which of them go out.
type TestNotification struct {
	T    delivery.Type
	Args map[string]any
}

func (n TestNotification) Type() delivery.Type { return n.T }

func (n TestNotification) Payload(context.Context, *User) delivery.Payload {
	return delivery.Payload{
		Name:    "notification." + n.T.Key,
		Payload: n.Args,
		Actions: []delivery.Action{{Name: "open", Payload: map[string]any{"id": 1}, Label: "action.open"}},
	}
}

func (n TestNotification) Messages(context.Context, *User) (notification.Messages, error) {
	return notification.Messages{
		Mail:     mail.Message{Subject: "notification." + n.T.Key, Text: "You have a notification."},
		Channels: []any{PushMessage{Title: n.T.Key}},
	}, nil
}

func notificationOf(t delivery.Type) TestNotification {
	return TestNotification{T: t, Args: map[string]any{}}
}

// CountingSuppression counts how often the gate chain asks it.
type CountingSuppression struct {
	mu    sync.Mutex
	calls int
}

func (c *CountingSuppression) Decide(context.Context, any, delivery.Type, delivery.Channel) delivery.Verdict {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++

	return delivery.SendNow()
}

func (c *CountingSuppression) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.calls
}

// DeferMail holds every quietable channel back for two minutes.
type DeferMail struct{}

func (DeferMail) Decide(context.Context, any, delivery.Type, delivery.Channel) delivery.Verdict {
	return delivery.Defer(120 * time.Second)
}

// DropEverything drops every channel it is asked about.
type DropEverything struct{}

func (DropEverything) Decide(context.Context, any, delivery.Type, delivery.Channel) delivery.Verdict {
	return delivery.Drop()
}

var usersTable = db.Migration{Name: "2026_01_01_000000_create_users_table", Run: func(ctx context.Context) error {
	return schema.Create(ctx, "users", func(table *schema.Blueprint) {
		table.ID()
		table.String("name")
		table.String("email")
		table.Timestamps()
	})
}}

// withConfig changes the package's settings for one test, on top of the
// ones every test shares.
func withConfig(change func(cfg *delivery.Config)) laraveltest.Option {
	return laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Packages = []laravel.Package{delivery.New(defaults, change)}
	})
}

// withPolicy installs a suppression policy for one test.
func withPolicy(policy delivery.SuppressionPolicy) laraveltest.Option {
	return withConfig(func(cfg *delivery.Config) { cfg.Suppression.Policy = policy })
}

func defaults(cfg *delivery.Config) {
	cfg.Types = slices.Clone(allTypes)
	cfg.Channels = append(cfg.Channels, Push)
}

func newApp(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	with = append([]laraveltest.Option{
		laraveltest.Env(map[string]string{
			"DATABASE_URL": "sqlite::memory:",
			// One key for every application, so one can run another's jobs.
			"APP_KEY": "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		}),
		laraveltest.RefreshDatabase,
	}, with...)

	return laraveltest.New(t, laravel.Options{
		Drivers:              []db.Driver{sqlite.Driver},
		Packages:             []laravel.Package{delivery.New(defaults)},
		Migrations:           []db.Migration{usersTable},
		Morphs:               []any{User{}},
		NotificationChannels: []notification.Channel{pushChannel},
	}, with...)
}

func makeUser(t testing.TB, client *laraveltest.Client, email, name string) *User {
	t.Helper()

	user := &User{Name: name, Email: email}
	if err := model.Create(client.Context(), user); err != nil {
		t.Fatalf("creating a user: %v", err)
	}

	return user
}

func newUser(t testing.TB, client *laraveltest.Client) *User {
	t.Helper()

	return makeUser(t, client, "user@example.com", "User")
}

func storePreference(t testing.TB, client *laraveltest.Client, user *User, target delivery.Target, channel delivery.Channel, preference delivery.Preference) {
	t.Helper()

	if err := delivery.SetPreference(client.Context(), user, target, channel, preference); err != nil {
		t.Fatalf("storing a preference: %v", err)
	}
}

func send(t testing.TB, client *laraveltest.Client, n TestNotification, users ...*User) {
	t.Helper()

	if err := delivery.Send(client.Context(), n, users...); err != nil {
		t.Fatalf("sending: %v", err)
	}
}

func decide(t testing.TB, client *laraveltest.Client, notifiable any, typ delivery.Type) delivery.Decision {
	t.Helper()

	decision, err := delivery.Decide(client.Context(), notifiable, typ)
	if err != nil {
		t.Fatalf("deciding: %v", err)
	}

	return decision
}

func keys(channels []delivery.Channel) []string {
	out := []string{}
	for _, channel := range channels {
		out = append(out, channel.Key())
	}

	return out
}

func immediate(t testing.TB, client *laraveltest.Client, notifiable any, typ delivery.Type) []string {
	t.Helper()

	return keys(decide(t, client, notifiable, typ).Immediate)
}

func assertKeys(t testing.TB, got []string, want ...string) {
	t.Helper()

	if want == nil {
		want = []string{}
	}
	if !slices.Equal(got, want) {
		t.Errorf("got channels %v, want %v", got, want)
	}
}

func stored(t testing.TB, client *laraveltest.Client, user *User, options delivery.ListOptions) []delivery.Stored {
	t.Helper()

	list, err := delivery.List(client.Context(), user, options)
	if err != nil {
		t.Fatalf("listing: %v", err)
	}

	return list
}

func countRows(t testing.TB, client *laraveltest.Client, table string) int {
	t.Helper()

	n, err := db.Table(table).Count(client.Context())
	if err != nil {
		t.Fatalf("counting %s: %v", table, err)
	}

	return n
}

func insertNotification(t testing.TB, client *laraveltest.Client, user *User, typ string, readAt *time.Time, createdAt time.Time) string {
	t.Helper()

	id, err := db.Table("delivered_notifications").InsertGetID(client.Context(), db.Values{
		"notifiable_type": "user",
		"notifiable_id":   user.ID,
		"type":            typ,
		"payload":         `{"name":"n","payload":{},"actions":[]}`,
		"read_at":         readAt,
		"created_at":      createdAt,
		"updated_at":      createdAt,
	})
	if err != nil {
		t.Fatalf("inserting a notification: %v", err)
	}

	return formatID(id)
}

func formatID(id int64) string {
	return strconv.FormatInt(id, 10)
}

func errorsAs[E error](err error, target *E) bool {
	return errors.As(err, target)
}

func mailAddress(email string) mail.Address {
	return mail.Address{Email: email}
}
