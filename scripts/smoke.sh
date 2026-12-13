#!/usr/bin/env sh
# Live smoke test of the built binary: starts it, exercises the API + UI, stops it.
set -eu

DIR="$(cd "$(dirname "$0")/.." && pwd)"
BIN="$DIR/.metronome/metronome"
PORT="${METRONOME_PORT:-17999}"
STATE="$DIR/.metronome/smoke/state.json"
BASE="http://127.0.0.1:$PORT"

if [ ! -x "$BIN" ]; then
  echo "build the binary first: go build -o .metronome/metronome ./cmd/metronome" >&2
  exit 1
fi

rm -rf "$DIR/.metronome/smoke"

METRONOME_PORT="$PORT" METRONOME_DB="$STATE" METRONOME_PASSPHRASE=smoke METRONOME_CHECK_INTERVAL=1s "$BIN" >/dev/null 2>&1 &
PID=$!
trap 'kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true' EXIT
sleep 1

echo "--- UI markers ---"
curl -fsS "$BASE/" | grep -oE '<title>[^<]*</title>|id="nav-(modules|config|footer)"' | sort -u

echo "--- /app.js served (main entry occurrences) ---"
curl -fsS "$BASE/app.js" | grep -c 'js/main.js'

echo "--- health ---"
curl -fsS "$BASE/api/health"; echo

echo "--- create host ---"
curl -fsS -X POST -H 'content-type: application/json' \
  -d '{"name":"demo","address":"127.0.0.1","port":1,"username":"root","groupName":"edge"}' \
  "$BASE/api/hosts"; echo

echo "--- auto-check (no manual trigger; expect down within ~2s) ---"
sleep 2
curl -fsS "$BASE/api/hosts" | grep -o '"status":"[a-z]*"'

HOST_ID=$(curl -fsS "$BASE/api/hosts" | sed -E 's/.*"id":"([^"]+)".*/\1/')
echo "--- check host $HOST_ID ---"
curl -fsS -X POST "$BASE/api/hosts/$HOST_ID/check"; echo

echo "--- generate key (public prefix only) ---"
curl -fsS -X POST -H 'content-type: application/json' -d '{"name":"demo-key"}' "$BASE/api/keys" \
  | grep -o '"publicKey":"[^"]*"' | cut -c1-64

echo "--- modules ---"
curl -fsS "$BASE/api/modules" | grep -o '"id":"[^"]*"\|"available":[a-z]*'

echo "--- audit actions ---"
curl -fsS "$BASE/api/audit" | grep -o '"action":"[^"]*"'
