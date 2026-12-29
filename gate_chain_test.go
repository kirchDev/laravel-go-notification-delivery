package delivery_test

import (
	"context"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/notification"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
)

func TestEveryDefaultChannelIsSentWhenTheRecipientSaidNothing(t *testing.T) {
	client := newApp(t)

	assertKeys(t, immediate(t, client, newUser(t, client), Invited), "inbox", "live", "mail")
}

func TestALockedChannelIsKeptWhateverTheRecipientAsksFor(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)

	// Gate 2 stops the chain before the preference is read, so the row has
	// to be written directly: SetPreference refuses the inbox.
	err := db.Table("notification_preferences").Insert(client.Context(), db.Values{
		"notifiable_type": "user", "notifiable_id": user.ID, "type": Invited.Key, "channel": "inbox", "enabled": false,
	})
	if err != nil {
		t.Fatal(err)
	}

	assertKeys(t, immediate(t, client, user, Invited), "inbox", "live", "mail")
}

func TestAPreferenceForAChannelThatIsNotConfigurableIsRefused(t *testing.T) {
	client := newApp(t)

	err := delivery.SetPreference(client.Context(), newUser(t, client), Invited, delivery.Inbox, delivery.Off)

	var refused *delivery.NotConfigurableError
	if !errorsAs(err, &refused) || refused.StatusCode() != 422 {
		t.Fatalf("got %v, want a NotConfigurableError", err)
	}
}

func TestAChannelTheRecipientSwitchedOffIsDropped(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)

	assertKeys(t, immediate(t, client, user, Invited), "inbox", "live")
}

func TestAChannelOffByDefaultIsKeptOnceTheRecipientSwitchesItOn(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)

	assertKeys(t, immediate(t, client, user, OptIn), "inbox")

	storePreference(t, client, user, OptIn, delivery.Mail, delivery.WhenAway)

	assertKeys(t, immediate(t, client, user, OptIn), "inbox", "mail")
}

func TestAChannelTheRecipientCannotReceiveOnIsDropped(t *testing.T) {
	client := newApp(t, withConfig(func(cfg *delivery.Config) { cfg.Types = append(cfg.Types, PushAlert) }))

	// Push is available only to a user with a name, standing in for "has a
	// device registered". Gate 1 turns it down before any preference.
	assertKeys(t, immediate(t, client, makeUser(t, client, "a@example.com", ""), PushAlert), "inbox")
	assertKeys(t, immediate(t, client, makeUser(t, client, "b@example.com", "Named"), PushAlert), "inbox", "push")
}

func TestMailIsDroppedForARecipientWithoutAnAddress(t *testing.T) {
	client := newApp(t)

	assertKeys(t, immediate(t, client, makeUser(t, client, "", "User"), Invited), "inbox", "live")
}

func TestMailIsUnavailableToANotifiableThatHasNoAddress(t *testing.T) {
	client := newApp(t)
	ctx := client.Context()

	if delivery.Mail.AvailableFor(ctx, struct{}{}) {
		t.Error("mail is available to a value without an address")
	}
	if delivery.Mail.AvailableFor(ctx, notification.Routes{"slack": "#ops"}) {
		t.Error("mail is available to routes without a mail entry")
	}
}

func TestAGroupPreferenceStandsInForEveryTypeInIt(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.Off)

	assertKeys(t, immediate(t, client, user, Invited), "inbox", "live")
}

func TestATypePreferenceWinsOverItsGroup(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.Off)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.WhenAway)

	assertKeys(t, immediate(t, client, user, Invited), "inbox", "live", "mail")
}

func TestAnUngroupedTypeStopsAtItsOwnRow(t *testing.T) {
	client := newApp(t, withConfig(func(cfg *delivery.Config) { cfg.Types = append(cfg.Types, Plain) }))
	user := newUser(t, client)
	storePreference(t, client, user, Organisation, delivery.Mail, delivery.Off)

	assertKeys(t, immediate(t, client, user, Plain), "inbox", "live", "mail")
}

func TestTheChainDecidesPerRecipient(t *testing.T) {
	client := newApp(t)
	one := makeUser(t, client, "one@example.com", "One")
	two := makeUser(t, client, "two@example.com", "Two")
	storePreference(t, client, two, Invited, delivery.Mail, delivery.Off)

	if !decide(t, client, one, Invited).Delivers(delivery.Mail) {
		t.Error("mail is not delivered to the recipient who left it on")
	}
	if decide(t, client, two, Invited).Delivers(delivery.Mail) {
		t.Error("mail is delivered to the recipient who switched it off")
	}
}

func TestTheDecisionReportsWhatItDropped(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	storePreference(t, client, user, Invited, delivery.Mail, delivery.Off)

	decision := decide(t, client, user, Invited)

	assertKeys(t, keys(decision.Dropped), "mail")
	if len(decision.Deferred) != 0 || !decision.Announces() {
		t.Errorf("got %+v, want nothing deferred and an announcement", decision)
	}
}

func TestAnUnsavedRecipientHasNoStoredPreferences(t *testing.T) {
	client := newApp(t)

	assertKeys(t, immediate(t, client, &User{Name: "Ghost", Email: "ghost@example.com"}, Invited), "inbox", "live", "mail")
}

func TestATypeThatOnlyLocksTheInboxReachesOnlyTheInbox(t *testing.T) {
	client := newApp(t)

	assertKeys(t, immediate(t, client, newUser(t, client), Removed), "inbox")
}

func TestATypeWithoutChannelsDeliversNothing(t *testing.T) {
	client := newApp(t)

	assertKeys(t, immediate(t, client, newUser(t, client), delivery.Type{Key: "test.empty"}))
}

func TestTheChainRunsOncePerRecipientAndSend(t *testing.T) {
	policy := &CountingSuppression{}
	client := newApp(t, withPolicy(policy))

	send(t, client, notificationOf(Invited), newUser(t, client))

	// One decision serves the inbox's announcement and every channel, so a
	// clock-reading policy has no second chance to disagree with itself.
	if policy.Calls() != 1 {
		t.Errorf("the policy was asked %d times, want once", policy.Calls())
	}
}

func TestOnDemandRoutesReceiveMailButNoInbox(t *testing.T) {
	client := newApp(t)
	ctx := client.Context()
	routes := notification.Routes{"mail": mailAddress("ops@example.com")}

	assertKeys(t, immediate(t, client, routes, Invited), "inbox", "live", "mail")
	if err := delivery.Send(ctx, onDemand{notificationOf(Invited)}, any(routes)); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, client, "delivered_notifications"); n != 0 {
		t.Errorf("stored %d rows for an on-demand recipient, want none", n)
	}
}

// onDemand sends TestNotification to any notifiable.
type onDemand struct{ TestNotification }

func (n onDemand) Payload(ctx context.Context, _ any) delivery.Payload {
	return n.TestNotification.Payload(ctx, nil)
}

func (n onDemand) Messages(ctx context.Context, _ any) (notification.Messages, error) {
	return n.TestNotification.Messages(ctx, nil)
}
