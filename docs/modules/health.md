# Health alerts (Item 5)

Turn the state the Disk Manager already collects into alerts with a state machine, an inbox and one delivery
channel. As-built notes; the design is in [ROADMAP](../ROADMAP.md#item-5--health-alerts-and-notification-channels--internalhealth-new--effort-ml--depends-on-nothing--delivered-2026-12-06).

## 1. Where it runs

| Piece | Owner | File |
|---|---|---|
| Rules and evaluation (pure) | `internal/health` | `health.go` |
| Inbox, states, SQLite store | `internal/health` | `store.go`, migration `0013_alerts.sql` |
| Webhook channel and its settings | `internal/health` | `notify.go` |
| Snapshot of pools, datasets and disks | `internal/health` | `collect.go` |
| Five-minute poller | `yubeosd` | `runner.go`, started in `cmd/yubeosd/main.go` |
| Routes | `yubeosd` | `internal/api/alerts_handlers.go` |

Nothing here executes a command: the collector reads through `storage.Service`, so the same code evaluates ZFS, the
plain backend or the demo mock. Delivery happens in `yubeosd` (it owns the network); `yubeos-priv` is not involved.

## 2. Rules

| Rule | Severity | Fires when |
|---|---|---|
| `pool.health` | warning for `DEGRADED`/`SUSPENDED`, critical for `FAULTED`/`UNAVAIL`/`REMOVED`/`OFFLINE` or an unknown state | the pool is not `ONLINE` |
| `pool.capacity` | warning ≥ 90 %, critical ≥ 95 % | the pool is filling up |
| `pool.errors` | critical | `zpool status` reports anything but `No known data errors` |
| `dataset.capacity` | warning ≥ 90 %, critical ≥ 95 % | used/quota, or used/(used+avail) without a quota |
| `disk.smart` | critical | SMART self-assessment failed |
| `disk.temperature` | warning ≥ 55 °C, critical ≥ 65 °C | the disk runs hot |
| `pool.scan` | critical | a finished scrub or resilver repaired bytes or counted errors (a clean scan and one in progress are silent) |
| `auth.bruteforce` | warning ≥ 10 failures, critical ≥ 20 (per address, 10-minute window) | someone is guessing passwords: 20 is also the IP-ban threshold |
| `auth.newdevice` | warning, ≥ 1 new trusted device (24-hour window) | a new trusted device was created for an account |
| `auth.lockout` | warning, ≥ 2 account lockouts (1-hour window) | an account was locked repeatedly |
| `addon.restart` | warning, ≥ 3 restarts (1-hour window) | an add-on restarts repeatedly or crashes in a loop |

Thresholds are constants, not settings: an alert means the same thing on every installation, and a threshold nobody
remembers cannot drift. An unknown pool state is never treated as healthy.

## 3. State machine and inbox

One row per `(rule, subject)` — a partial unique index over `state <> 'resolved'` makes a flapping disk update its row
instead of producing a message per poll:

```
open ──ack──▶ acknowledged
  │                │
  └────── resolved ◀┘        (only the evaluator resolves: the problem is gone)
```

- `POST /alerts/{id}/ack` records the human and the time; the row stays in the inbox.
- `POST /alerts/{id}/silence` mutes **delivery** for 1–168 hours; the row stays visible.
- A finding that is no longer produced resolves the row; resolved rows are history and are bounded to the most recent
  500, so the inbox cannot grow without limit.
- An escalation (warning → critical) updates severity, title and `updated_at` on the same row and is not re-delivered:
  the alert is already in the inbox and the poller runs every five minutes.

## 4. Delivery

Two independent channels, each with its own minimum severity (`warning` or `critical`). A new alert is sent to every
channel whose threshold it meets; one channel failing never blocks the other, and a failure is logged while the alert
stays in the inbox and is not stamped as notified.

**Webhook.** `GET/PUT /settings/notifications` configures one webhook. It receives:

```json
{"event":"alert.opened","alert":{"id":12,"rule":"disk.smart","subject":"ata-WDC…","severity":"critical","title":"…","state":"open","openedAt":1765000000000,"updatedAt":1765000000000}}
```

Headers: `Content-Type: application/json`, `X-Yubeos-Event: alert.opened`, `User-Agent: yubeos-alerts`,
`X-Yubeos-Signature: sha256=<hex>`. The signature is `HMAC-SHA256(channel URL, body)`: the URL already is the
shared secret between Yubeos and the receiver, so a receiver can refuse a forged alert with the secret it knows and
Yubeos never stores or displays a second one. A transport
error or a non-2xx answer is retried twice (1 s, 4 s) and then logged; the alert stays in the inbox either way. The URL
is a secret (ntfy, Gotify and Slack-compatible endpoints carry a token in it): it is stored in `notification_settings`,
never returned by the API — only its host — never written to the audit log and never logged.

**Mail.** `GET/PUT /settings/smtp` (admin, step-up to write) configures one SMTP channel: host, port, sender, up to ten
recipients, optional username and password, and the transport — `starttls` (default, port 587, required: the server
must offer STARTTLS), `tls` (implicit TLS, port 465) or `none` for a relay on localhost. The message is UTF-8 plain
text (base64 body, RFC 2047 subject) with the rule, subject, severity, state and opening time; a transport or SMTP
error is retried twice (1 s, 4 s). The password is stored in `smtp_settings` (mode 0600 database), never returned by
the API, never audited and never logged; an empty password on save keeps the stored one, so changing a recipient does
not require retyping the secret.

## 5. API and UI

- `GET /alerts`, `POST /alerts/check`, `POST /alerts/{id}/ack`, `POST /alerts/{id}/silence`,
  `GET|PUT /settings/notifications`, `GET|PUT /settings/smtp` ([API](../API.md#alerts-roadmap-item-5)).
- Dashboard card: the live inbox for every signed-in user, with acknowledge/silence/check for an administrator.
- `/alerts` page (2026-12-12, A-M13): the same inbox with the history ([screenshot](../tutorial/img/alerts-page.png)). Filters by state (open/acknowledged or every
  state), severity and rule; the table shows when an alert opened, how long it lasted once resolved, and who
  acknowledged it. Reachable from the sidebar under Dashboard.
- Settings → System, administrator only: the webhook channel (URL, minimum severity, disable) and the mail channel
  (host, port, sender, recipients, credentials, transport, minimum severity, disable).
- Audit events: `alerts.ack`, `alerts.silence`, `alerts.check`, `settings.notifications` (never the URL),
  `settings.smtp` (host and severity only, never the password).
- Tests: the rules and store are pure; delivery is tested against `httptest` (webhook) and a fake SMTP server (mail),
  including severity filtering, retries, a CRLF/header-injection refusal and the "password is never echoed" handler
  test.

## 6. Not implemented

- `addon.restart` counts the restarts Yubeos itself runs (`start`, `stop`, `restart`, update, rollback through the
  helper). A container the Docker restart policy brings back after a crash is **not** counted: nothing polls
  `docker compose ps` yet, and the `Crashed` field of the observation has no producer. The rule catches an add-on that
  is restarted again and again from the page, not a silent crash loop.
- API-token rules still wait for per-token last-use history.
- Per-rule silence windows ("until tomorrow" on this rule only) and a global rate limit: one alert is one message and
  the inbox is bounded, so there is no flood to suppress yet.
