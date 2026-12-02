package delivery_test

import (
	"slices"
	"testing"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
)

// storeAged stores a notification created days ago, and read readDays ago
// unless readDays is negative.
func storeAged(t *testing.T, client *laraveltest.Client, user *User, typ string, days, readDays int) {
	t.Helper()

	now := date.Now(client.Context())
	var readAt *time.Time
	if readDays >= 0 {
		readAt = new(now.AddDate(0, 0, -readDays))
	}
	insertNotification(t, client, user, typ, readAt, now.AddDate(0, 0, -days))
}

func remainingTypes(t *testing.T, client *laraveltest.Client) []string {
	t.Helper()

	types, err := db.Table("delivered_notifications").OrderBy("id").Pluck[string](client.Context(), "type")
	if err != nil {
		t.Fatal(err)
	}

	return types
}

func TestNothingIsPrunedWhileNoWindowIsConfigured(t *testing.T) {
	client := newApp(t)
	storeAged(t, client, newUser(t, client), "test.old", 3650, -1)

	client.Command("notification-delivery:prune").
		AssertSuccessful().
		AssertErrorOutputContains("No retention window configured")

	// Never deleting is the default on purpose: a record of who was invited
	// when can be the reason somebody still has access years later.
	if n := countRows(t, client, "delivered_notifications"); n != 1 {
		t.Errorf("kept %d rows, want 1", n)
	}
}

func TestNotificationsPastTheSharedWindowArePruned(t *testing.T) {
	client := newApp(t, laraveltest.Env(map[string]string{"NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS": "30"}))
	user := newUser(t, client)
	storeAged(t, client, user, "test.old", 60, -1)
	storeAged(t, client, user, "test.recent", 5, -1)

	client.Command("notification-delivery:prune").
		AssertSuccessful().
		AssertErrorOutputContains("Pruned 1 stored notifications.")

	if got := remainingTypes(t, client); !slices.Equal(got, []string{"test.recent"}) {
		t.Errorf("kept %v", got)
	}
}

func TestReadNotificationsArePrunedOnTheirOwnShorterWindow(t *testing.T) {
	client := newApp(t, laraveltest.Env(map[string]string{"NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS_READ": "7"}))
	user := newUser(t, client)
	storeAged(t, client, user, "test.read", 20, 10)
	storeAged(t, client, user, "test.unread", 20, -1)

	client.Command("notification-delivery:prune").AssertSuccessful()

	if got := remainingTypes(t, client); !slices.Equal(got, []string{"test.unread"}) {
		t.Errorf("kept %v", got)
	}
}

func TestBothWindowsMayComeFromTheCommandLine(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storeAged(t, client, user, "test.read", 5, 4)
	storeAged(t, client, user, "test.old", 40, -1)
	storeAged(t, client, user, "test.recent", 1, -1)

	client.Command("notification-delivery:prune --days=30 --read-days=3").
		AssertSuccessful().
		AssertErrorOutputContains("Pruned 2 stored notifications.")

	if got := remainingTypes(t, client); !slices.Equal(got, []string{"test.recent"}) {
		t.Errorf("kept %v", got)
	}
}

func TestEveryReadNotificationIsPrunedOnAWindowOfZeroDays(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storeAged(t, client, user, "test.read", 0, 0)
	storeAged(t, client, user, "test.unread", 0, -1)

	client.Command("notification-delivery:prune --read-days=0").
		AssertSuccessful().
		AssertErrorOutputContains("Pruned 1 stored notifications.")

	if got := remainingTypes(t, client); !slices.Equal(got, []string{"test.unread"}) {
		t.Errorf("kept %v", got)
	}
}

func TestANegativeWindowIsRefusedRatherThanClampedToNow(t *testing.T) {
	client := newApp(t)
	storeAged(t, client, newUser(t, client), "test.recent", 1, -1)

	// Clamping would read as "delete everything older than now", the one
	// outcome a typo in a retention setting must never produce.
	client.Command("notification-delivery:prune --days=-5").
		AssertExitCode(2).
		AssertErrorOutputContains("must not be negative")
	client.Command("notification-delivery:prune --read-days=soon").
		AssertExitCode(2).
		AssertErrorOutputContains("whole number of days")

	if n := countRows(t, client, "delivered_notifications"); n != 1 {
		t.Errorf("kept %d rows, want 1", n)
	}
}

func TestPruningWorksInChunks(t *testing.T) {
	client := newApp(t, laraveltest.Env(map[string]string{"NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS": "1"}))
	user := newUser(t, client)
	values := make([]db.Values, 0, 2500)
	old := date.Now(client.Context()).AddDate(0, 0, -10)
	for range 2500 {
		values = append(values, db.Values{
			"notifiable_type": "user", "notifiable_id": user.ID, "type": "test.old",
			"payload": "{}", "created_at": old, "updated_at": old,
		})
	}
	for chunk := range slices.Chunk(values, 500) {
		if err := db.Table("delivered_notifications").Insert(client.Context(), chunk...); err != nil {
			t.Fatal(err)
		}
	}

	client.Command("notification-delivery:prune").
		AssertSuccessful().
		AssertErrorOutputContains("Pruned 2500 stored notifications.")

	if n := countRows(t, client, "delivered_notifications"); n != 0 {
		t.Errorf("kept %d rows, want none", n)
	}
}
