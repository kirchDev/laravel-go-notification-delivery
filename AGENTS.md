# laravel-go-notification-delivery

A Go **library module**, not an app: the delivery layer for [Laravel for Go](https://laravel.com/go/docs)'s notifications (`go.laravel.com`) — a stored inbox with read state, per-recipient channel preferences, and a gate chain that decides each channel before anything is sent. Module `github.com/kirchDev/laravel-go-notification-delivery`, package `delivery`. It follows Laravel for Go's package guide (https://laravel.com/go/docs/packages). There is no host app: each test builds its own application with `newApp` in `helpers_test.go` (`laraveltest.New`, `RefreshDatabase`) on in-memory SQLite.

## Commands

- `go test ./...`, `gofmt -s -l .` (must print nothing; fix with `gofmt -s -w .`), `go vet ./...`, `golangci-lint run`.
- `pnpm check` / `check:fix` — oxlint + oxfmt over JS, JSON, YAML and Markdown, the TypeScript typecheck, and the permission-policy parity check.
- The full local check is `pnpm check && test -z "$(gofmt -s -l .)" && go vet ./... && golangci-lint run && go test ./...`.
- Conventional Commits, enforced by commitlint. Never `--no-verify` unless asked. bumpthis cuts releases on `main`; the tag is the release, the Go module proxy serves it.

## Architecture

- `delivery.go` wires everything: `New` / `Register` read `Config` from `app.Env()`, apply the configure functions, validate (`check`), then register the service (`From(ctx)`), the migrations, the prune command and the `DeliverDeferred` job. `Register` assigns, never appends, so running it twice is harmless.
- `Send` (`send.go`) is the entry point, because the notification package routes by message type and has no `via()` to answer. Per recipient: load preferences once → `decide` (`decision.go`, gates 1–4) → store the inbox row and dispatch `NotificationBroadcasted` → pass only the surviving channels' parts of `Messages` to `notification.Send` wrapped in `Gated` → dispatch a `DeliverDeferred` per held-back channel.
- `Send` builds `Payload` and `Messages` in the recipient's language (`Locale`, else `PreferredLocale`, else the sender's); the gates, the policy and the event's listeners keep the sender's `ctx`. `DeliverDeferred.Locale` holds only a language chosen with `Locale`.
- A `Channel` (`channel.go`) knows how to pick its part out of `notification.Messages`, hold it as JSON and resume it. Mail is held rendered (`mail.Email`, plus the `To` addresses the mailable added), so the job needs no notification value. `DeliverDeferred.Sealed` encrypts it with the application's key; the plaintext `Held` and `MailTo` only decode jobs queued by 0.2. `heldOptions` (`send.go`) copies the notification's `JobOptions` onto the job, without uniqueness and debouncing. `DeliverDeferred` (`job.go`) reloads the recipient through `model.FindMorph`, drops the delivery if the newest row of the type was read, re-runs gates 1–3 (`recheck`) and sends.
- Preferences (`preferences.go`) resolve type row → `group:` row → `Definition`, from one query per operation.
- Table names, the morph key column and key types come from `Config` at run time — in the queries and in the migrations. The tables are queried with `db.Table`, not models; `storedRow` aliases the morph key to `notifiable_key`.
- Migrations don't read the settings from their context: `migrations.For(settings)` closes over them, and `migrations.All` is `For(Defaults())`.

## Things that are easy to get wrong

- The inbox broadcast always runs for a stored row (unless the type sets `NoBroadcast`); `live` only sets `Announce`. Don't split them into two events — muting the toast must never stale the bell.
- A missing preference row means the type's default, never off. `Off` and `ClearPreference` are different operations.
- The suppression policy is asked only for quietable channels whose preference is not `Always`, and never again by the deferred job — a re-deferring job would hold a notification forever.
- `identify` returns a nil key for anything without one (`notification.Routes`, an unsaved model): such a recipient gets mail but no inbox row and no preferences.
- `model.FindMorph` panics without `laravel.Options.Morphs`; `findNotifiable` recovers it into an error. A recipient that was deleted meanwhile ends the job quietly.
- The migrations keep laravel-notification-delivery's names (`0001_01_01_<sequence>_<name>`), columns and fixed index names, so a shared database counts them as run. Don't rename them; a new migration takes the next sequence number.
- The stored payload's JSON shape (`name`, `payload`, `actions`, `{}` / `[]` for empty) is shared with the PHP package; reading stays lenient.
- Errors the package returns carry a `StatusCode()`; don't return a bare `errors.New` from a public function where a typed error fits.
- `laravel.ServicesOf` panics without an application scope: tests take their context from `client.Context()`.
- `laravel.Options.QueryListener` also sees the migrations; a test counting queries resets its counter after the app is built.
- Console output from `Info` and errors goes to stderr; assert it with `AssertErrorOutputContains`.
- Code comments explain the why on their own terms — don't justify code by pointing at the PHP package.
