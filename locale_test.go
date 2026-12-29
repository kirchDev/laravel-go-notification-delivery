package delivery_test

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/lang"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/notification"
	"go.laravel.com/notificationtest"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
)

// LocalizedUser is a recipient who prefers a language, kept in the name.
type LocalizedUser struct {
	ID        int64
	Name      string
	Email     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (*LocalizedUser) TableName() string { return "users" }

func (u *LocalizedUser) MailAddress() mail.Address { return mail.Address{Email: u.Email} }

func (u *LocalizedUser) PreferredLocale() string { return u.Name }

// localizedMail translates when it is built, not when it is constructed.
type localizedMail struct{}

func (localizedMail) Build(ctx context.Context) mail.Message {
	return mail.Message{Subject: lang.Get(ctx, "Welcome"), Text: "…"}
}

// Greeting records the language each of its methods runs in.
type Greeting[N any] struct{ T delivery.Type }

func (g Greeting[N]) Type() delivery.Type { return g.T }

func (Greeting[N]) Payload(ctx context.Context, _ N) delivery.Payload {
	return delivery.Payload{Name: "greeting", Payload: map[string]any{"locale": lang.Locale(ctx)}}
}

func (Greeting[N]) Messages(ctx context.Context, _ N) (notification.Messages, error) {
	return notification.Messages{Mail: localizedMail{}, Channels: []any{PushMessage{Title: lang.Get(ctx, "Welcome")}}}, nil
}

func withTranslations(morphs ...any) laraveltest.Option {
	return laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Translations = fstest.MapFS{
			"es.json": {Data: []byte(`{"Welcome":"Bienvenido"}`)},
			"de.json": {Data: []byte(`{"Welcome":"Willkommen"}`)},
		}
		options.Morphs = append(options.Morphs, morphs...)
	})
}

func localizedUser(t *testing.T, client *laraveltest.Client, locale string) *LocalizedUser {
	t.Helper()

	user := makeUser(t, client, "user@example.com", locale)

	return &LocalizedUser{ID: user.ID, Name: user.Name, Email: user.Email}
}

func TestARecipientIsWrittenToInTheLanguageItPrefers(t *testing.T) {
	client := newApp(t, withTranslations())
	sent := notificationtest.New(client)
	spanish, german, undecided := localizedUser(t, client, "es"), localizedUser(t, client, "de"), localizedUser(t, client, "")

	if err := delivery.Send(client.Context(), Greeting[*LocalizedUser]{Plain}, spanish, german, undecided); err != nil {
		t.Fatal(err)
	}

	for _, want := range []struct {
		user            *LocalizedUser
		subject, locale string
	}{{spanish, "Bienvenido", "es"}, {german, "Willkommen", "de"}, {undecided, "Welcome", "en"}} {
		sent.AssertSentTo(want.user, func(s notificationtest.Sent[delivery.Gated]) bool {
			return s.Mail != nil && s.Mail.Subject == want.subject
		})
		list, err := delivery.List(client.Context(), want.user, delivery.ListOptions{})
		if err != nil || len(list) != 1 || list[0].Payload.Payload["locale"] != want.locale {
			t.Errorf("stored %+v (%v), want the payload built in %s", list, err, want.locale)
		}
	}
}

func TestARecipientPassedByValueIsWrittenToInTheLanguageItPrefers(t *testing.T) {
	client := newApp(t, withTranslations(), withPolicy(DropEverything{}))
	user := localizedUser(t, client, "es")

	if err := delivery.Send(client.Context(), Greeting[LocalizedUser]{Plain}, *user); err != nil {
		t.Fatal(err)
	}

	list, err := delivery.List(client.Context(), user, delivery.ListOptions{})
	if err != nil || len(list) != 1 || list[0].Payload.Payload["locale"] != "es" {
		t.Errorf("stored %+v (%v), want the payload built in es", list, err)
	}
}

func TestLocaleWinsOverTheLanguageARecipientPrefers(t *testing.T) {
	client := newApp(t, withTranslations())
	sent := notificationtest.New(client)
	user := localizedUser(t, client, "es")

	if err := delivery.Locale("de").Send(client.Context(), Greeting[*LocalizedUser]{Plain}, user); err != nil {
		t.Fatal(err)
	}

	sent.AssertSentTo(user, func(s notificationtest.Sent[delivery.Gated]) bool {
		return s.Mail != nil && s.Mail.Subject == "Willkommen"
	})
}

func TestAHeldBackMailKeepsItsLanguage(t *testing.T) {
	for name, test := range map[string]struct {
		sender        delivery.Sender
		locale, wants string
	}{
		"the recipient's": {delivery.Sender{}, "", "Bienvenido"},
		"the chosen one":  {delivery.Locale("de"), "de", "Willkommen"},
	} {
		t.Run(name, func(t *testing.T) {
			client, queue := heldBack(t, withTranslations(LocalizedUser{}))
			user := localizedUser(t, client, "es")
			if err := test.sender.Send(client.Context(), Greeting[*LocalizedUser]{Plain}, user); err != nil {
				t.Fatal(err)
			}
			job := pushedJob(t, queue)
			if job.Locale != test.locale {
				t.Errorf("the job's locale is %q, want %q", job.Locale, test.locale)
			}
			sent := notificationtest.New(client)

			client.Attempt(job).AssertSucceeded()

			sent.AssertSent(func(s notificationtest.Sent[delivery.Gated]) bool {
				return s.Mail != nil && s.Mail.Subject == test.wants
			})
		})
	}
}

// copied is a notification whose mail goes to more than its recipient.
type copied struct{ TestNotification }

func (copied) Messages(context.Context, *User) (notification.Messages, error) {
	return notification.Messages{Mail: mail.Message{
		Subject: "Copied",
		Text:    "…",
		To:      []mail.Address{{Email: "second@example.com"}},
		CC:      []mail.Address{{Email: "cc@example.com"}},
		BCC:     []mail.Address{{Email: "bcc@example.com"}},
	}}, nil
}

func TestAHeldBackMailKeepsTheAddressesItsMailableAdded(t *testing.T) {
	client, queue := heldBack(t)
	user := newUser(t, client)
	if err := delivery.Send(client.Context(), copied{notificationOf(Invited)}, user); err != nil {
		t.Fatal(err)
	}
	job := pushedJob(t, queue)
	sent := notificationtest.New(client)

	client.Attempt(job).AssertSucceeded()

	sent.AssertSentTo(user, func(s notificationtest.Sent[delivery.Gated]) bool {
		return len(s.Mail.To) == 2 && s.Mail.To[0].Email == "second@example.com" && s.Mail.To[1].Email == user.Email &&
			len(s.Mail.CC) == 1 && s.Mail.CC[0].Email == "cc@example.com" &&
			len(s.Mail.BCC) == 1 && s.Mail.BCC[0].Email == "bcc@example.com"
	})
}
