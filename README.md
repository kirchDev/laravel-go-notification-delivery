<div align="center">

# 🔔 laravel-go-notification-delivery

**Notification delivery for [Laravel for Go](https://laravel.com/go/docs) — stored notifications with read state, per-recipient channel preferences, and a gate chain that decides delivery before any channel runs, on the same schema as [laravel-notification-delivery](https://github.com/kirchDev/laravel-notification-delivery).**

[![Go Reference](https://pkg.go.dev/badge/github.com/kirchDev/laravel-go-notification-delivery.svg)](https://pkg.go.dev/github.com/kirchDev/laravel-go-notification-delivery)
[![Release](https://img.shields.io/github/v/release/kirchDev/laravel-go-notification-delivery?style=flat-square&color=4f46e5)](https://github.com/kirchDev/laravel-go-notification-delivery/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/kirchDev/laravel-go-notification-delivery/ci.yml?branch=main&style=flat-square&label=tests)](https://github.com/kirchDev/laravel-go-notification-delivery/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/kirchDev/laravel-go-notification-delivery?style=flat-square&color=00add8)](go.mod)
[![License: MIT](https://img.shields.io/github/license/kirchDev/laravel-go-notification-delivery?style=flat-square&color=10b981)](LICENSE)

**Looking for Laravel or Laravel for Rust?** → [laravel-notification-delivery](https://github.com/kirchDev/laravel-notification-delivery) · [laravel-rust-notification-delivery](https://github.com/kirchDev/laravel-rust-notification-delivery)

</div>

---

```go
delivery.Send(ctx, notifications.MemberInvited{Organisation: org}, user)

delivery.CountUnread(ctx, user) // 1 — from a store the notification package never kept
```

That's it. The notification is stored, the bell updates, the toast fires if the recipient wants it, and the mail goes out unless they said otherwise — all decided before a single message leaves.

## 🤔 Why

Every application that needs a notification bell grows this layer itself, usually twice and never quite the same way.

This module is that layer and nothing else: every notification stays a `notification.Notification`, every channel stays a notification channel, and the messages are still built by your `Messages` method. Only the decision changes hands.

## 📦 Installation

```bash
go get github.com/kirchDev/laravel-go-notification-delivery
```

List the package in `bootstrap/app.go`, with the types a settings page should offer. It brings its settings, the migrations, the `notification-delivery:prune` command, the deferred-delivery job and the `delivery.From(ctx)` service:

```go
import (
	delivery "github.com/kirchDev/laravel-go-notification-delivery"
	laravel "go.laravel.com"
)

func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{
			delivery.New(func(cfg *delivery.Config) {
				cfg.Types = append(cfg.Types, notifications.MemberInvitedType, notifications.MemberRemovedType)
			}),
		},
		Morphs: []any{models.User{}}, // every model that receives notifications
		// ...
	}
}
```

The migrations run with your own on the next `migrate`. A recipient is any model with a key — list it in `Morphs` so a deferred delivery can load it again — and receives mail through its `MailAddress` method, as with any notification.

> [!IMPORTANT]
> Set table names, the morph key column and key types (`NOTIFICATION_DELIVERY_TABLE_*`, `NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY`, `NOTIFICATION_DELIVERY_PRIMARY_KEY_TYPE`, `NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY_TYPE`) **before** you migrate — the migrations bake them into the schema, and the notifiable key type must match the key type of the models you notify.

<details>
<summary>Declaring a type and a notification</summary>

A type is a value with a stable string key, never a Go type name: types move, and moved types leave historical rows pointing nowhere.

```go
const Organisation delivery.Group = "organisation"

var MemberInvitedType = delivery.Type{
	Key:   "organisation.member.invited",
	Group: Organisation,
	Definition: delivery.Definition{
		Default: []delivery.Channel{delivery.Live, delivery.Mail},
		Locked:  []delivery.Channel{delivery.Inbox},
	},
}
```

The notification is an ordinary notification plus `Type` and `Payload`:

```go
type MemberInvited struct{ Organisation *models.Organisation }

func (MemberInvited) Type() delivery.Type { return MemberInvitedType }

func (n MemberInvited) Payload(context.Context, *models.User) delivery.Payload {
	return delivery.Payload{
		Name:    "notification.organisation.member.invited",
		Payload: map[string]any{"organisation": n.Organisation.Name},
		Actions: []delivery.Action{{Name: "open-organisation", Payload: map[string]any{"id": n.Organisation.ID}, Label: "action.open"}},
	}
}

func (n MemberInvited) Messages(ctx context.Context, _ *models.User) (notification.Messages, error) {
	return notification.Messages{
		Mail: mail.Message{Subject: lang.Get(ctx, "You were invited to :name", "name", n.Organisation.Name), Text: "…"},
	}, nil
}
```

`Messages` builds a message for every channel the notification can go out on; the gate chain decides which of them leave.

</details>

> [!WARNING]
> **Send with `delivery.Send`, not `notification.Send`.** The notification package has no `via()` for the gate chain to answer, so the decision happens in `delivery.Send`, which then hands the surviving messages to `notification.Send`. A notification sent past it is neither stored nor gated.

## ✨ Features

- **📥 A real inbox** — stored notifications with read/unread state, so an offline recipient still finds it later. Keyed by a **stable type string**, not a type name.
- **🎚️ Preferences that resolve three ways** — per type, per group, or the type's own default. Sparse storage means a new type ships with a sensible default and no backfill.
- **🚪 A gate chain before anything is sent** — availability, locked channels, the recipient's choice, then your own suppression policy.
- **🧩 Channels are values, not a closed list** — the package ships `inbox`, `live` and `mail`; `delivery.NewChannel` adds push, SMS or anything else.
- **⏳ Deferred delivery** — a held-back channel leaves the send, and a job re-checks later, delivering only if the notification is still unread. Its content is encrypted in the queue, and a `JobOptions` method on the notification sets its queue and retries.
- **📡 One broadcast, two jobs** — the same event carries the data sync **and** the interruption, so switching the toast off never leaves the bell stale.
- **🧰 Configurable schema** — table names, morph key column and key types (`id` / `uuid` / `ulid`).
- **🔁 Shared database with laravel-notification-delivery** — same tables, same migration names: a PHP and a Go application can share one inbox.

## 📬 The three channels

| Channel | Does                                                                     | Configurable      | Quietable |
| :------ | :----------------------------------------------------------------------- | :---------------- | :-------- |
| `inbox` | Writes the row **and** dispatches `NotificationBroadcasted`. The truth.  | never             | no        |
| `live`  | The toast in an open tab — sets `Announce` on the payload.               | per type or group | no        |
| `mail`  | The notification package's mail channel, for a recipient with an address. | per type or group | yes       |

Quietable is gate 4's applicability test below. `live` is deliberately not — the tab being open is the whole point of it, so holding it back for somebody who is present is the opposite of what presence means. Push, its sibling that interrupts through the OS, is.

## 🚦 The gate chain

Per notification and channel, in order. Each gate can stop the chain.

| #   | Gate                                                                    | Owner   |
| :-- | :---------------------------------------------------------------------- | :------ |
| 1   | Does the type know this channel, and can this recipient receive on it?  | package |
| 2   | Is the channel locked? Then send, skipping gates 3 and 4.               | package |
| 3   | Has the recipient switched it off? **No row means undecided, not off.** | package |
| 4   | Does the `SuppressionPolicy` say this is a bad moment?                  | **you** |

Gate 4 defaults to `NeverSuppress`, because deciding what "quiet" means would force the package to know about presence, working hours and time zones. `NOTIFICATION_DELIVERY_SUPPRESSION_POLICY=device_sessions` switches to a presence-aware policy that reads [laravel-go-device-sessions](https://github.com/kirchDev/laravel-go-device-sessions)' devices table; `cfg.Suppression.Policy` takes your own.

`delivery.Decide(ctx, user, typ)` runs the chain without sending, for a test or a preview.

> [!TIP]
> **"Inbox always, live when online, otherwise mail" needs no escalation logic at all.** The inbox is locked and always runs, `live` sets `Announce` and the open tab decides whether a toast appears, and a deferred mail is discarded as soon as `read_at` is set. Whoever saw the toast has read it; whoever was away has not.

## 📋 Inbox & preferences

The package ships **no routes** — every operation is a function you call from your own handlers, so the response shape stays yours:

```go
inbox, err := delivery.List(ctx, user, delivery.ListOptions{Limit: 20})
unread, err := delivery.CountUnread(ctx, user)

moved, err := delivery.MarkAsRead(ctx, user, id) // scoped to user
read, err := delivery.MarkAllAsRead(ctx, user)

err = delivery.SetPreference(ctx, user, notifications.MemberInvitedType, delivery.Mail, delivery.Always)
```

A preference resolves three tiers deep, and **you decide which of them your UI offers**:

```
1. row for (recipient, type, channel)      → wins
2. row for (recipient, group:…, channel)   → otherwise
3. the type's Definition                    → otherwise
```

A quietable channel takes `Off`, `WhenAway` or `Always` — the last one skips the `SuppressionPolicy` — and any other channel takes `Off` or `On`. A type can make `Always` a channel's default with `Definition.Always`; a stored row still wins over it.

> [!TIP]
> `delivery.ClearPreference` **clears** a preference rather than switching it off — it puts the recipient back on the type's default, and is what a "reset" button wants.

<details>
<summary>The settings grid, and why storage stays sparse</summary>

`delivery.ListPreferences(ctx, user)` returns every registered type against every channel it offers this recipient, with what applies today and where it came from (`type`, `group` or `default`) — the [settings page guide](docs/2.guides/3.build-a-settings-page.md) walks through it.

Every function takes the recipient first and scopes to their rows, so an ID coming from a request cannot reach somebody else's notification.

The `type` column carries either a type key or a `group:`-prefixed one — one prefix, not a second schema. Group-level is enough to start with; thirty individual switches are not a settings page anyone reads, and refining later costs a UI row and no migration.

Only deviations are stored, so a type added next month takes effect immediately, with its own default, for every recipient who never said anything about it — and no backfill exists to forget to run.

</details>

## 📡 Events & broadcasting

Every stored notification dispatches one event:

```go
laravel.Listen(func(ctx context.Context, e delivery.NotificationBroadcasted) error {
	_ = e.Notification.PublicID // the stored row's key
	_ = e.Notification.Announce // whether this one should interrupt
	return nil
})
```

`MarkAsRead` and `MarkAllAsRead` dispatch `NotificationRead` whenever a row actually moved, so every other open tab can correct its badge (`PublicID` is nil after a mark-all, `UnreadCount` is the count after the read).

Both broadcast as `NotificationBroadcasted` / `NotificationRead` on the recipient's private channels: what its `ReceivesBroadcastNotificationsOn` method returns, a `string` or a `[]string`, or its morph name and key, such as `private-user.1`. Authorise them with your own channel routes.

> [!NOTE]
> A type's `NoBroadcast` switches off `NotificationBroadcasted` for a bulk send that must not fan out ten thousand WebSocket events. It does not silence `NotificationRead`, since the unread count spans every type.

## 🧩 Extending it

| Extension point     | Default                          | Controls                                             |
| :------------------ | :------------------------------- | :--------------------------------------------------- |
| `SuppressionPolicy` | `NeverSuppress`                  | Gate 4 — when a channel is a bad idea right now      |
| `Channel`           | `Inbox`, `Live`, `Mail`          | Which channels exist, and how the gate chain treats each |
| `Type`              | yours                            | The type key, its group, its channel definition      |
| `Group`             | yours                            | The bucket the middle preference tier stores against |

<details>
<summary>Adding push, SMS or a third-party channel</summary>

A channel is a message type the notification package already knows how to send, plus how the gate chain should treat it:

```go
var WebPush = delivery.NewChannel[webpush.Message]("web_push", delivery.ChannelOptions{
	Configurable: true,
	Quietable:    true,
	Order:        30,
	Available: func(ctx context.Context, notifiable any) bool {
		return hasSubscription(ctx, notifiable)
	},
})
```

Add it to `cfg.Channels`, name it in a type's `Definition`, and return a `webpush.Message` in `notification.Messages.Channels`. The package that sends the message registers its own notification channel; this module builds none. See [Add a channel](docs/2.guides/2.add-a-channel.md).

</details>

## 🗄️ Data model

| Table                      | Holds                                                                  |
| :------------------------- | :--------------------------------------------------------------------- |
| `delivered_notifications`  | `notifiable_type`, morph key, `type`, `payload`, `read_at`, timestamps |
| `notification_preferences` | notifiable morph, `type`, `channel`, `enabled`, `bypass_suppression`   |

<details>
<summary>Three schema decisions worth knowing before you extend it</summary>

- **The recipient is a morph, not a `user_id`.** An invitation — a model of its own — sent to somebody with no account yet still needs a row, and a `NOT NULL user_id` has none for it.
- **There is no tenant column.** Filtering an inbox by the active tenant produces a bell that hides things depending on where the reader happens to be standing. The tenant belongs in `Payload`, where the message text needs it anyway.
- **The table is not called `notifications`.** Leaving that name free is what lets an application keep a database channel of its own alongside this package.

</details>

## 🧹 Pruning

```bash
laravel notification-delivery:prune                         # windows from the settings — both unset by default
laravel notification-delivery:prune --days=365 --read-days=90
```

Two windows, because read notifications go stale faster than unread ones. Both default to unset: **never delete**. A record of who was invited when can be the reason somebody still has access years later, and that call is yours, not a package default's. The command ships **unscheduled** — add it to your schedule with `s.Command("notification-delivery:prune").DailyAt("03:20")`.

## 🔁 Sharing a database with laravel-notification-delivery

The migrations carry the same names, tables, columns and indexes as [laravel-notification-delivery](https://github.com/kirchDev/laravel-notification-delivery)'s for the same settings, and the payload is stored in the same JSON shape, so a notification stored by one application shows up in the other's inbox. The one thing to align is the morph type: Laravel for Go stores `user`, Laravel stores `App\Models\User` unless a morph map says otherwise. The [guide](docs/2.guides/5.share-a-database-with-laravel-notification-delivery.md) walks through it.

<details>
<summary>Where this module differs from laravel-notification-delivery</summary>

| laravel-notification-delivery                         | This module                                                                                             | Why                                                                                                             |
| :---------------------------------------------------- | :------------------------------------------------------------------------------------------------------ | :-------------------------------------------------------------------------------------------------------------- |
| `Notification::send()`, the gate chain answers `via()` | `delivery.Send`, which hands the survivors to `notification.Send`                                       | Laravel for Go's notifications route by message type and have no `via()` to answer.                             |
| Types and channels are enums listed in config         | `delivery.Type` and `delivery.Channel` values in `Config.Types` / `Config.Channels`                     | Go has no enums with methods; a value is the closest stable, comparable thing.                                  |
| Six action classes                                    | Functions: `List`, `CountUnread`, `MarkAsRead`, `MarkAllAsRead`, `ListPreferences`, `SetPreference`, `ClearPreference` | No container to resolve actions from; `ClearPreference` replaces passing `null`.                                |
| Swappable Eloquent models                             | The tables are queried directly                                                                         | Table names come from the settings at run time, which a Go model's fixed table cannot follow.                   |
| A per-request decision memo                           | Preferences are loaded once per send, list or settings page                                             | `Send` decides each recipient once in one call, so there is nothing to memoise across calls.                    |
| `suppression.policy` `null` auto-detects device-sessions | `NOTIFICATION_DELIVERY_SUPPRESSION_POLICY=never` or `device_sessions`                                 | A Go binary cannot detect an installed package; the devices table may also belong to the PHP application.     |
| The deferred job re-renders `toMail()`                | The job carries the held message, encrypted — mail already rendered — and reloads the recipient through `Morphs` | A queued job holds data, not a notification value with methods; the mail is the one the recipient would have got. |
| The deferred job takes the notification's queue properties, middleware and `failed()` | `JobOptions() queue.Options` on the notification, `delivery.OnConnection` / `OnQueue`, and always encrypted | The worker has no notification value to call methods on; listen for `queue.JobFailed` instead of `failed()`. |
| A broadcast channel like `App.Models.User.1`          | `user.1` (morph name and key)                                                                           | Go models have no class name; `ReceivesBroadcastNotificationsOn` overrides it on both sides.                    |
| `ListNotifications` with `limit` clamped to at least 1 | `ListOptions.Limit` of zero or less means 20                                                            | A zero value is Go's "not set".                                                                                 |
| No env variables                                      | `NOTIFICATION_DELIVERY_*`, derived from the config keys                                                 | Laravel for Go configures packages from the environment.                                                        |

</details>

## 🚨 Errors and startup checks

`SetPreference` and `ClearPreference` return `NotConfigurableError` for a channel the recipient may not switch (the inbox), `UnacceptedPreferenceError` for a preference the channel cannot express (`On` for mail, `Always` for live) and `UnsavedNotifiableError` for a model without a key. All three answer **422**.

`Register` checks every setting when the application starts — table and column names, key types, the suppression windows, the retention windows and the registered types and channels — so a typo stops the deploy instead of the first send.

## ⚙️ Configuration

Every setting has an environment variable; configure functions passed to `New` run after the environment and win. Types, channels and your own suppression policy are set in code.

<details>
<summary>All settings</summary>

| Env                                                 | `Config` field                          | Default                                  |
| :-------------------------------------------------- | :-------------------------------------- | :--------------------------------------- |
| `NOTIFICATION_DELIVERY_TABLE_NOTIFICATIONS`         | `Tables.Notifications`                  | `delivered_notifications`                |
| `NOTIFICATION_DELIVERY_TABLE_PREFERENCES`           | `Tables.Preferences`                    | `notification_preferences`               |
| `NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY`        | `NotifiableMorphKey`                    | `notifiable_id`                          |
| `NOTIFICATION_DELIVERY_PRIMARY_KEY_TYPE`            | `Keys.Primary`                          | `id` (`uuid`, `ulid`)                    |
| `NOTIFICATION_DELIVERY_NOTIFIABLE_MORPH_KEY_TYPE`   | `Keys.Notifiable`                       | `id` (`uuid`, `ulid`)                    |
| —                                                   | `Channels`                              | `Inbox`, `Live`, `Mail`                  |
| —                                                   | `Types`                                 | none                                     |
| `NOTIFICATION_DELIVERY_SUPPRESSION_POLICY`          | `Suppression.Policy`                    | `never` (`device_sessions`, or your own) |
| `NOTIFICATION_DELIVERY_SUPPRESSION_PRESENCE_WINDOW` | `Suppression.PresenceWindow` (seconds)  | `300`                                    |
| `NOTIFICATION_DELIVERY_SUPPRESSION_DEFER`           | `Suppression.Delay` (seconds)           | `120`                                    |
| `DEVICE_SESSIONS_TABLE_DEVICES`                     | `Suppression.DevicesTable`              | `user_devices`                           |
| `DEVICE_SESSIONS_USER_FOREIGN_KEY`                  | `Suppression.DevicesUserForeignKey`     | `user_id`                                |
| `NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS`        | `Prune.RetentionDays`                   | unset: never delete                      |
| `NOTIFICATION_DELIVERY_PRUNE_RETENTION_DAYS_READ`   | `Prune.ReadRetentionDays`               | unset: never delete                      |

The two `DEVICE_SESSIONS_*` variables are the ones `laravel-go-device-sessions` reads, so an application running both sets them once.

</details>

## 🌍 Translation runs on two tracks

Unavoidably: the inbox translates in the **frontend**, so a language switch takes effect without a reload; mail translates **server-side**, in the recipient's language. `Payload` therefore returns a translation key and its arguments, never a rendered string. Same key on both sides — and write the test that asserts every type has an entry on both.

`Send` passes `Payload` and `Messages` a `ctx` in the language of the recipient's `PreferredLocale` method, or else in the sender's, so `lang.Get(ctx, …)` needs no locale of its own. To choose the language yourself, send with `delivery.Locale("es").Send(ctx, …)`. A mail held back by the suppression policy keeps its language.

## 🧪 Testing your notifications

With `notificationtest`, assert on `delivery.Gated` — the notification `Send` hands the notification package — rather than on your own type:

```go
sent.AssertSentTo(user, func(s notificationtest.Sent[delivery.Gated]) bool {
	return s.Notification.Type.Key == "organisation.member.invited" && s.Mail != nil
})
```

## 📚 Documentation

How a notification is delivered, the gate chain, types and channels, how a preference resolves, and guides for sending, adding a channel, a settings page, a suppression policy and a database shared with Laravel: [docs/](docs/index.md). The API reference is on [pkg.go.dev](https://pkg.go.dev/github.com/kirchDev/laravel-go-notification-delivery).

## 🤝 Contributing

PRs welcome — branch off and target `dev`. Conventional Commits required (enforced via commitlint); husky lints and formats on `git commit`. `go test ./...` runs the suite on in-memory SQLite, each test on its own application — no host app required. Setup and the full set of checks: [CONTRIBUTING.md](CONTRIBUTING.md).

> [!TIP]
> Run `pnpm check:fix` (meta tooling) and `gofmt -s -w .` before pushing — CI will catch what husky missed.

## 🛣️ Versioning

[Semantic Versioning](https://semver.org/) via [bumpthis](https://github.com/kirchDev/bumpthis) — see [CHANGELOG.md](CHANGELOG.md). Laravel for Go is pre-1.0 as well, so a minor release of this module may follow a breaking `go.laravel.com` minor.

## 📄 License

[MIT](LICENSE) © [Titus Kirch](https://github.com/TitusKirch/) / [IT-Dienstleistungen Titus Kirch](https://kirch.dev)
