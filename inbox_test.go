package delivery_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/broadcast"
	"go.laravel.com/broadcasttest"
	"go.laravel.com/db"
	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
)

type storedRow struct {
	ID             int64                   `db:"id"`
	NotifiableType string                  `db:"notifiable_type"`
	NotifiableID   int64                   `db:"notifiable_id"`
	Type           string                  `db:"type"`
	Payload        db.JSON[map[string]any] `db:"payload"`
	ReadAt         *time.Time              `db:"read_at"`
}

func TestTheInboxStoresTheNotificationAndBroadcastsIt(t *testing.T) {
	client := newApp(t)
	events := eventtest.New(client, eventtest.Only(delivery.NotificationBroadcasted{}))
	user := newUser(t, client)

	send(t, client, TestNotification{T: Invited, Args: map[string]any{"organisation": "Acme"}}, user)

	row, err := db.Table("delivered_notifications").Sole[storedRow](client.Context())
	if err != nil {
		t.Fatal(err)
	}
	payload := row.Payload.V
	actions, _ := payload["actions"].([]any)
	if row.Type != Invited.Key || payload["name"] != "notification.test.member.invited" ||
		payload["payload"].(map[string]any)["organisation"] != "Acme" || len(actions) != 1 ||
		actions[0].(map[string]any)["name"] != "open" || row.ReadAt != nil ||
		row.NotifiableType != "user" || row.NotifiableID != user.ID {
		t.Fatalf("stored %+v", row)
	}
	if _, ok := payload["publicId"]; ok {
		t.Error("the row stores the public ID, which is its own key")
	}

	events.AssertDispatched(func(e delivery.NotificationBroadcasted) bool {
		return e.Notification.PublicID != nil && *e.Notification.PublicID == formatID(row.ID) &&
			e.Notification.Announce && e.Notifiable == any(user)
	})
}

func TestTheBroadcastDoesNotAnnounceWhenLiveIsSwitchedOff(t *testing.T) {
	client := newApp(t)
	events := eventtest.New(client, eventtest.Only(delivery.NotificationBroadcasted{}))
	user := newUser(t, client)
	storePreference(t, client, user, Invited, delivery.Live, delivery.Off)

	send(t, client, notificationOf(Invited), user)

	// The row and the broadcast still happen: only the interruption is off,
	// or the bell would show stale numbers until the next reload.
	if n := countRows(t, client, "delivered_notifications"); n != 1 {
		t.Fatalf("stored %d rows, want 1", n)
	}
	events.AssertDispatched(func(e delivery.NotificationBroadcasted) bool { return !e.Notification.Announce })
}

func TestATypeThatOptsOutOfTheFanOutIsStoredWithoutABroadcast(t *testing.T) {
	client := newApp(t)
	events := eventtest.New(client, eventtest.Only(delivery.NotificationBroadcasted{}))

	send(t, client, notificationOf(Digest), newUser(t, client))

	if n := countRows(t, client, "delivered_notifications"); n != 1 {
		t.Fatalf("stored %d rows, want 1", n)
	}
	events.AssertNotDispatched[delivery.NotificationBroadcasted]()
}

func TestTheBroadcastGoesToTheRecipientsPrivateChannel(t *testing.T) {
	client := newApp(t)
	broadcasts := broadcasttest.New(client)
	user := newUser(t, client)

	send(t, client, notificationOf(Invited), user)

	broadcasts.AssertBroadcasted(func(_ delivery.NotificationBroadcasted, b broadcasttest.Broadcast) bool {
		payload := b.Payload()
		_, hasActions := payload["actions"]
		_, hasPublicID := payload["publicId"]

		return slices.Equal(b.Channels, []broadcast.Channel{broadcast.Private("user." + formatID(user.ID))}) &&
			b.Name == "NotificationBroadcasted" && payload["name"] == "notification.test.member.invited" &&
			payload["announce"] == true && hasActions && hasPublicID
	})
}

func TestARecipientMayNameItsOwnBroadcastChannel(t *testing.T) {
	if got := delivery.ChannelName(namedChannel{}); got != "App.Members.7" {
		t.Errorf("got %q, want the channel the recipient names", got)
	}
	if got := delivery.ChannelName(&User{}); got != "user." {
		t.Errorf("got %q for a recipient without a key, want user.", got)
	}
}

type namedChannel struct{}

func (namedChannel) ReceivesBroadcastNotificationsOn() string { return "App.Members.7" }

func TestARecipientMayNameSeveralBroadcastChannels(t *testing.T) {
	for name, names := range map[string]namedChannels{
		"several": {"App.Members.7", "App.Teams.3"},
		"none":    nil,
	} {
		t.Run(name, func(t *testing.T) {
			if got := delivery.ChannelNames(names); !slices.Equal(got, names) {
				t.Errorf("got %q, want %q", got, names)
			}
			if got := delivery.ChannelName(names); got != strings.Join(names[:min(1, len(names))], "") {
				t.Errorf("got %q, want the first of %q", got, names)
			}
			var want []broadcast.Channel
			for _, channel := range names {
				want = append(want, broadcast.Private(channel))
			}
			// A delivery and a read go out on the same channels.
			for _, event := range []broadcast.Event{
				delivery.NotificationBroadcasted{Notifiable: names},
				delivery.NotificationRead{Notifiable: names},
			} {
				if got := event.BroadcastOn(); !slices.Equal(got, want) {
					t.Errorf("%T goes out on %v, want %v", event, got, want)
				}
			}
		})
	}
}

type namedChannels []string

func (n namedChannels) ReceivesBroadcastNotificationsOn() []string { return n }

func TestNothingIsStoredForARecipientWithoutAKey(t *testing.T) {
	client := newApp(t)

	send(t, client, notificationOf(Invited), &User{Name: "Ghost", Email: "ghost@example.com"})

	if n := countRows(t, client, "delivered_notifications"); n != 0 {
		t.Errorf("stored %d rows, want none", n)
	}
}

func TestAPreferenceStoredBetweenTwoSendsIsHonoured(t *testing.T) {
	client := newApp(t)
	events := eventtest.New(client, eventtest.Only(delivery.NotificationBroadcasted{}))
	user := newUser(t, client)

	send(t, client, notificationOf(Invited), user)
	storePreference(t, client, user, Invited, delivery.Live, delivery.Off)
	send(t, client, notificationOf(Invited), user)

	var announced []bool
	for _, e := range events.Dispatched[delivery.NotificationBroadcasted]() {
		announced = append(announced, e.Notification.Announce)
	}
	if !slices.Equal(announced, []bool{true, false}) {
		t.Errorf("announced %v, want [true false]", announced)
	}
}

func TestTheListIsTheRecipientsOwnNewestFirst(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	other := makeUser(t, client, "other@example.com", "Other")

	send(t, client, notificationOf(Removed), user)
	client.Travel(time.Second)
	send(t, client, notificationOf(Invited), user)
	send(t, client, notificationOf(Invited), other)

	list := stored(t, client, user, delivery.ListOptions{})
	if len(list) != 2 || list[0].Type != Invited.Key || list[1].Type != Removed.Key {
		t.Fatalf("listed %+v", list)
	}
	if list[0].NotifiableType != "user" || list[0].Payload.Name != "notification.test.member.invited" || list[0].IsRead() {
		t.Errorf("listed %+v", list[0])
	}
}

func TestTheListBreaksATieOnTheKey(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	client.Freeze()

	send(t, client, notificationOf(Removed), user)
	send(t, client, notificationOf(Invited), user)

	if list := stored(t, client, user, delivery.ListOptions{}); list[0].Type != Invited.Key {
		t.Errorf("listed %s first, want the later row", list[0].Type)
	}
}

func TestTheListLeavesOutReadNotificationsWhenAsked(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Removed), user)
	send(t, client, notificationOf(Invited), user)
	first := stored(t, client, user, delivery.ListOptions{})[1]
	markRead(t, client, user, first.ID)

	if n := len(stored(t, client, user, delivery.ListOptions{UnreadOnly: true})); n != 1 {
		t.Errorf("listed %d unread, want 1", n)
	}
}

func TestTheListHonoursTheLimit(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	for range 3 {
		send(t, client, notificationOf(Removed), user)
	}

	if n := len(stored(t, client, user, delivery.ListOptions{Limit: 2})); n != 2 {
		t.Errorf("listed %d, want 2", n)
	}
	if n := len(stored(t, client, user, delivery.ListOptions{})); n != 3 {
		t.Errorf("listed %d without a limit, want all 3 within the default", n)
	}
}

func TestTheUnreadCountIsTheRecipientsOwn(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	other := makeUser(t, client, "other@example.com", "Other")
	send(t, client, notificationOf(Removed), user)
	send(t, client, notificationOf(Invited), user)
	send(t, client, notificationOf(Invited), other)

	if n := unread(t, client, user); n != 2 {
		t.Errorf("counted %d unread, want 2", n)
	}
}

func TestOneNotificationIsMarkedRead(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Removed), user)
	row := stored(t, client, user, delivery.ListOptions{})[0]

	if !markRead(t, client, user, row.ID) {
		t.Fatal("the row did not move")
	}
	if !stored(t, client, user, delivery.ListOptions{})[0].IsRead() {
		t.Error("the row is still unread")
	}
}

func TestASecondReadDoesNotMoveTheTimestamp(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Removed), user)
	row := stored(t, client, user, delivery.ListOptions{})[0]
	markRead(t, client, user, row.ID)
	readAt := *stored(t, client, user, delivery.ListOptions{})[0].ReadAt
	client.Travel(time.Hour)

	if markRead(t, client, user, row.ID) {
		t.Error("a second read moved the row")
	}
	if got := *stored(t, client, user, delivery.ListOptions{})[0].ReadAt; !got.Equal(readAt) {
		t.Errorf("read at moved from %v to %v", readAt, got)
	}
}

func TestAnotherRecipientsRowIsOutOfReach(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	other := makeUser(t, client, "other@example.com", "Other")
	send(t, client, notificationOf(Removed), other)
	row := stored(t, client, other, delivery.ListOptions{})[0]

	if markRead(t, client, user, row.ID) {
		t.Error("a recipient marked another's row read")
	}
	if stored(t, client, other, delivery.ListOptions{})[0].IsRead() {
		t.Error("the other recipient's row is read")
	}
}

func TestEverythingIsMarkedReadAtOnce(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	other := makeUser(t, client, "other@example.com", "Other")
	send(t, client, notificationOf(Removed), user)
	send(t, client, notificationOf(Invited), user)
	send(t, client, notificationOf(Invited), other)

	moved, err := delivery.MarkAllAsRead(client.Context(), user)
	if err != nil || moved != 2 {
		t.Fatalf("moved %d (%v), want 2", moved, err)
	}
	if unread(t, client, user) != 0 || unread(t, client, other) != 1 {
		t.Error("mark-all reached beyond its recipient")
	}
}

func TestAnUnsavedRecipientIsAnsweredWithoutTheDatabase(t *testing.T) {
	client := newApp(t)
	ctx := client.Context()
	ghost := &User{Name: "Ghost"}

	list, err := delivery.List(ctx, ghost, delivery.ListOptions{})
	if err != nil || list == nil || len(list) != 0 {
		t.Errorf("listed %v (%v), want an empty list", list, err)
	}
	if n, err := delivery.CountUnread(ctx, ghost); err != nil || n != 0 {
		t.Errorf("counted %d (%v), want 0", n, err)
	}
	if n, err := delivery.MarkAllAsRead(ctx, ghost); err != nil || n != 0 {
		t.Errorf("marked %d (%v), want 0", n, err)
	}
	if moved, err := delivery.MarkAsRead(ctx, ghost, "1"); err != nil || moved {
		t.Errorf("marked %v (%v), want false", moved, err)
	}
}

func TestASingleReadIsAnnouncedWithItsIDAndTheNewCount(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Removed), user)
	send(t, client, notificationOf(Invited), user)
	events := eventtest.New(client, eventtest.Only(delivery.NotificationRead{}))
	row := stored(t, client, user, delivery.ListOptions{})[1]

	markRead(t, client, user, row.ID)

	events.AssertDispatchedTimes[delivery.NotificationRead](1)
	events.AssertDispatched(func(e delivery.NotificationRead) bool {
		return e.Notifiable == any(user) && e.PublicID != nil && *e.PublicID == row.ID && e.UnreadCount == 1
	})
}

func TestMarkAllIsAnnouncedWithoutAnIDAndACountOfZero(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Removed), user)
	send(t, client, notificationOf(Invited), user)
	events := eventtest.New(client, eventtest.Only(delivery.NotificationRead{}))

	if _, err := delivery.MarkAllAsRead(client.Context(), user); err != nil {
		t.Fatal(err)
	}

	events.AssertDispatchedTimes[delivery.NotificationRead](1)
	events.AssertDispatched(func(e delivery.NotificationRead) bool {
		return e.PublicID == nil && e.UnreadCount == 0
	})
}

func TestNothingIsAnnouncedWhenNoRowMoved(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	other := makeUser(t, client, "other@example.com", "Other")
	send(t, client, notificationOf(Removed), user)
	send(t, client, notificationOf(Removed), other)
	own := stored(t, client, user, delivery.ListOptions{})[0]
	foreign := stored(t, client, other, delivery.ListOptions{})[0]
	markRead(t, client, user, own.ID)
	events := eventtest.New(client, eventtest.Only(delivery.NotificationRead{}))
	ctx := client.Context()

	markRead(t, client, user, own.ID)     // already read
	markRead(t, client, user, foreign.ID) // not theirs
	markRead(t, client, user, "999999")   // unknown
	markRead(t, client, user, "not-an-id")
	_, _ = delivery.MarkAllAsRead(ctx, user) // nothing unread
	_, _ = delivery.MarkAllAsRead(ctx, &User{Name: "Ghost"})

	events.AssertNotDispatched[delivery.NotificationRead]()
}

func TestAReadIsAnnouncedEvenForATypeThatDoesNotBroadcast(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	insertNotification(t, client, user, "test.bulk", nil, time.Now())
	events := eventtest.New(client, eventtest.Only(delivery.NotificationRead{}))

	if _, err := delivery.MarkAllAsRead(client.Context(), user); err != nil {
		t.Fatal(err)
	}

	events.AssertDispatched[delivery.NotificationRead]()
}

func TestAReadIsBroadcastOnTheRecipientsPrivateChannelUnderItsOwnName(t *testing.T) {
	user := &User{ID: 3}
	e := delivery.NotificationRead{Notifiable: user, PublicID: new("42"), UnreadCount: 3}

	if got := e.BroadcastOn(); !slices.Equal(got, []broadcast.Channel{broadcast.Private("user.3")}) {
		t.Errorf("broadcast on %v", got)
	}
	encoded, _ := json.Marshal(e.BroadcastWith())
	if e.BroadcastAs() != "NotificationRead" || string(encoded) != `{"publicId":"42","unreadCount":3}` {
		t.Errorf("broadcast %s as %s", encoded, e.BroadcastAs())
	}
}

func TestTheStoredPayloadReadsBackAsWritten(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	send(t, client, TestNotification{T: Invited, Args: map[string]any{"organisation": "Acme"}}, user)

	payload := stored(t, client, user, delivery.ListOptions{})[0].Payload

	if payload.Name != "notification.test.member.invited" || payload.Payload["organisation"] != "Acme" ||
		payload.Actions[0].Label != "action.open" {
		t.Errorf("read back %+v", payload)
	}
	// Neither field is stored: the public ID is the row's own key, and the
	// toast verdict describes a moment that has passed.
	if payload.PublicID != nil || payload.Announce {
		t.Errorf("read back delivery fields %+v", payload)
	}
}

func markRead(t testing.TB, client *laraveltest.Client, user *User, id string) bool {
	t.Helper()

	moved, err := delivery.MarkAsRead(client.Context(), user, id)
	if err != nil {
		t.Fatalf("marking read: %v", err)
	}

	return moved
}

func unread(t testing.TB, client *laraveltest.Client, user *User) int {
	t.Helper()

	n, err := delivery.CountUnread(client.Context(), user)
	if err != nil {
		t.Fatalf("counting unread: %v", err)
	}

	return n
}
