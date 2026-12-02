---
title: 'laravel-go-notification-delivery documentation'
description: 'How the delivery layer is put together, and how a Laravel for Go application builds on it.'
icon: 'lucide:book-open-text'
navigation: false
---

This module adds three things to Laravel for Go's notifications: persistence with read state, per-recipient channel preferences, and a gate chain that decides each channel before anything is sent. These pages cover the parts a reader cannot recover from the source — how the pieces relate, why they are shaped the way they are, and how to build on them.

## Sections

::page-cards
::

Everything else has a home that cannot go stale: installation, the settings table and where the module differs from laravel-notification-delivery are in the [README](https://github.com/kirchDev/laravel-go-notification-delivery#readme), the API reference is on [pkg.go.dev](https://pkg.go.dev/github.com/kirchDev/laravel-go-notification-delivery), and the development setup is in [CONTRIBUTING.md](https://github.com/kirchDev/laravel-go-notification-delivery/blob/main/CONTRIBUTING.md).
