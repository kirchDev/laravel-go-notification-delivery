# Changelog

# 0.3.0 (2026-12-29)

## Features

- queue held-back channels as their notification asks (#31, [5ea6bd7](https://github.com/kirchdev/laravel-go-notification-delivery/commit/5ea6bd79ab64c8daa04ede4e03a3d46342a215c2))

## Bug Fixes

- encrypt the content of held-back channels in the queue (#27, [aae698f](https://github.com/kirchdev/laravel-go-notification-delivery/commit/aae698f4adf0bdc5d4bbf9e8a8ec9ba37ec0085d))
- broadcast on every channel a recipient names (#28, [eb72ff0](https://github.com/kirchdev/laravel-go-notification-delivery/commit/eb72ff0cdd64d439e253aa7c23f768692f128c5e))
- migrate UUID and ULID recipients on MySQL (#30, [63da93b](https://github.com/kirchdev/laravel-go-notification-delivery/commit/63da93b0faef48e9c41817dcf968bdde34564494))

# 0.2.0 (2026-12-29)

## ⚠ BREAKING CHANGES

- write to each recipient in their language on Laravel for Go 0.7 (#23, [f33d28f](https://github.com/kirchdev/laravel-go-notification-delivery/commit/f33d28f46c296c9cedb5252326bc17ee69a23e5c))

## Bug Fixes

- **channels:** keep the addresses a held-back mail's mailable added (#24, [66f3e4c](https://github.com/kirchdev/laravel-go-notification-delivery/commit/66f3e4cba9e209f575467f9ec2defe132c46600b))
- **deps:** update golang.org/x/net past an IDNA denial of service (#25, [301699f](https://github.com/kirchdev/laravel-go-notification-delivery/commit/301699f1eda9cae4e1aac91a2b88f4b8d1ddce57))

## 0.1.0 (2026-12-02)


### Features

* port notification delivery to go.laravel.com ([3bad69b](https://github.com/kirchDev/laravel-go-notification-delivery/commit/3bad69bff9717040ae79292f25e9c5a49a335b39))


### Bug Fixes

* update the dependencies within their minor range ([5dbfd21](https://github.com/kirchDev/laravel-go-notification-delivery/commit/5dbfd2174bc4aa0f1964bc65bac6c014c310f1be))
