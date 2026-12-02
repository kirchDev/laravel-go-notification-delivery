package delivery_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/broadcasttest"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/notificationtest"
	"go.laravel.com/queuetest"
	"go.laravel.com/schema"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
)

func TestAChannelThePolicyRefusesIsDropped(t *testing.T) {
	client := newApp(t, withPolicy(DropEverything{}))

	assertKeys(t, immediate(t, client, newUser(t, client), Invited), "inbox", "live")
}

func TestThePolicyIsNeverAskedAboutAChannelThatDoesNotInterrupt(t *testing.T) {
	policy := &CountingSuppression{}
	client := newApp(t, withPolicy(policy))
	user := newUser(t, client)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)

	// Live is not quietable, and mail is off: there is nothing to ask about.
	decide(t, client, user, Invited)

	if policy.Calls() != 0 {
		t.Errorf("the policy was asked %d times, want never", policy.Calls())
	}
}

// heldBack installs the fakes a deferral test needs: the queue fake holds
// the job, and the broadcast fake keeps the inbox's broadcast off the queue.
func heldBack(t *testing.T, with ...laraveltest.Option) (*laraveltest.Client, *queuetest.Fake) {
	t.Helper()

	client := newApp(t, append([]laraveltest.Option{withPolicy(DeferMail{})}, with...)...)
	broadcasttest.New(client)

	return client, queuetest.New(client)
}

func TestADeferredChannelIsHeldBackAndAJobScheduled(t *testing.T) {
	client, queue := heldBack(t)
	sent := notificationtest.New(client)
	user := newUser(t, client)

	decision := decide(t, client, user, Invited)
	assertKeys(t, keys(decision.Immediate), "inbox", "live")
	if len(decision.Deferred) != 1 || decision.Deferred[0].Channel.Key() != "mail" || decision.Deferred[0].Delay != 120*time.Second {
		t.Fatalf("deferred %+v", decision.Deferred)
	}

	send(t, client, notificationOf(Invited), user)

	sent.AssertNothingSent()
	queue.AssertPushed(func(job queuetest.Job[delivery.DeliverDeferred]) bool {
		j := job.Job
		return job.Delay == 120*time.Second && j.Channel == "mail" && j.Type == Invited.Key &&
			j.NotifiableType == "user" && j.NotifiableID == formatID(user.ID) &&
			j.Held.Email != nil && j.Held.Email.Subject == "notification.test.member.invited"
	})
}

func pushedJob(t *testing.T, queue *queuetest.Fake) delivery.DeliverDeferred {
	t.Helper()

	jobs := queue.Pushed[delivery.DeliverDeferred]()
	if len(jobs) != 1 {
		t.Fatalf("pushed %d deferred jobs, want 1", len(jobs))
	}

	return jobs[0].Job
}

func TestTheHeldBackChannelIsDeliveredWhileTheNotificationIsUnread(t *testing.T) {
	client, queue := heldBack(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Invited), user)
	job := pushedJob(t, queue)
	sent := notificationtest.New(client)

	client.Attempt(job).AssertSucceeded()

	sent.AssertSentTo(user, func(s notificationtest.Sent[delivery.Gated]) bool {
		return s.Notification.Deferred && s.Notification.Type.Key == Invited.Key &&
			s.Mail != nil && s.Mail.Subject == "notification.test.member.invited" &&
			len(s.Mail.To) == 1 && s.Mail.To[0].Email == user.Email
	})
}

func TestTheHeldBackChannelIsDiscardedOnceTheNotificationIsRead(t *testing.T) {
	client, queue := heldBack(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Invited), user)
	job := pushedJob(t, queue)
	sent := notificationtest.New(client)

	// Whoever saw the toast has read it by now; whoever was away has not.
	// That is the whole of the escalation logic.
	if _, err := delivery.MarkAllAsRead(client.Context(), user); err != nil {
		t.Fatal(err)
	}
	client.Attempt(job).AssertSucceeded()

	sent.AssertNothingSent()
}

func TestTheHeldBackChannelIsDeliveredWhenANewerUnreadOneOfTheTypeArrived(t *testing.T) {
	client, queue := heldBack(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Invited), user)
	job := pushedJob(t, queue)
	if _, err := delivery.MarkAllAsRead(client.Context(), user); err != nil {
		t.Fatal(err)
	}
	insertNotification(t, client, user, Invited.Key, nil, date.Now(client.Context()).Add(time.Second))
	sent := notificationtest.New(client)

	client.Attempt(job).AssertSucceeded()

	sent.AssertSentTo[delivery.Gated](user)
}

func TestTheHeldBackChannelIsDeliveredEvenWhileThePolicyWouldDeferItAgain(t *testing.T) {
	client, queue := heldBack(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Invited), user)
	job := pushedJob(t, queue)
	sent := notificationtest.New(client)

	// The hold already was the policy's verdict. Asking again would defer a
	// recipient who stays present past the delay once more.
	client.Attempt(job).AssertSucceeded()

	sent.AssertSentTo[delivery.Gated](user)
	queue.AssertPushedTimes[delivery.DeliverDeferred](1)
}

func TestThePolicyCannotDropAHeldBackChannelOnTheSecondPass(t *testing.T) {
	client, queue := heldBack(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Invited), user)
	job := pushedJob(t, queue)

	dropping := newApp(t, withPolicy(DropEverything{}))
	user = newUser(t, dropping)
	sent := notificationtest.New(dropping)

	dropping.Attempt(job).AssertSucceeded()

	sent.AssertSentTo[delivery.Gated](user)
}

func TestAHeldBackChannelSwitchedOffInTheMeantimeIsDiscarded(t *testing.T) {
	client, queue := heldBack(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Invited), user)
	job := pushedJob(t, queue)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)
	sent := notificationtest.New(client)

	client.Attempt(job).AssertSucceeded()

	sent.AssertNothingSent()
}

func TestAHeldBackChannelForAnUnsavedRecipientGoesToItsAddress(t *testing.T) {
	client, queue := heldBack(t)
	ghost := &User{Name: "Ghost", Email: "ghost@example.com"}
	send(t, client, notificationOf(Invited), ghost)
	job := pushedJob(t, queue)
	if job.MailTo == nil || job.MailTo.Email != "ghost@example.com" || job.NotifiableID != "" {
		t.Fatalf("held %+v", job)
	}
	sent := notificationtest.New(client)

	client.Attempt(job).AssertSucceeded()

	sent.AssertSent(func(s notificationtest.Sent[delivery.Gated]) bool {
		return s.Mail != nil && s.Mail.To[0].Email == "ghost@example.com"
	})
}

func TestAHeldBackChannelForADeletedRecipientIsDiscarded(t *testing.T) {
	client, queue := heldBack(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Invited), user)
	job := pushedJob(t, queue)
	if _, err := db.Table("users").WhereEq("id", user.ID).Delete(client.Context()); err != nil {
		t.Fatal(err)
	}
	sent := notificationtest.New(client)

	client.Attempt(job).AssertSucceeded()

	sent.AssertNothingSent()
}

func TestAHeldBackChannelNeedsTheRecipientsModelInTheMorphs(t *testing.T) {
	client, queue := heldBack(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Morphs = nil
	}))
	send(t, client, notificationOf(Invited), newUser(t, client))

	client.Attempt(pushedJob(t, queue)).AssertFailed()
}

func TestAHeldBackPushIsDeliveredAfterItsDelay(t *testing.T) {
	client, queue := heldBack(t, withConfig(func(cfg *delivery.Config) {
		cfg.Types = append(cfg.Types, PushAlert)
		cfg.Suppression.Policy = DeferMail{}
	}))
	user := newUser(t, client)
	send(t, client, notificationOf(PushAlert), user)
	job := pushedJob(t, queue)

	// The job travels through the queue as JSON.
	encoded, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	var decoded delivery.DeliverDeferred
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	sent := notificationtest.New(client)

	client.Attempt(decoded).AssertSucceeded()

	sent.AssertSentTo(user, func(s notificationtest.Sent[delivery.Gated]) bool {
		message, ok := s.Message[PushMessage]()

		return ok && message.Title == PushAlert.Key && s.Mail == nil
	})
}

func TestAHeldBackChannelOfATypeNoLongerRegisteredUsesWhatTheJobRecorded(t *testing.T) {
	client, queue := heldBack(t)
	user := newUser(t, client)
	send(t, client, notificationOf(Invited), user)
	job := pushedJob(t, queue)

	later := newApp(t, withConfig(func(cfg *delivery.Config) { cfg.Types = nil }))
	user = newUser(t, later)
	sent := notificationtest.New(later)
	later.Attempt(job).AssertSucceeded()
	sent.AssertSentTo[delivery.Gated](user)

	// The group recorded with the job still answers.
	storePreference(t, later, user, Organisation, delivery.Mail, delivery.Off)
	later.Attempt(job).AssertSucceeded()
	sent.AssertSentTimes[delivery.Gated](1)
}

func TestNothingIsSuppressedByDefault(t *testing.T) {
	verdict := delivery.NeverSuppress{}.Decide(context.Background(), nil, Invited, delivery.Mail)

	if !verdict.Sends() || verdict.Drops() || verdict.Defers() || verdict.Delay() != 0 {
		t.Errorf("got %+v, want a send", verdict)
	}
}

func TestADelayOfZeroIsASend(t *testing.T) {
	// Holding something back for no time at all only buys a queue
	// round-trip and a second chance to lose it.
	if !delivery.Defer(0).Sends() || !delivery.Defer(-5*time.Second).Sends() {
		t.Error("a delay of zero or less defers")
	}
	if got := delivery.Defer(30 * time.Second); !got.Defers() || got.Delay() != 30*time.Second {
		t.Errorf("got %+v, want a 30 second deferral", got)
	}
	if !delivery.Drop().Drops() {
		t.Error("a drop does not drop")
	}
}

func TestADeferredMailWritesExactlyOneInboxRow(t *testing.T) {
	client, _ := heldBack(t)

	send(t, client, notificationOf(Invited), newUser(t, client))

	if n := countRows(t, client, "delivered_notifications"); n != 1 {
		t.Errorf("stored %d rows, want 1", n)
	}
}

func TestThePolicyIsSkippedForAChannelTheRecipientWantsAlways(t *testing.T) {
	policy := &CountingSuppression{}
	client := newApp(t, withPolicy(policy))
	user := newUser(t, client)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Always)

	assertKeys(t, immediate(t, client, user, Invited), "inbox", "live", "mail")
	if policy.Calls() != 0 {
		t.Errorf("the policy was asked %d times, want never", policy.Calls())
	}
}

func TestAChannelTheRecipientWantsAlwaysIsNeitherDroppedNorDeferred(t *testing.T) {
	for name, policy := range map[string]delivery.SuppressionPolicy{"drop": DropEverything{}, "defer": DeferMail{}} {
		t.Run(name, func(t *testing.T) {
			client := newApp(t, withPolicy(policy))
			queue := queuetest.New(client)
			broadcasttest.New(client)
			user := newUser(t, client)
			storePreference(t, client, user, Invited, delivery.Mail, delivery.Always)

			send(t, client, notificationOf(Invited), user)

			assertKeys(t, immediate(t, client, user, Invited), "inbox", "live", "mail")
			queue.AssertNotPushed[delivery.DeliverDeferred]()
		})
	}
}

func TestAGroupRowMayAskForAlwaysOnEveryTypeInIt(t *testing.T) {
	client := newApp(t, withPolicy(DropEverything{}))
	user := newUser(t, client)
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.Always)

	assertKeys(t, immediate(t, client, user, Invited), "inbox", "live", "mail")
}

func TestATypeRowPutsAChannelBackUnderThePolicyItsGroupBypasses(t *testing.T) {
	client := newApp(t, withPolicy(DropEverything{}))
	user := newUser(t, client)
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.Always)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.WhenAway)

	assertKeys(t, immediate(t, client, user, Invited), "inbox", "live")
}

func TestThePolicyIsSkippedForAChannelTheTypeDeclaresAlways(t *testing.T) {
	client := newApp(t, withPolicy(DropEverything{}))

	assertKeys(t, immediate(t, client, newUser(t, client), SecurityAlert), "inbox", "live", "mail")
}

func TestAStoredRowOverridesATypeThatDeclaresAlways(t *testing.T) {
	cases := map[string]struct {
		target     delivery.Target
		preference delivery.Preference
	}{
		"type row, when away":  {SecurityAlert, delivery.WhenAway},
		"group row, when away": {Organisation, delivery.WhenAway},
		"group row, off":       {Organisation, delivery.Off},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			client := newApp(t, withPolicy(DropEverything{}))
			user := newUser(t, client)
			storePreference(t, client, user, c.target, delivery.Mail, c.preference)

			assertKeys(t, immediate(t, client, user, SecurityAlert), "inbox", "live")
		})
	}
}

var devicesTable = db.Migration{Name: "2026_01_01_000001_create_user_devices_table", Run: func(ctx context.Context) error {
	// The device-sessions table, with only the columns the policy reads.
	return schema.Create(ctx, "user_devices", func(table *schema.Blueprint) {
		table.ID()
		table.BigInteger("user_id").Unsigned()
		table.Timestamp("last_seen_at").Nullable()
		table.Timestamp("revoked_at").Nullable()
		table.Timestamps()
	})
}}

func presenceApp(t *testing.T, env map[string]string) *laraveltest.Client {
	t.Helper()

	env["NOTIFICATION_DELIVERY_SUPPRESSION_POLICY"] = "device_sessions"

	return newApp(t, laraveltest.Env(env), laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Migrations = append(options.Migrations, devicesTable)
	}))
}

func registerDevice(t *testing.T, client *laraveltest.Client, user *User, seenAgo time.Duration, revoked bool) {
	t.Helper()

	now := date.Now(client.Context())
	values := db.Values{"user_id": user.ID, "last_seen_at": now.Add(-seenAgo), "created_at": now, "updated_at": now}
	if revoked {
		values["revoked_at"] = now
	}
	if err := db.Table("user_devices").Insert(client.Context(), values); err != nil {
		t.Fatal(err)
	}
}

func verdictFor(client *laraveltest.Client, notifiable any, channel delivery.Channel) delivery.Verdict {
	return delivery.DeviceSessionSuppression{}.Decide(client.Context(), notifiable, Invited, channel)
}

func TestAPresentRecipientsQuietableChannelIsHeldBack(t *testing.T) {
	client := presenceApp(t, map[string]string{})
	user := newUser(t, client)
	registerDevice(t, client, user, 30*time.Second, false)

	if got := verdictFor(client, user, delivery.Mail); !got.Defers() || got.Delay() != 120*time.Second {
		t.Errorf("got %+v, want a two minute deferral", got)
	}
	if decision := decide(t, client, user, Invited); len(decision.Deferred) != 1 {
		t.Errorf("the configured policy did not hold mail back: %+v", decision)
	}
}

func TestARecipientNobodyHasSeenIsSentToStraightAway(t *testing.T) {
	client := presenceApp(t, map[string]string{})
	user := newUser(t, client)
	registerDevice(t, client, user, time.Hour, false)

	if got := verdictFor(client, user, delivery.Mail); !got.Sends() {
		t.Errorf("got %+v, want a send", got)
	}
}

func TestARevokedDeviceIsIgnored(t *testing.T) {
	client := presenceApp(t, map[string]string{})
	user := newUser(t, client)
	registerDevice(t, client, user, 10*time.Second, true)

	if got := verdictFor(client, user, delivery.Mail); !got.Sends() {
		t.Errorf("got %+v, want a send", got)
	}
}

func TestPresenceNeverHoldsBackAChannelThatDoesNotInterrupt(t *testing.T) {
	client := presenceApp(t, map[string]string{})
	user := newUser(t, client)
	registerDevice(t, client, user, 10*time.Second, false)

	if got := verdictFor(client, user, delivery.Live); !got.Sends() {
		t.Errorf("got %+v, want the toast sent", got)
	}
}

func TestPresenceSendsForANotifiableThatIsNotAModel(t *testing.T) {
	client := presenceApp(t, map[string]string{})

	if got := verdictFor(client, struct{}{}, delivery.Mail); !got.Sends() {
		t.Errorf("got %+v, want a send", got)
	}
}

func TestPresenceTakesBothWindowsFromTheEnvironment(t *testing.T) {
	client := presenceApp(t, map[string]string{
		"NOTIFICATION_DELIVERY_SUPPRESSION_PRESENCE_WINDOW": "10",
		"NOTIFICATION_DELIVERY_SUPPRESSION_DEFER":           "45",
	})
	user := newUser(t, client)
	registerDevice(t, client, user, 30*time.Second, false)
	if got := verdictFor(client, user, delivery.Mail); !got.Sends() {
		t.Errorf("got %+v outside the window, want a send", got)
	}

	registerDevice(t, client, user, 5*time.Second, false)
	if got := verdictFor(client, user, delivery.Mail); got.Delay() != 45*time.Second {
		t.Errorf("got %+v, want a 45 second deferral", got)
	}
}

func TestPresenceReadsARenamedDevicesTable(t *testing.T) {
	client := presenceApp(t, map[string]string{"DEVICE_SESSIONS_TABLE_DEVICES": "devices", "DEVICE_SESSIONS_USER_FOREIGN_KEY": "owner_id"})
	if err := schema.Create(client.Context(), "devices", func(table *schema.Blueprint) {
		table.ID()
		table.BigInteger("owner_id")
		table.Timestamp("last_seen_at").Nullable()
		table.Timestamp("revoked_at").Nullable()
	}); err != nil {
		t.Fatal(err)
	}
	user := newUser(t, client)
	if err := db.Table("devices").Insert(client.Context(), db.Values{"owner_id": user.ID, "last_seen_at": date.Now(client.Context())}); err != nil {
		t.Fatal(err)
	}

	if got := verdictFor(client, user, delivery.Mail); !got.Defers() {
		t.Errorf("got %+v, want a deferral read off the renamed table", got)
	}
}
