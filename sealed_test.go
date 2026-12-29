package delivery_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"go.laravel.com/mail"
	"go.laravel.com/notificationtest"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
)

// queued returns the job as the queue stores it.
func queued(t *testing.T, job any) string {
	t.Helper()

	encoded, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}

	return string(encoded)
}

// dequeued returns the job a worker decodes.
func dequeued(t *testing.T, encoded string) delivery.DeliverDeferred {
	t.Helper()

	var job delivery.DeliverDeferred
	if err := json.Unmarshal([]byte(encoded), &job); err != nil {
		t.Fatal(err)
	}

	return job
}

func TestTheQueueCannotReadAHeldBackMail(t *testing.T) {
	client, queue := heldBack(t)
	ghost := &User{Name: "Ghost", Email: "ghost@example.com"}
	if err := delivery.Send(client.Context(), copied{notificationOf(Invited)}, ghost); err != nil {
		t.Fatal(err)
	}

	stored := queued(t, pushedJob(t, queue))

	for _, secret := range []string{"Copied", "…", "ghost@example.com", "second@example.com", "bcc@example.com", "subject", "mail_to", "held"} {
		if strings.Contains(stored, secret) {
			t.Errorf("the queue can read %q: %s", secret, stored)
		}
	}
	sent := notificationtest.New(client)
	client.Attempt(dequeued(t, stored)).AssertSucceeded()
	sent.AssertSent(func(s notificationtest.Sent[delivery.Gated]) bool {
		return s.Mail != nil && s.Mail.Subject == "Copied" && s.Mail.To[len(s.Mail.To)-1].Email == ghost.Email
	})
}

func TestTheQueueCannotReadAHeldBackMessage(t *testing.T) {
	client, queue := heldBack(t, withConfig(func(cfg *delivery.Config) {
		cfg.Types = append(cfg.Types, PushAlert)
		cfg.Suppression.Policy = DeferMail{}
	}))
	send(t, client, notificationOf(PushAlert), newUser(t, client))

	stored := queued(t, pushedJob(t, queue))

	if strings.Contains(stored, "messages") || strings.Count(stored, PushAlert.Key) != 1 {
		t.Errorf("the queue can read more than the type: %s", stored)
	}
}

func TestAJobQueuedBeforeContentWasEncryptedIsDelivered(t *testing.T) {
	job := map[string]any{
		"type": Invited.Key, "default": "on", "channel": "mail",
		"held": map[string]any{"email": &mail.Email{Subject: "Queued by 0.2", Text: "…"}},
	}
	for name, test := range map[string]struct {
		recipient map[string]any
		address   string
	}{
		"to a model":    {map[string]any{"notifiable_type": "user"}, "user@example.com"},
		"to an address": {map[string]any{"mail_to": mail.Address{Email: "ghost@example.com"}}, "ghost@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			old := maps.Clone(job)
			maps.Copy(old, test.recipient)
			client, _ := heldBack(t)
			if user := newUser(t, client); old["notifiable_type"] != nil {
				old["notifiable_id"] = formatID(user.ID)
			}
			sent := notificationtest.New(client)

			client.Attempt(dequeued(t, queued(t, old))).AssertSucceeded()

			sent.AssertSent(func(s notificationtest.Sent[delivery.Gated]) bool {
				return s.Mail != nil && s.Mail.Subject == "Queued by 0.2" && s.Mail.To[0].Email == test.address
			})
		})
	}
}

func TestHeldBackContentThatDoesNotDecryptFailsTheJob(t *testing.T) {
	client, queue := heldBack(t)
	send(t, client, notificationOf(Invited), newUser(t, client))
	job := pushedJob(t, queue)
	sent := notificationtest.New(client)

	for _, sealed := range []string{"not encrypted", job.Sealed[:len(job.Sealed)-8] + "AAAAAAA="} {
		job.Sealed = sealed
		client.Attempt(job).AssertFailed()
	}

	sent.AssertNothingSent()
}
