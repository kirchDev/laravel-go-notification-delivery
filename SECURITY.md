# Security Policy

## Supported Versions

This module follows [Semantic Versioning](https://semver.org/). Security fixes are applied to the latest minor release of each currently-supported major branch.

While the module is pre-1.0, only the **latest `0.x` release** receives security updates. Breaking changes may ship in minor versions per SemVer's `0.x` exception — pin a minor with `go get github.com/kirchDev/laravel-go-notification-delivery@v0.x.y` and update deliberately.

|        Version         | Supported |
| :--------------------: | :-------: |
|     `0.x` (latest)     |    ✅     |
| `< 0.x` (older minors) |    ❌     |

Once `1.0.0` is released, this table will be updated to reflect the supported major lines.

## Reporting a Vulnerability

**Please do not file a public GitHub issue for security problems.**

Use one of the following private channels:

1. **GitHub Private Vulnerability Reporting** (preferred): open a private advisory at <https://github.com/kirchDev/laravel-go-notification-delivery/security/advisories/new>.
2. **Email**: [titus.kirch@kirch.dev](mailto:titus.kirch@kirch.dev). PGP available on request.

Please include:

- A description of the vulnerability and its impact.
- Steps to reproduce (a minimal failing test case is ideal).
- The affected version(s).
- Any suggested fix, if you have one.

### What to expect

| Stage                        | Target timeline                                   |
| :--------------------------- | :------------------------------------------------ |
| Acknowledgement of report    | within **3 business days**                        |
| Initial assessment & triage  | within **7 business days**                        |
| Patch released (if accepted) | depends on severity — critical issues prioritised |
| Public disclosure & advisory | coordinated with reporter after the patch ships   |

If the report is **declined** (e.g. behaviour is intentional, out of scope, or a duplicate), you will receive a written explanation. You may publish your findings after we close the report.

### Scope

In scope:

- The `laravel-go-notification-delivery` module source code, including the `migrations` package.
- Documented APIs (`Send`, `List`, `CountUnread`, `MarkAsRead`, `MarkAllAsRead`, `ListPreferences`, `SetPreference`, `ClearPreference`, the events, the `DeliverDeferred` job and the prune command) — above all anything that lets one recipient read, mark or reconfigure another recipient's notifications, or a notification reach a channel the gate chain refused.
- The defaults of `Config`.

Out of scope:

- Vulnerabilities in upstream dependencies (`go.laravel.com`, database drivers) — report those to their respective maintainers.
- Misconfiguration in consuming applications (e.g. a broadcast channel route that authorises every user, or an inbox handler that passes a request's recipient instead of the authenticated one).
- Issues that require an already-compromised host system, database or application key.

## Credit

Reporters who follow this process responsibly are credited in the [CHANGELOG](CHANGELOG.md) and the corresponding GitHub Security Advisory, unless they prefer to remain anonymous.

---

Maintained by [Titus Kirch](https://github.com/TitusKirch/) / [IT-Dienstleistungen Titus Kirch](https://kirch.dev).
