#!/usr/bin/env bash
# Coverage gate (docs/ROADMAP.md A-02, docs/TESTING.md §5).
#
# Runs the Go suite once with a coverage profile and fails when the total, or one of the packages listed in
# coverage-baseline.txt, drops below its recorded floor. The floor is a ratchet: it never goes down, and a change that
# raises the figure should raise the floor in the same commit. The 1.0 targets (total 70 %, auth 80 %, privd 70 %,
# api 65 %) are higher than today's floor on purpose; the ratchet is what stops the number from falling while the tests
# for the target are written.
#
#   usage: bash scripts/check-coverage.sh                 (or: make coverage)
#          COVERAGE_PROFILE=coverage.out bash scripts/check-coverage.sh   # reuse an existing profile
set -euo pipefail
cd "$(dirname "$0")/.."
GO=${GO:-go}
base=coverage-baseline.txt
[ -f "$base" ] || { echo "missing $base" >&2; exit 1; }

profile=${COVERAGE_PROFILE:-}
cleanup() { [ -n "$profile" ] && [ -z "${COVERAGE_PROFILE:-}" ] && rm -f "$profile"; }
if [ -z "$profile" ]; then
  profile=$(mktemp)
  trap cleanup EXIT
  "$GO" test -count=1 -coverpkg=./cmd/...,./internal/... -coverprofile="$profile" ./cmd/... ./internal/... >/dev/null
fi

total=$("$GO" tool cover -func="$profile" | awk '/^total:/ { gsub(/%/, "", $NF); print $NF }')
status=0

below() { awk -v a="$1" -v b="$2" 'BEGIN { exit !(a + 0 < b + 0) }'; }

# A per-package figure comes from its own run: in a profile built with -coverpkg every test binary lists every file, so
# an aggregate over the merged profile counts the same statements once per binary and reports nonsense.
package_coverage() {
  "$GO" test -count=1 -cover "./$1" 2>/dev/null | awk '
    /coverage:/ { for (i = 1; i <= NF; i++) if ($i == "coverage:") { v = $(i + 1); gsub(/%/, "", v); print v; found = 1 } }
    END { if (!found) print "" }
  '
}

while read -r key floor; do
  case "$key" in ''|'#'*) continue ;; esac
  if [ "$key" = total ]; then
    got=$total
  else
    got=$(package_coverage "$key")
  fi
  if [ -z "$got" ]; then
    echo "FAIL $key: no coverage reported (the package does not build or has no tests)"
    status=1
  elif below "$got" "$floor"; then
    echo "FAIL $key: $got % (floor $floor %)"
    status=1
  else
    printf 'ok   %-20s %5s %%  (floor %s %%)\n' "$key" "$got" "$floor"
  fi
done <"$base"

echo "coverage: total $total % against a 70 % target (docs/TESTING.md §5)"
exit "$status"
