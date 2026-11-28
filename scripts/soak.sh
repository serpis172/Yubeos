#!/usr/bin/env bash
# Soak / load check for a running Yubeos (P9). Drives the read path the dashboard uses
# (metrics poll + WebSocket + file listing) for a fixed duration and reports latency,
# RSS and fd growth. Not a benchmark: it exists to catch leaks and unbounded queues.
#
# Usage: scripts/soak.sh [seconds] [concurrency]
#   SOAK_URL   base URL           (default http://127.0.0.1:8443)
#   SOAK_COOKIE  session cookie   (needed unless the server runs with --demo on loopback)
set -euo pipefail

duration=${1:-300}
concurrency=${2:-8}
base=${SOAK_URL:-http://127.0.0.1:8443}
cookie=${SOAK_COOKIE:-}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

curl_args=(-sS -o /dev/null -w '%{http_code} %{time_total}\n')
[[ -n "$cookie" ]] && curl_args+=(-H "Cookie: $cookie")

pid=$(pgrep -f 'yubeosd( |$)' | head -1 || true)
rss() { [[ -n "$pid" ]] && awk '/VmRSS/{print $2}' "/proc/$pid/status" 2>/dev/null || echo 0; }
fds() { [[ -n "$pid" ]] && ls "/proc/$pid/fd" 2>/dev/null | wc -l || echo 0; }

start=$(date +%s)
end=$((start + duration))
rss_start=$(rss); fd_start=$(fds)
: > "$tmp/latency"

worker() {
  local id=$1
  while (( $(date +%s) < end )); do
    for path in /healthz /api/v1/metrics/summary /api/v1/metrics/devices /api/v1/files/roots; do
      if ! out=$(curl "${curl_args[@]}" --max-time 10 "$base$path" 2>>"$tmp/errors"); then
        echo "error $path" >> "$tmp/errors"
        continue
      fi
      code=${out%% *}; t=${out##* }
      [[ "$code" == "200" ]] || echo "$code $path" >> "$tmp/errors"
      echo "$t" >> "$tmp/latency.$id"
    done
    sleep 0.2
  done
}

for i in $(seq 1 "$concurrency"); do worker "$i" & done
wait

cat "$tmp"/latency.* 2>/dev/null | sort -n > "$tmp/all" || true
count=$(wc -l < "$tmp/all" | tr -d ' ')
errors=$(wc -l < "$tmp/errors" 2>/dev/null | tr -d ' ' || echo 0)
if [[ "$count" -gt 0 ]]; then
  p50=$(awk -v n="$count" 'NR==int(n*0.50)+1{print; exit}' "$tmp/all")
  p95=$(awk -v n="$count" 'NR==int(n*0.95)+1{print; exit}' "$tmp/all")
  p99=$(awk -v n="$count" 'NR==int(n*0.99)+1{print; exit}' "$tmp/all")
else
  p50=0; p95=0; p99=0
fi

echo "requests:   $count in ${duration}s (concurrency $concurrency)"
echo "latency:    p50=${p50}s p95=${p95}s p99=${p99}s"
echo "errors:     $errors"
echo "rss:        ${rss_start} kB -> $(rss) kB"
echo "fds:        ${fd_start} -> $(fds)"
[[ -s "$tmp/errors" ]] && { echo "first errors:"; head -5 "$tmp/errors"; }
exit 0
