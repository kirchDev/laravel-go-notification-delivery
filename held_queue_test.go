package delivery_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/queue"

	delivery "github.com/kirchDev/laravel-go-notification-delivery"
)

// queuedAs is a notification that says how it is queued.
type queuedAs struct {
	TestNotification
	options queue.Options
}

func (n queuedAs) JobOptions() queue.Options { return n.options }

func TestAHeldBackMailIsRetriedAsTheFrameworksQueuedMail(t *testing.T) {
	client, jobs := heldBack(t, laraveltest.Env(map[string]string{"MAIL_TRIES": "5", "MAIL_BACKOFF": "7"}))
	send(t, client, notificationOf(Invited), newUser(t, client))

	want := queue.Options{Tries: 5, Backoff: []time.Duration{7 * time.Second}}
	if got := pushedJob(t, jobs).JobOptions(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestAHeldBackMessageAndAnOlderJobAreRetriedAsTheFrameworksNotifications(t *testing.T) {
	client, jobs := heldBack(t, withConfig(func(cfg *delivery.Config) {
		cfg.Types = append(cfg.Types, PushAlert)
		cfg.Suppression.Policy = DeferMail{}
	}), laraveltest.Env(map[string]string{"MAIL_TRIES": "5"}))
	send(t, client, notificationOf(PushAlert), newUser(t, client))

	want := queue.Options{Tries: 3, Backoff: []time.Duration{10 * time.Second, time.Minute}}
	for name, job := range map[string]delivery.DeliverDeferred{"a push": pushedJob(t, jobs), "queued by 0.2": {}} {
		if got := job.JobOptions(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want %+v", name, got, want)
		}
	}
}

func TestAHeldBackChannelTakesTheQueueOptionsOfItsNotification(t *testing.T) {
	client, jobs := heldBack(t)
	user := newUser(t, client)
	defaults := []time.Duration{10 * time.Second, time.Minute}
	for name, test := range map[string]struct{ own, want queue.Options }{
		"every option": {
			queue.Options{Queue: "mail", Tries: 8, Backoff: []time.Duration{time.Second}, Timeout: 5 * time.Second, RetryFor: time.Hour, MaxErrors: 2},
			// The two minutes the mail is held back count towards RetryFor.
			queue.Options{Queue: "mail", Tries: 8, Backoff: []time.Duration{time.Second}, Timeout: 5 * time.Second, RetryFor: time.Hour + 2*time.Minute, MaxErrors: 2},
		},
		"a queue only": {queue.Options{Queue: "mail"}, queue.Options{Queue: "mail", Tries: 3, Backoff: defaults}},
		// Either would drop the deliveries of other recipients.
		"unique and debounced": {
			queue.Options{Unique: true, UniqueFor: time.Hour, DebounceFor: time.Minute, MaxWait: time.Hour},
			queue.Options{Tries: 3, Backoff: defaults},
		},
	} {
		t.Run(name, func(t *testing.T) {
			before := len(jobs.Pushed[delivery.DeliverDeferred]())
			if err := delivery.Send(client.Context(), queuedAs{notificationOf(Invited), test.own}, user); err != nil {
				t.Fatal(err)
			}
			pushed := jobs.Pushed[delivery.DeliverDeferred]()[before:]
			if len(pushed) != 1 {
				t.Fatalf("pushed %d jobs, want 1", len(pushed))
			}

			// A worker reads the options from the decoded job.
			job := dequeued(t, queued(t, pushed[0].Job))
			if got := job.JobOptions(); !reflect.DeepEqual(got, test.want) {
				t.Errorf("got %+v, want %+v", got, test.want)
			}
			if test.want.Queue != "" && pushed[0].Queue != test.want.Queue {
				t.Errorf("dispatched to the queue %q, want %q", pushed[0].Queue, test.want.Queue)
			}
		})
	}
}

func TestASenderChoosesTheConnectionAndQueueOfWhatIsHeldBack(t *testing.T) {
	client, jobs := heldBack(t)
	user := newUser(t, client)
	n := queuedAs{notificationOf(Invited), queue.Options{Queue: "mail"}}

	for _, sender := range []delivery.Sender{
		delivery.OnConnection("sync").OnQueue("held"),
		delivery.OnQueue("held").OnConnection("sync"),
		delivery.Locale("de").OnConnection("sync").OnQueue("held"),
	} {
		if err := sender.Send(client.Context(), n, user); err != nil {
			t.Fatal(err)
		}
	}

	pushed := jobs.Pushed[delivery.DeliverDeferred]()
	if len(pushed) != 3 {
		t.Fatalf("pushed %d jobs, want 3", len(pushed))
	}
	for _, job := range pushed {
		if job.Queue != "held" || job.Delay != 2*time.Minute {
			t.Errorf("dispatched to %s after %s", job.Queue, job.Delay)
		}
	}
	if pushed[2].Job.Locale != "de" {
		t.Error("the sender lost its language")
	}

	// A test runs every job on its default connection, so the name shows only
	// in the panic for one that does not exist.
	defer func() {
		if recovered := fmt.Sprint(recover()); !strings.Contains(recovered, `"elsewhere"`) {
			t.Errorf("got %s, want the queue to be asked for the connection", recovered)
		}
	}()
	_ = delivery.OnConnection("elsewhere").Send(client.Context(), n, user)
}

type refusingMailer struct{ err error }

func (m refusingMailer) Send(context.Context, *mail.Email) error { return m.err }

func TestARefusedMailIsNotRetried(t *testing.T) {
	refused := &mail.RejectedError{Status: 422, Err: errors.New("no such address")}
	for name, test := range map[string]struct {
		err     error
		retried bool
	}{
		"refused for good":      {refused, false},
		"unreachable":           {errors.New("connection reset"), true},
		"refused by one of two": {errors.Join(refused, errors.New("connection reset")), true},
		"refused by both":       {errors.Join(refused, refused), false},
	} {
		t.Run(name, func(t *testing.T) {
			client, jobs := heldBack(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
				options.Mailers = map[string]mail.Transport{"log": refusingMailer{test.err}}
			}), laraveltest.Env(map[string]string{"MAIL_MAILER": "log"}))
			send(t, client, notificationOf(Invited), newUser(t, client))

			result := client.Attempt(pushedJob(t, jobs)).AssertFailed()

			if result.Retryable != test.retried || !errors.Is(result.Err, test.err) {
				t.Errorf("retryable is %t after %v, want %t", result.Retryable, result.Err, test.retried)
			}
		})
	}
}
