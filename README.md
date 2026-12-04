# mail-archiver-watchdog

A small, stateless watchdog for [Mail-Archiver](https://github.com/s1t5/mail-archiver) (s1t5). It polls the
archiver's **read-only REST API** and sends problems to [Gotify](https://gotify.net). It stores nothing: no volume,
no database, no files. Configuration is environment variables only. Standard library only, no dependencies.

## What it checks

Every `CHECK_INTERVAL`:

| Key | Problem |
|---|---|
| `api` | API unreachable (timeout, DNS, TLS), HTTP status != 200, or `401` (token rejected). |
| `health:<check>` | `/api/v1/health`: a check under `checks` is not `Healthy` (or only the overall `status`, key `health:status`). |
| `account:<id>` | An **enabled** mailbox has a `lastSync` older than `STALE_AFTER`, or was never synced (`lastSync` is `null`). |
| `count` | `EXPECTED_ACCOUNTS` is set and the number of active monitored mailboxes differs. |

Disabled accounts (`isEnabled=false`) and addresses in `IGNORE_ACCOUNTS` are not monitored and are not counted
for `EXPECTED_ACCOUNTS`.

### Why `lastSync` is the failure signal

Mail-Archiver does **not** advance a mailbox's `lastSync` when a sync fails (mail error, IMAP error, timeout).
A stale `lastSync` is therefore the per-mailbox failure signal. It is an ISO timestamp in **UTC without a zone**
(`2026-12-03T22:34:41.019764`); the watchdog parses it as UTC. The archiver syncs about every 15 minutes, so the
default `STALE_AFTER=45m` means roughly three missed runs.

### When the API is down

Only the `api` problem is reported. The states of all other problems are **frozen**: they are neither raised nor
resolved while the API cannot be queried, because their real state is unknown.

`/api/v1/stats` is used only for the start message and the debug log, never for alerting.

## Notifications

- **State transitions instead of constant alarms:** a problem is pushed once when it appears, a recovery message is
  pushed when it is gone (only if the alarm was pushed before), and with `REMIND_AFTER` it is repeated at that
  interval while it persists.
- **No persistence on purpose:** after a restart a still-existing problem is reported once again.
- **Quiet hours** (`QUIET_HOURS=22:00-06:00` in `TZ`, windows across midnight work, DST-safe because the window is
  evaluated on the local wall clock): new problems are collected and sent as **one digest** after the window ends.
  A problem older than `QUIET_ESCALATE_AFTER` (default 60 min) is pushed immediately. If such an escalated problem
  recovers during the quiet hours, the recovery is pushed immediately (`PRIORITY_RECOVERY`). A problem that appeared
  and was fixed during quiet hours without ever being pushed shows up in the digest as `war: ... (behoben)`.
- **Mass failures are aggregated:** if one cycle produces more than 20 notifications (for example every account
  goes stale at once), they are sent as **one** message listing every affected problem instead of 20+ pushes.
- **Gotify unreachable:** logged, kept in a bounded in-memory outbox (50 messages) and retried every cycle. On
  overflow the oldest are dropped and summarised in one message, naming the dropped titles (bounded list), once
  delivery works again. The summary does not guess a cause.
- **Permanent rejections are dropped, not retried forever:** if Gotify answers a message with HTTP 4xx other than
  408/429 (for example 400 or 413: the message itself is refused), that message is dropped and logged as a warning
  (`Gotify permanently rejected a message`), and the queue continues. Network errors, 5xx, 408 and 429 are retried.
  401/403/404 are *not* treated as permanent: they point at a wrong token or URL, so the alerts stay queued until
  you fix the configuration.
- **Sanitized alerts:** everything that comes from the Mail-Archiver API (account names, addresses, ids, health check
  names and statuses) is treated as untrusted. Control characters and newlines are replaced, values are length-limited
  (120 characters per value, 250 per title, 16 KiB per message), and markdown characters are escaped, so a hostile
  account name cannot add lines, links, images or fake status lines to an alert. Digests list at most 100 items
  per section, then "und N weitere".
- **Cleartext warning:** at startup a warning is logged if `MA_BASE_URL` or `GOTIFY_URL` uses `http://` with a
  non-loopback host, because the token is then sent unencrypted.
- Messages are sent as markdown (`extras: client::display: contentType text/markdown`), text is German.

## Configuration

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `MA_BASE_URL` | yes | | Mail-Archiver URL, e.g. `https://mail-archiver.internal.example.org` (no credentials in the URL) |
| `MA_API_TOKEN` / `MA_API_TOKEN_FILE` | yes (one of) | | API key (`Authorization: Bearer`). `_FILE` is for Docker secrets |
| `GOTIFY_URL` | yes | | Gotify URL |
| `GOTIFY_TOKEN` / `GOTIFY_TOKEN_FILE` | yes (one of) | | Gotify application token |
| `CHECK_INTERVAL` | no | `5m` | Check interval (Go duration, min `1s`) |
| `STALE_AFTER` | no | `45m` | Age of `lastSync` from which a mailbox counts as stale |
| `REMIND_AFTER` | no | `0` (off) | Repeat the alert after this time while the problem persists |
| `QUIET_HOURS` | no | empty (off) | `HH:MM-HH:MM`, e.g. `22:00-06:00` |
| `QUIET_ESCALATE_AFTER` | no | `60m` | Quiet hours: push immediately once a problem is this old |
| `TZ` | no | `UTC` | Time zone for quiet hours (tzdata is embedded in the binary) |
| `EXPECTED_ACCOUNTS` | no | empty | Expected number of active monitored mailboxes |
| `IGNORE_ACCOUNTS` | no | empty | Comma-separated email addresses that are not monitored (case-insensitive) |
| `STARTUP_GRACE` | no | `60s` | After process start, wait up to this long (max `10m`, `0` = off) for the API to become reachable before the first check; no `api` alert during that time (see below) |
| `HTTP_TIMEOUT` | no | `15s` | Timeout for API and Gotify requests |
| `TLS_INSECURE_SKIP_VERIFY` | no | `false` | Disable TLS verification (tests only; applies to API and Gotify) |
| `PRIORITY_ALERT` / `PRIORITY_RECOVERY` / `PRIORITY_DIGEST` | no | `8` / `4` / `5` | Gotify priorities (0-10) |
| `NOTIFY_ON_START` | no | `false` | Send a start message (with `/stats` numbers) as a function test |
| `LOG_LEVEL` / `LOG_FORMAT` | no | `info` / `text` | `debug`, `info`, `warn`, `error` / `text`, `json` (`log/slog`) |
| `LISTEN_ADDR` | no | empty (off) | e.g. `127.0.0.1:8080`, serves `/healthz`; also required by the `healthcheck` subcommand |

Invalid or missing values stop the start with a clear message and a non-zero exit code. Tokens never appear in logs
(also not at `debug`) or in error messages. A set but unreadable `_FILE`, or both `X` and `X_FILE`, is an error.
The API client never sends the Bearer token to another origin or over a downgrade from https to http (redirects).

### Startup grace

When the watchdog starts together with the reverse proxy or Mail-Archiver (e.g. `docker compose up` in one stack),
the API is usually not reachable for the first seconds. For `STARTUP_GRACE` after process start (default `60s`)
a failing API check (unreachable, non-200, 401) therefore raises **no** alert: the watchdog logs
`API not reachable yet, retrying (startup grace)` and retries every 5 s (at most `CHECK_INTERVAL`) until the API
answers or the grace window is over. Only then the first normal check runs (and alerts as usual if the API is still
down), and the `NOTIFY_ON_START` message is sent after that wait, so its statistics are current. Health and stale
findings are not delayed. `/healthz` stays `200` throughout. `STARTUP_GRACE=0` restores the immediate first check.
A stopped watchdog (SIGTERM) leaves the wait immediately.

### `/healthz` and the `healthcheck` subcommand

With `LISTEN_ADDR` set, `GET /healthz` answers `200` if the last **completed** check loop is younger than
`2 x CHECK_INTERVAL`, else `503`. It is a liveness probe of the watchdog itself and says nothing about the state of
Mail-Archiver (that is what the notifications are for).

The scratch image has no shell or curl, so `mail-archiver-watchdog healthcheck` performs the request
(`GET http://LISTEN_ADDR/healthz`, exit 0 on 200). The Dockerfile has no hard-coded `HEALTHCHECK` because
`LISTEN_ADDR` is optional; enable it in compose as shown below. The subcommand reads `LISTEN_ADDR` from its own environment and fails with `LISTEN_ADDR is not set` otherwise, so set it in the service's `environment`. Use the exec form (`test: ["CMD", ...]`): `CMD-SHELL` (also `docker run --health-cmd`) needs `/bin/sh`, which a scratch image does not have, and reports `unhealthy`.

## Gotify setup

1. In Gotify create an **application** (e.g. `mail-archiver`) and copy its token (this is `GOTIFY_TOKEN`).
2. Set `NOTIFY_ON_START=true` once: the start message confirms URL, token and priorities.
3. Simulate a failure to see alarm and recovery: start with `STALE_AFTER=1m` (alarm after the next sync lag) or with a
   wrong `MA_BASE_URL` (alarm `api`), then fix it (recovery message).

## Run

`compose.yaml`:

```yaml
services:
  mail-archiver-watchdog:
    image: ghcr.io/virtualben89/mail-archiver-watchdog:latest
    restart: unless-stopped
    read_only: true
    user: "65532:65532"
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    environment:
      MA_BASE_URL: https://mail-archiver.internal.example.org
      MA_API_TOKEN: ${MA_API_TOKEN:?set the Mail-Archiver API key}
      GOTIFY_URL: https://gotify.example.org
      GOTIFY_TOKEN: ${GOTIFY_TOKEN:?set the Gotify app token}
      TZ: Europe/Berlin
      QUIET_HOURS: "22:00-06:00"
      REMIND_AFTER: 6h
      NOTIFY_ON_START: "true"
      LISTEN_ADDR: "127.0.0.1:8080"
    healthcheck:
      test: ["CMD", "/mail-archiver-watchdog", "healthcheck"]
      interval: 30s
      timeout: 5s
      retries: 3
      start_period: 10s
```

Deployed in the same compose stack as the reverse proxy in front of Mail-Archiver? Add `depends_on: [caddy]`
(your proxy service name) to the watchdog. It only orders the container start; `STARTUP_GRACE` covers the time until
the proxy actually listens.

Docker secrets: use `MA_API_TOKEN_FILE=/run/secrets/ma_api_token` and `GOTIFY_TOKEN_FILE=/run/secrets/gotify_token`
instead of the plain variables.

Without Docker: `go build ./cmd/mail-archiver-watchdog` and set the variables.

The Mail-Archiver API must be enabled (`Api__Enabled=true`) and an API key created in its UI. The API allows
120 requests per minute by default; the watchdog needs 2 per cycle.

## Development

```sh
go vet ./... && go test -race ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
docker build -t mail-archiver-watchdog .
```

Layout: `cmd/mail-archiver-watchdog` (loop, signals, `healthcheck`), `internal/config`, `internal/archiver` (API
client), `internal/check` (evaluation), `internal/state` (state machine), `internal/notify` (Gotify, quiet hours,
outbox), `internal/server` (`/healthz`).

## Releases

Pushing a `vX.Y.Z` tag runs the release workflow (CI on GitHub-hosted runners): tests, multi-arch image (amd64, arm64) on GHCR with a signed provenance attestation, and a GitHub release with the CHANGELOG section as notes.
Image tags have no `v` prefix: `X.Y.Z`, `X.Y` and `latest` (the git tag stays `vX.Y.Z`). Pin `X.Y.Z` in production, ideally by digest (`image: ghcr.io/virtualben89/mail-archiver-watchdog:X.Y.Z@sha256:...`).
Prerelease tags (`vX.Y.Z-rc.1`) never move `latest`. Release images carry a signed provenance attestation; verify it with

```sh
gh attestation verify oci://ghcr.io/virtualben89/mail-archiver-watchdog:X.Y.Z --owner virtualben89
```

## License

The source code is MIT, Copyright (c) virtualben89, see [LICENSE](LICENSE).

The container image additionally contains the Go runtime and standard library (BSD-3-Clause, The Go Authors) and
the Mozilla CA bundle (MPL-2.0). Their license texts are shipped in the image under `/licenses`, and
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) explains what is covered by which license. The image label
`org.opencontainers.image.licenses` is `MIT AND BSD-3-Clause AND MPL-2.0`.
