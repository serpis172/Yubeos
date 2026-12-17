# Module: Terminal

Route `/terminal` · Roles: admin, user (if `terminal.allowUsers`) · Backend: `internal/terminal`, `internal/privd` (`pty.spawn`) · API: [`/terminal/*`, `/ws/terminal/{id}`](../API.md#terminal)

## 1. Features (v1)

- Multiple tabs, each an independent PTY; rename, close, duplicate.
- Real login-like shell for the authenticated Linux user (`$SHELL` from `/etc/passwd`, overridable), `$TERM=xterm-256color`, UTF-8, correct `HOME`, supplementary groups. `sudo` works only outside the packaged sandbox: see the deviations below.
- xterm.js with fit, search, web-links and WebGL renderer (canvas fallback); copy/paste, configurable font (follows Appearance), scrollback 10 000 lines, bell off by default.
- **Survives page reload / network blips:** the server keeps the PTY alive and a 1 MiB output ring buffer per session; the UI re-attaches and replays.
- Resize, Ctrl-C/Ctrl-D semantics, bracketed paste, OSC 52 clipboard *disabled* by default.
- Idle timeout (optional), max sessions per user, admin can list/kill sessions.

Non-goals v1: a recording editor (the admin Recordings panel plays recordings; recording itself is controlled by `terminal.recordSessions`), file transfer in terminal (use File Explorer), split panes.

## 2. Wire protocol (`/ws/terminal/{id}`)

| Frame | Direction | Content |
|---|---|---|
| Binary | both | raw PTY bytes (client→server: keystrokes; server→client: output) |
| Text JSON | client→server | `{"t":"resize","cols":120,"rows":32}` · `{"t":"ping"}` |
| Text JSON | server→client | `{"t":"exit","code":0}` · `{"t":"replay","bytes":N}` · `{"t":"pong"}` |

Auth: same session cookie, `Origin` check, session must own the terminal (or be admin with explicit audit flag `adminAttach`). Heartbeat every 20 s; server closes after 60 s silence (PTY kept alive for re-attach for `terminal.detachedTtlMinutes`, default 30).

## 3. Process model ([ADR-0014](../adr/0014-terminal-spawn.md))

Constraint discovered during design: if the PTY shell were a child of the hardened helper, it would inherit its sandbox (notably any `NoNewPrivileges`), breaking `sudo`/`su`. Therefore:

```
yubeosd ──pty.spawn(user, cols, rows)──▶ yubeos-priv
yubeos-priv: allocates PTY pair, starts
   systemd-run --quiet --collect --uid=<user> --property=PAMName=login \
               --property=StandardInput=fd... (slave) --setenv=TERM=xterm-256color  -- <shell> -l
returns master FD to yubeosd over the Unix socket (SCM_RIGHTS)
yubeosd bridges master FD ⇄ WebSocket, owns ring buffer and lifecycle
```

Benefits: session appears in `loginctl`, PAM session modules run (limits, motd optional), shell runs in a clean cgroup, no inherited sandbox, `sudo` works, kill = stop the transient unit.

**Spike S-3 (Phase 3, blocking):** validate this approach against the fallback `fork + Credential + setsid + TIOCSCTTY` on Ubuntu 24.04 and Debian 13. Pass criteria: `sudo -v` works; `tty` prints a pts; resize propagates (`stty size`); `loginctl list-sessions` shows the session; killing the browser tab leaves the process running; no fd leaks to the shell. The result is recorded in ADR-0014 before the module is implemented.

## 4. Security notes

When the session origin is **remote** (non-local client address), opening a terminal requires a fresh **step-up** (`terminal.requireStepUpWhenRemote`, default on): password + second factor or passkey, even on a trusted device ([AUTHENTICATION §7](../AUTHENTICATION.md#7-step-up-re-authentication-for-dangerous-actions)).


See [SECURITY §6](../SECURITY.md#6-module-specific-controls). Terminal input/output is never logged by default; open/close/attach events are audited with user, IP and unit name.

## 5. Acceptance criteria (Phase 3)

1. `vim`, `htop`, `tmux`, `top`, `less`, 256-colour and UTF-8 test pages render correctly.
2. Reload the page mid-`ping`: session re-attaches, output continues, no duplicated bytes beyond the replay marker.
3. 10 concurrent sessions, one flooding output (`yes`): UI of others stays responsive (back-pressure drops *only* the flooding client's backlog).
4. Disconnect network 10 s: reconnect succeeds; 40 min: session expired per TTL and cleaned up (unit stopped).
5. Non-admin without permission gets `403`; no unit is created.

## 6. As-built notes (Phase 3)

**Delivered**

- `internal/pty`: allocates the pair (`/dev/ptmx`, `TIOCSPTLCK`/`TIOCGPTN`), starts the login shell as a session leader with the slave as controlling terminal, sets the initial window size, forwards resize (`TIOCSWINSZ`) and terminates the whole process group (`SIGHUP`, then `SIGKILL`).
- `internal/privd`: `pty.spawn` / `pty.resize` / `pty.kill`. The master descriptor follows the JSON frame with `SCM_RIGHTS`; the helper duplicates it so a shell that exits immediately cannot race the hand-off. It refuses uid 0, requires root to spawn for another account, caps concurrent sessions at 64, derives the environment itself (no daemon-supplied `LD_*`/`PAM_*`) and reads shell/home/groups from the account. When the helper runs as root it also refuses an account whose passwd shell is `nologin` or `false`: those entries exist to deny interactive login, so neither a crafted request nor `terminal.shell` can hand that account a shell.
- `internal/terminal`: one PTY per session, 1 MiB replay ring, one attached tab (a reload replaces the previous socket), 16 KiB output frames, a bounded per-client queue that drops only the slow client's backlog, a bounded input queue, `terminal.maxSessionsPerUser`, `terminal.detachedTtlMinutes`, `terminal.idleTimeoutMinutes`, and a janitor that reaps exited/detached/idle sessions.
- API + UI: see [API](../API.md#terminal); the `/terminal` page is lazy-loaded so xterm.js never ships in the initial bundle.
- Audit: open/attach/close are logged as structured `audit` events with actor, IP and session id (`terminal.open`, `terminal.attach`, `terminal.close`); terminal bytes are never logged.

**Deviations and open items**

- Since A-11 (2026-12-17), when the helper runs as root and `systemd-run` is on PATH, `pty.spawn` uses `systemd-run --pty --quiet --collect --unit=yubeos-pty-<id> --uid=<uid> --gid=<gid> --working-directory=<home> --setenv=… -- <shell> -l` so the session is a transient scope under systemd; when `systemd-run` is unavailable or the helper is not root it keeps the ADR-0014 spawner (`fork + Credential + setsid + TIOCSCTTY`). The systemd-run path is unit-tested with a fake `systemd-run`; spike S-3 on a real systemd host is still pending (TD-033), so `loginctl` sessions and PAM session modules are not yet observed there.
- The fallback ADR-0014 spawner creates the shell as a child of the helper, so it inherits the helper's sandbox — including `PrivateNetwork=yes` (the shell has loopback only, so `curl`/`apt`/`ping` outside localhost fail) and `ProtectHome=yes`. Those two are inherited from the unit and are not relaxed here; the fix is the same ADR-0014 model, not a wider sandbox. As shipped, `yubeos-priv.service` sets `NoNewPrivileges=yes` and the AppArmor profile contains `deny /home/**` plus `deny /etc/shadow`: in a `.deb` install a terminal shell therefore cannot use `sudo`/`su`, and cannot read or write a home directory under `/home`. The accounts created from Settings → Access are the exception: their home lives in `/var/lib/yubeos-userd/homes/<account>`, which the profile and the unit's `ReadWritePaths=` do allow, so a shell started as one of them can write in `$HOME`. The ADR-0014 warning is exactly about this; the fix is the `systemd-run --pty` model (or a much wider profile), not a documentation change. None of this was observed on a live install here — it is read from the unit and profile. The unit-relaxed path used by the tests does spawn and resize real PTYs.
- `terminal.recordSessions` is implemented (2026-12-08, TD-034): when enabled, every session writes an **asciicast v2** file to `<state-dir>/recordings/<utc>-<session>.cast` (directory `0700`, file `0600`). The header carries width/height/timestamp and `TERM`; output and keystrokes are stored as `[seconds, "o"|"i", text]` events, so `asciinema play <file>` reads the transcript and keystrokes are included (a transcript is a secret-bearing artefact and is never served by the API). A session whose file cannot be created still starts and logs `terminal: session recording could not start`, because recording must never cost a shell; the file is closed when the shell exits, is killed or the manager shuts down. **Playback (2026-12-08):** `GET /terminal/recordings` (admin) lists the transcripts and `GET /terminal/recordings/{name}` (admin, step-up) serves one. The server sends the header and the `o` events only: the `i` events are removed, so playback never reveals a password typed at a prompt, and the name must be one the list returned (a path is `404`). The Terminal page has a Recordings dialog with a theme-aware xterm player that shortens long idle gaps. Tab names can be renamed by double-clicking the tab; they are kept per browser in `localStorage` (`yubeos.terminal.names`) and restored after a reload (A-11), not stored per account on the server.
- Verified by automated tests: the `systemd-run` argument list and fallback, tab-name persistence across a remount, real-shell output/echo, initial window size and resize, process-group termination, fd hand-off over the helper socket, replay after re-attach, per-client dropping, per-user limit, exit notification, REST and WebSocket bridging (including 404 for unknown sessions).
- Not verified here: acceptance items 1 and 4 in a real browser/VM (vim/htop/tmux rendering, a 10 s and a 40 min disconnect), ten tabs while one floods output, `sudo` from a terminal, and the step-up prompt on a remote origin.
