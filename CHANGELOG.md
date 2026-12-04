# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/). Release notes on GitHub are generated from this file.

## [Unreleased]

## [1.0.0] - 2026-12-04

### Added
- First implementation: checks the Mail-Archiver REST API (`/api/v1/health`, `/api/v1/accounts`) every
  `CHECK_INTERVAL` and reports to Gotify.
- Alerts per problem key (`api`, `health:<check>`, `account:<id>`, `count`) with state transitions instead of
  repeated alarms: alert on appearance, recovery message when fixed, optional reminders (`REMIND_AFTER`).
- Quiet hours (`QUIET_HOURS`, `TZ`) with one digest at the end of the window and a breakthrough for problems older
  than `QUIET_ESCALATE_AFTER`.
- While the API is down only the `api` problem is reported; all other states are frozen.
- Optional `/healthz` (`LISTEN_ADDR`) and a `healthcheck` subcommand for the scratch image.
- Static, multi-arch (amd64, arm64) scratch image running as `65532`, read-only rootfs capable, no volume.

[Unreleased]: https://github.com/virtualben89/mail-archiver-watchdog/compare/v1.0.0...HEAD
[1.0.0]: https://github.com/virtualben89/mail-archiver-watchdog/releases/tag/v1.0.0
