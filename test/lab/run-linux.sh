#!/usr/bin/env bash
# Real-host acceptance run (docs/TESTING.md §6).
#
# Runs every check that needs a real Linux host — root, systemd, useradd, libvirt, real ZFS/Samba/Docker — and writes a
# report to give back: lab-report/<timestamp>/report.md plus the raw output of every step under logs/.
#
# One step is one command. The run does not stop at the first failure, because a report with one line is useless.
# Every step ends as OK, FAIL or SKIP, and a skipped step says why.
#
#   usage: sudo -E bash test/lab/run-linux.sh          (or: make lab)
#   env:   LAB_OUT=dir             where the report goes (default lab-report/<UTC timestamp>)
#          LAB_SOAK_SECONDS=120    soak duration; 86400 for the 1.0 run
#          LAB_PACKAGE=1           also install, upgrade and purge the .deb (changes the host; sacrificial VM only)
#          LAB_URL=...             demo base URL for Playwright and the soak (default http://127.0.0.1:8443)
#
# Run it inside a throwaway VM or container. `make e2e` creates the users alice, bob and yubeos, `make deb` installs a
# package, and LAB_PACKAGE=1 purges it again. Do not run it on a machine whose accounts and packages matter.
#
# The script prints no token and no cookie: the Go e2e keeps them in a temporary directory. It does record the hostname,
# the addresses and the package list in the header, so read the report before you publish it.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1

LAB_URL=${LAB_URL:-http://127.0.0.1:8443}
SOAK_SECONDS=${LAB_SOAK_SECONDS:-120}
OUT=${LAB_OUT:-lab-report/$(date -u +%Y%m%dT%H%M%SZ)}
LOGS="$OUT/logs"
mkdir -p "$LOGS" || exit 1

rows=()
failed=0
skipped=0
demo_pid=""

cleanup() {
  if [ -n "$demo_pid" ]; then kill "$demo_pid" 2>/dev/null || true; wait "$demo_pid" 2>/dev/null || true; fi
}
trap cleanup EXIT INT TERM

have() { command -v "$1" >/dev/null 2>&1; }
as_root() { [ "$(id -u)" = 0 ]; }

# run NAME LOGFILE COMMAND...
run() {
  local name=$1 log=$2; shift 2
  local file="$LOGS/$log.log" t0=$SECONDS rc=0
  { printf '$ %s\n\n' "$*"; } >"$file"
  "$@" >>"$file" 2>&1 || rc=$?
  local dur=$((SECONDS - t0))
  if [ "$rc" -eq 0 ]; then
    rows+=("| $name | OK | ${dur}s | \`logs/$log.log\` |")
    printf '[ OK ] %s (%ss)\n' "$name" "$dur"
  else
    rows+=("| $name | **FAIL** (exit $rc) | ${dur}s | \`logs/$log.log\` |")
    printf '[FAIL] %s (exit %s, %ss) — logs/%s.log\n' "$name" "$rc" "$dur" "$log"
    failed=$((failed + 1))
  fi
}

skip() {
  rows+=("| $1 | SKIP | — | $2 |")
  skipped=$((skipped + 1))
  printf '[SKIP] %s — %s\n' "$1" "$2"
}

start_demo() {
  local bin="$OUT/yubeosd" file="$LOGS/demo-server.log"
  if [ -z "$demo_pid" ]; then
    "$bin" --demo --no-tls --allow-demo-public --listen "${LAB_URL#http://}" >"$file" 2>&1 &
    demo_pid=$!
  fi
  local i
  for i in $(seq 60); do
    curl -sf "$LAB_URL/healthz" >/dev/null 2>&1 && return 0
    sleep 0.5
  done
  return 1
}

stop_demo() {
  if [ -n "$demo_pid" ]; then kill "$demo_pid" 2>/dev/null || true; wait "$demo_pid" 2>/dev/null || true; demo_pid=""; fi
}

# ---------------------------------------------------------------- header -------------------------------------------
{
  echo "# Real-host acceptance report"
  echo
  echo "| Field | Value |"
  echo "|---|---|"
  echo "| Commit | \`$(git rev-parse HEAD 2>/dev/null || echo unknown)\` ($(git describe --tags --always --dirty 2>/dev/null || echo no-tag)) |"
  echo "| Started | $(date -u '+%Y-%m-%d %H:%M:%SZ') |"
  echo "| Distro | $(. /etc/os-release 2>/dev/null && echo "${PRETTY_NAME:-unknown}" || echo unknown) |"
  echo "| Kernel | \`$(uname -sr)\` |"
  echo "| Arch | \`$(uname -m)\` |"
  echo "| Go | \`$(go version 2>/dev/null || echo absent)\` |"
  echo "| Node | \`$(node -v 2>/dev/null || echo absent)\` / npm \`$(npm -v 2>/dev/null || echo absent)\` |"
  echo "| systemd | \`$(systemctl --version 2>/dev/null | head -1 || echo absent)\` |"
  echo "| ZFS | \`$(zpool version 2>/dev/null | head -1 || echo absent)\` |"
  echo "| Samba | \`$(smbd --version 2>/dev/null | head -1 || echo absent)\` |"
  echo "| Docker | \`$(docker --version 2>/dev/null || echo absent)\` |"
  echo "| libvirt | \`$(virsh --version 2>/dev/null || echo absent)\` |"
  echo "| Root | $(as_root && echo yes || echo no) |"
  echo "| URL | \`$LAB_URL\` |"
  echo
  echo "## Steps"
  echo
  echo "| Step | Result | Time | Log |"
  echo "|---|---|---:|---|"
} >"$OUT/report.md"

printf 'Yubeos lab run → %s\n' "$OUT"

# ---------------------------------------------------------------- static gates --------------------------------------
have python3 && run "schemas (openapi + json)" schemas make check-schemas || skip "schemas (openapi + json)" "python3 not installed"

have go && run "go build" go-build go build ./... || skip "go build" "go not installed"
if have node && have npm; then
  run "web build" web-build make web
else
  skip "web build" "node/npm not installed"
fi

# `-race` needs a C toolchain; without gcc the run must still produce a report.
if have go && have gcc; then
  run "go test -race" go-test go test -race ./cmd/... ./internal/... ./web ./packaging/...
elif have go; then
  skip "go test -race" "gcc not installed (the race detector needs cgo); run go test without -race"
else
  skip "go test -race" "go not installed"
fi
[ -d web/node_modules ] && run "web unit tests" web-test npm --prefix web test || skip "web unit tests" "run npm ci in web/ first"
[ -d web/node_modules ] && run "lint (gofmt, vet, tsc, eslint)" lint make lint || skip "lint (gofmt, vet, tsc, eslint)" "run npm ci in web/ first"

# ---------------------------------------------------------------- real-binary e2e ----------------------------------
if as_root && have curl && have python3; then
  run "auth smoke (helper as root, real Linux users)" auth-smoke make e2e
else
  skip "auth smoke (helper as root, real Linux users)" "needs root, curl and python3"
fi

# ---------------------------------------------------------------- VM lab ------------------------------------------
if as_root && [ -w /dev/kvm ]; then
  run "VM smoke (libvirt + QEMU)" vm-smoke make vm-test
else
  skip "VM smoke (libvirt + QEMU)" "needs root and a writable /dev/kvm"
fi

# ---------------------------------------------------------------- systemd units ------------------------------------
if have systemd-analyze; then
  run "systemd-analyze verify/security" systemd bash -c 'set -e; for u in packaging/systemd/*.service; do systemd-analyze verify "$u"; systemd-analyze security --offline=true --no-pager "$u"; done'
else
  skip "systemd-analyze verify/security" "systemd-analyze not installed"
fi

# ---------------------------------------------------------------- package ----------------------------------------
if have dpkg-deb; then
  run "deb build" deb make deb
  if [ "${LAB_PACKAGE:-0}" = 1 ] && as_root && have apt-get; then
    run "deb install/upgrade/purge" deb-lifecycle bash test/lab/deb-lifecycle.sh
  else
    skip "deb install/upgrade/purge" "set LAB_PACKAGE=1 on a throwaway host to install, upgrade and purge the package"
  fi
else
  skip "deb build" "dpkg-deb not installed"
  skip "deb install/upgrade/purge" "dpkg-deb not installed"
fi

# ---------------------------------------------------------------- browser + soak ---------------------------------
browser_ready=0
if have npx && { as_root || sudo -n true >/dev/null 2>&1; }; then
  run "playwright browser" playwright-install bash -c 'cd web && npx playwright install chromium --with-deps' && browser_ready=1
elif have npx; then
  skip "playwright browser" "installing Chromium and its system libraries needs root (or a passwordless sudo)"
else
  skip "playwright browser" "npx not installed"
fi

if [ -x "$OUT/yubeosd" ] || have go; then
  if [ ! -x "$OUT/yubeosd" ]; then go build -o "$OUT/yubeosd" ./cmd/yubeosd >"$LOGS/demo-build.log" 2>&1; fi
  if start_demo; then
    if [ "$browser_ready" = 1 ]; then
      run "playwright smoke, axe, keyboard" playwright env YUBEOS_URL="$LAB_URL" npm --prefix web run test:e2e
    else
      skip "playwright smoke, axe, keyboard" "the Chromium install did not run (see the row above)"
    fi
    run "soak (${SOAK_SECONDS}s)" soak env SOAK_URL="$LAB_URL" bash scripts/soak.sh "$SOAK_SECONDS"
    stop_demo
  else
    skip "playwright smoke, axe, keyboard" "the demo daemon did not become healthy (logs/demo-server.log)"
    skip "soak (${SOAK_SECONDS}s)" "the demo daemon did not become healthy (logs/demo-server.log)"
  fi
else
  skip "playwright smoke, axe, keyboard" "run go build and make web first"
  skip "soak (${SOAK_SECONDS}s)" "run go build first"
fi

# ---------------------------------------------------------------- capabilities ------------------------------------
run "host capabilities" capabilities bash -c '
  for t in zpool zfs smartctl testparm smbpasswd exportfs docker podman virsh qemu-system-x86_64 systemd-run loginctl aa-status; do
    printf "%-22s %s\n" "$t" "$(command -v "$t" || echo absent)"
  done
  echo; echo "--- zpool status ---"; zpool status 2>&1 || true
  echo; echo "--- apparmor ---"; aa-status --enabled 2>&1 || true
  echo; echo "--- virtualization ---"; systemd-detect-virt 2>&1 || true
'

# ---------------------------------------------------------------- footer -----------------------------------------
{
  echo
  echo "## Summary"
  echo
  echo "- OK: $(( ${#rows[@]} - failed - skipped ))"
  echo "- FAIL: $failed"
  echo "- SKIP: $skipped"
  echo "- Finished: $(date -u '+%Y-%m-%d %H:%M:%SZ')"
  echo
  echo "Read every FAIL line in the log first, then every SKIP: a skipped step is a check that did not run, not a pass."
} >>"$OUT/report.md"

printf '%s\n' "${rows[@]}" >>"$OUT/report.md"
printf '\nreport: %s\n' "$OUT/report.md"
printf 'OK %s · FAIL %s · SKIP %s\n' "$(( ${#rows[@]} - failed - skipped ))" "$failed" "$skipped"
[ "$failed" -eq 0 ]
