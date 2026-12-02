package delivery_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"go.laravel.com/db"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
)

func TestTheCoreChannelsAreListedInTheirOrder(t *testing.T) {
	client := newApp(t, withConfig(func(cfg *delivery.Config) { cfg.Channels = cfg.Channels[:3] }))

	assertKeys(t, keys(delivery.From(client.Context()).Channels()), "inbox", "live", "mail")
}

func TestAnApplicationsOwnChannelsJoinTheCoreOnes(t *testing.T) {
	client := newApp(t)
	d := delivery.From(client.Context())

	assertKeys(t, keys(d.Channels()), "inbox", "live", "mail", "push")
	if push, ok := d.Channel("push"); !ok || !push.Quietable() || push.Order() != 30 {
		t.Errorf("found %+v", push)
	}
	if _, ok := d.Channel("sms"); ok {
		t.Error("found a channel nobody registered")
	}
}

func TestTheFirstRegisteredChannelWinsACollidingKeyWhateverItsOrder(t *testing.T) {
	overriding := delivery.NewChannel[PushMessage]("mail", delivery.ChannelOptions{Order: 99})
	client := newApp(t, withConfig(func(cfg *delivery.Config) {
		cfg.Channels = append([]delivery.Channel{overriding}, cfg.Channels...)
	}))
	d := delivery.From(client.Context())

	assertKeys(t, keys(d.Channels()), "inbox", "live", "push", "mail")
	if mail, _ := d.Channel("mail"); mail.Order() != 99 {
		t.Errorf("the core mail channel won over the application's own")
	}
}

func TestTheRegisteredTypesAreListedInOrder(t *testing.T) {
	client := newApp(t)
	d := delivery.From(client.Context())

	var got []string
	for _, typ := range d.Types() {
		got = append(got, typ.Key)
	}
	assertKeys(t, got, "test.member.invited", "test.member.removed", "test.digest", "test.opt.in")
	if typ, ok := d.Type("test.digest"); !ok || !typ.Definition.NoBroadcast {
		t.Errorf("found %+v", typ)
	}
	if _, ok := d.Type("test.unknown"); ok {
		t.Error("found a type nobody registered")
	}
}

func TestTheCoreChannelsDescribeThemselves(t *testing.T) {
	if delivery.Inbox.Configurable() || !delivery.Live.Configurable() || !delivery.Mail.Configurable() {
		t.Error("only the inbox may not be switched")
	}
	if delivery.Inbox.Quietable() || delivery.Live.Quietable() || !delivery.Mail.Quietable() {
		t.Error("only mail is quietable")
	}
	if delivery.Inbox.Key() != "inbox" || delivery.Live.Key() != "live" || delivery.Mail.Key() != "mail" {
		t.Error("a core channel stores the wrong key")
	}
	if !delivery.Inbox.AvailableFor(t.Context(), struct{}{}) || !delivery.Live.AvailableFor(t.Context(), struct{}{}) {
		t.Error("the inbox and live are available to everyone")
	}
}

func TestADefinitionDerivesItsChannelsFromItsDefaultAndLockedLists(t *testing.T) {
	d := delivery.Definition{
		Default: []delivery.Channel{delivery.Mail, delivery.Live},
		Locked:  []delivery.Channel{delivery.Inbox},
	}

	assertKeys(t, keys(d.Channels()), "inbox", "live", "mail")
	if !d.Knows(delivery.Mail) || d.Knows(Push) || !d.IsLocked(delivery.Inbox) || !d.IsDefault(delivery.Inbox) || !d.IsDefault(delivery.Mail) || d.NoBroadcast {
		t.Errorf("misdescribed %+v", d)
	}
}

func TestAChannelInBothListsIsListedOnce(t *testing.T) {
	d := delivery.Definition{
		Default: []delivery.Channel{delivery.Inbox, delivery.Mail},
		Locked:  []delivery.Channel{delivery.Inbox},
	}

	assertKeys(t, keys(d.Channels()), "inbox", "mail")
}

func TestAnExplicitListMayBeWiderThanTheDefaults(t *testing.T) {
	d := delivery.Definition{
		Locked:    []delivery.Channel{delivery.Inbox},
		Available: []delivery.Channel{delivery.Inbox, delivery.Mail},
	}

	if !d.Knows(delivery.Mail) || d.IsDefault(delivery.Mail) {
		t.Errorf("misdescribed %+v", d)
	}
}

func TestALockedChannelAnExplicitListForgotIsStillKnown(t *testing.T) {
	// A definition that could drop a locked channel would drop the inbox
	// row, the one delivery a lock exists to guarantee.
	d := delivery.Definition{
		Locked:    []delivery.Channel{delivery.Inbox},
		Available: []delivery.Channel{delivery.Mail},
	}

	assertKeys(t, keys(d.Channels()), "inbox", "mail")
	if !d.Knows(delivery.Inbox) || d.IsDefault(delivery.Mail) {
		t.Errorf("misdescribed %+v", d)
	}
}

func TestAnEmptyExplicitListOffersOnlyTheLockedChannels(t *testing.T) {
	d := delivery.Definition{
		Default:   []delivery.Channel{delivery.Mail},
		Locked:    []delivery.Channel{delivery.Inbox},
		Available: []delivery.Channel{},
	}

	assertKeys(t, keys(d.Channels()), "inbox")
}

func TestAChannelDeclaredAlwaysIsKnownAndOnByDefault(t *testing.T) {
	d := delivery.Definition{
		Locked:    []delivery.Channel{delivery.Inbox},
		Available: []delivery.Channel{delivery.Live},
		Always:    []delivery.Channel{delivery.Mail},
	}

	assertKeys(t, keys(d.Channels()), "inbox", "live", "mail")
	if !d.IsDefault(delivery.Mail) || d.DefaultPreference(delivery.Mail) != delivery.Always || d.DefaultPreference(delivery.Live) != delivery.Off {
		t.Errorf("misdescribed %+v", d)
	}
}

func TestADefaultReadsAsWhenAwayOrAsOnForAChannelThatIsNeverQuiet(t *testing.T) {
	d := delivery.Definition{
		Default: []delivery.Channel{delivery.Live, delivery.Mail},
		Locked:  []delivery.Channel{delivery.Inbox},
	}

	if d.DefaultPreference(delivery.Mail) != delivery.WhenAway || d.DefaultPreference(delivery.Live) != delivery.On || d.DefaultPreference(delivery.Inbox) != delivery.On {
		t.Error("misread the defaults")
	}
	if (delivery.Definition{Locked: []delivery.Channel{delivery.Mail}}).DefaultPreference(delivery.Mail) != delivery.Always {
		t.Error("a locked quietable channel skips the policy, so it reads as always")
	}
}

func TestAPayloadSeparatesWhatIsStoredFromWhatIsBroadcast(t *testing.T) {
	client := newApp(t)
	user := newUser(t, client)
	send(t, client, TestNotification{T: Invited, Args: map[string]any{"org": "Acme"}}, user)

	raw, err := db.Table("delivered_notifications").Value[string](client.Context(), "payload")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"name":"notification.test.member.invited","payload":{"org":"Acme"},"actions":[{"name":"open","payload":{"id":1},"label":"action.open"}]}`
	if raw != want {
		t.Errorf("stored %s, want %s", raw, want)
	}
}

func TestAPayloadRoundTripsThroughJSON(t *testing.T) {
	payload := delivery.Payload{
		Name:     "n.invited",
		Payload:  map[string]any{"org": "Acme"},
		Actions:  []delivery.Action{{Name: "open", Payload: map[string]any{"id": float64(1)}, Label: "action.open"}},
		PublicID: new("7"),
		Announce: true,
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var decoded delivery.Payload
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, payload) {
		t.Errorf("round-tripped %+v, want %+v", decoded, payload)
	}
}

func TestAnEmptyPayloadEncodesAsAFrontendExpects(t *testing.T) {
	encoded, _ := json.Marshal(delivery.Payload{Name: "n", Actions: []delivery.Action{{Name: "open"}}})

	if want := `{"name":"n","payload":{},"actions":[{"name":"open","payload":{},"label":""}],"publicId":null,"announce":false}`; string(encoded) != want {
		t.Errorf("encoded %s, want %s", encoded, want)
	}
}

func TestAPayloadThatLostItsShapeStillReads(t *testing.T) {
	var payload delivery.Payload
	if err := json.Unmarshal([]byte(`{"name":42,"payload":"nope","actions":["nope",{"name":"ok"}]}`), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Name != "" || len(payload.Payload) != 0 || len(payload.Actions) != 1 || payload.Actions[0].Name != "ok" {
		t.Errorf("read %+v", payload)
	}

	// An empty argument list written as [] reads as empty, not as an error.
	if err := json.Unmarshal([]byte(`{"name":"n","payload":[],"actions":[]}`), &payload); err != nil || payload.Name != "n" {
		t.Errorf("read %+v (%v)", payload, err)
	}
	if err := json.Unmarshal([]byte(`[]`), &payload); err != nil || payload.Name != "" {
		t.Errorf("read %+v (%v) from a list", payload, err)
	}
}

func TestAnActionThatLostItsShapeStillReads(t *testing.T) {
	var action delivery.Action
	if err := json.Unmarshal([]byte(`{"payload":"nope"}`), &action); err != nil {
		t.Fatal(err)
	}
	if action.Name != "" || action.Label != "" || len(action.Payload) != 0 {
		t.Errorf("read %+v", action)
	}
	if err := json.Unmarshal([]byte(`"nope"`), &action); err != nil || action.Name != "" {
		t.Errorf("read %+v (%v) from a string", action, err)
	}
}
