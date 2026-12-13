#!/usr/bin/env sh
# Prints the HTTP status for an authenticated GET /api/hosts.
# Reads METRONOME_TOKEN from the env file; never echoes it.
set -eu

DIR="$(cd "$(dirname "$0")/.." && pwd)"
ENV_FILE="${METRONOME_ENV_FILE:-$DIR/.metronome/instance.env}"
BASE="${METRONOME_URL:-http://127.0.0.1:8080}"

if [ ! -f "$ENV_FILE" ]; then
  echo "missing env file: $ENV_FILE" >&2
  exit 1
fi

. "$ENV_FILE"

printf 'header = "Authorization: Bearer %s"\n' "$METRONOME_TOKEN" \
  | curl -sS -o /dev/null -w '%{http_code}\n' -K - "$BASE/api/hosts"
