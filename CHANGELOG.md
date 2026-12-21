# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/). Release notes on GitHub are generated from this file.

## [Unreleased]

### Changed
- Build image `golang:1.27-alpine` re-pinned from `sha256:116c17d8...` to `sha256:8a75a689...`
  (build stage only: Alpine 3.25.0 -> 3.25.1, apk-tools/libapk 3.0.11 -> 3.0.12). Go stays 1.27.5
  (identical `go` binary). The runtime image (`FROM scratch`) is unchanged: the CA bundle is
  byte-identical and the release binary is reproduced bit-for-bit. No code changes, no configuration changes.

## [1.0.3] - 2026-12-15

Dependency update of the container image. No code changes, no configuration changes, no breaking changes.

### Security
- **Go 1.27.4 -> 1.27.5** (build image `golang:1.27-alpine`, digest `sha256:116c17d8...` replaces `sha256:70bd7dde...`).
  The binary is statically linked, so this updates the Go runtime and standard library inside the image.
  `govulncheck` reported four standard library vulnerabilities on a reachable code path in 1.0.2; all are fixed in 1.27.5:
  - [GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038): excessive memory consumption from unused JSON errors in decoding (`encoding/json`; used to decode Mail-Archiver API responses).
  - [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049): HTTPS proxy HTTP/2 connection pooled under target authority (`net/http`; HTTP client for API and Gotify).
  - [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051): excessive CPU consumption in IDNA processing (`net/http`).
  - [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052): excessive CPU usage in ReverseProxy when forwarding many trailers (`net/http/httputil`; the watchdog has no reverse proxy, govulncheck flags it via the shared HTTP/2 client code in `net/http`).
  Two further fixed vulnerabilities, [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037) (media type parsing) and
  [GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039) (`mime/multipart`), are in imported packages but not on a code path the watchdog calls.
  With Go 1.27.5, `govulncheck` reports no vulnerabilities.
- `go.mod` declares `go 1.27.5`.

### Unchanged
- Mozilla CA bundle: still `ca-certificates-bundle-20261020-r0` (byte-identical file). The build image moved from
  Alpine 3.24.4 to 3.25.0, but only the CA bundle is copied from it into the image.
- No third-party Go modules (standard library only).

## [1.0.2] - 2026-12-04

### Added
- `STARTUP_GRACE` (default `60s`, max `10m`, `0` disables): after process start the watchdog waits for the API to
  become reachable (retry every 5 s) before the first check. The start message is sent after that wait.

### Fixed
- False "🚨 Mail-Archiver API nicht erreichbar" alert (followed by "✅ Behoben" 5 minutes later) when the watchdog
  is started together with the reverse proxy in front of Mail-Archiver, and "Statistik: nicht abrufbar" in the start message.
- Release workflow: the image label/annotation `org.opencontainers.image.licenses` is set to `MIT AND BSD-3-Clause AND MPL-2.0`; in 1.0.1 the metadata step overrode the Dockerfile label with the repository license `MIT`.

### Changed
- README compose example uses the `latest` image tag and sets `LISTEN_ADDR` (needed by the `healthcheck`
  subcommand); the `healthcheck` error for a missing `LISTEN_ADDR` now says how to fix it.

## [1.0.1] - 2026-12-04

Security fixes from an audit of 1.0.0. No configuration changes, no breaking changes.

### Security
- **Markdown/title injection in alerts (low).** Account names, e-mail addresses, ids, providers, health check
  names/statuses and the database size from the Mail-Archiver API went unescaped into Gotify messages that are
  rendered as markdown. A compromised or malicious API could add lines, links, images or a fake
  "✅ Behoben" status to an alert. Now all such values are stripped of control characters (including CR/LF/tab),
  length-limited (120 characters per value, 250 per title, 16 KiB per message) and markdown-escaped; titles are
  single-line plain text; values are no longer wrapped in backticks. Account `id`, `provider` and
  `databaseSizeInMB` are decoded as string-or-number scalars: an object/array `id` is a decode error (shown as an
  API problem), an object/array `provider` or database size is shown as `?`.
- **Alerts silently lost on outbox overflow (low).** More than 50 events in one cycle (for example all accounts
  stale at once) evicted the oldest queued alerts even though Gotify was healthy. Evicted alerts were already
  marked as pushed and were never raised again, and the summary falsely claimed that Gotify was unreachable. Now
  more than 20 events of one cycle are sent as one aggregated message that lists every affected problem, and
  the overflow summary is cause-neutral and names the dropped titles (bounded list).
- **Poison message could block the queue (hardening).** A message that Gotify permanently refused (HTTP 4xx other
  than 408/429) was retried forever and blocked all messages behind it. Such messages are now dropped with a
  warning log and the queue continues. 401/403/404 stay retryable on purpose (wrong token/URL, not a bad message).
- **Unbounded memory (hardening).** The buffer of resolved problems during quiet hours is capped at 200 entries
  (overflow is counted and reported as "und N weitere"), titles/details are length-limited, digests list at most
  100 items per section.
- **Cleartext tokens (hardening).** A warning is logged at startup when `MA_BASE_URL` or `GOTIFY_URL` uses
  `http://` with a non-loopback host.
- **Error text hygiene (hardening).** Gotify error text is scrubbed of the token *before* it is shortened (a token
  cut by the limit can no longer leak a prefix), and shortened rune-safely on a single line.

### Changed
- Image build: `GOTOOLCHAIN=local` in the build stage, so the pinned Go image is the only toolchain used.
- Release workflow: prerelease tags (containing `-`) no longer move the `latest` image tag.
- `healthcheck` trims whitespace around `LISTEN_ADDR`, like the configuration loader does.
- Alerts no longer wrap values in backticks; values are quoted with `"` in the detail text.
- Many simultaneous events are aggregated into one message (see Security).

### Added
- License texts in the image: `/licenses/LICENSE` (MIT), `/licenses/go/LICENSE` (Go, BSD-3-Clause),
  `/licenses/ca-certificates/LICENSE` (CA bundle, MPL-2.0), and `/licenses/THIRD_PARTY_NOTICES.md`. Image label
  `org.opencontainers.image.licenses` is now `MIT AND BSD-3-Clause AND MPL-2.0`.
- `THIRD_PARTY_NOTICES.md` and `third_party/ca-certificates/LICENSE`.
- README: notes on sanitized alerts, aggregation, permanent rejections, the cleartext warning, digest pinning and
  `gh attestation verify`.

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

[Unreleased]: https://github.com/virtualben89/mail-archiver-watchdog/compare/v1.0.3...HEAD
[1.0.3]: https://github.com/virtualben89/mail-archiver-watchdog/compare/v1.0.2...v1.0.3
[1.0.2]: https://github.com/virtualben89/mail-archiver-watchdog/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/virtualben89/mail-archiver-watchdog/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/virtualben89/mail-archiver-watchdog/releases/tag/v1.0.0
