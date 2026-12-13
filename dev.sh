#!/usr/bin/env sh
# Runs the Metronome controller. Works on the host (go) or inside the Zed flatpak (host-spawn).
set -eu

DIR="$(cd "$(dirname "$0")" && pwd)"

: "${METRONOME_PORT:=8080}"
: "${METRONOME_BIND:=127.0.0.1}"
: "${METRONOME_DB:=$DIR/.metronome/state.json}"
: "${METRONOME_PASSPHRASE:=}"
: "${METRONOME_TOKEN:=}"

if command -v go >/dev/null 2>&1; then
  cd "$DIR"
  export METRONOME_PORT METRONOME_BIND METRONOME_DB METRONOME_PASSPHRASE METRONOME_TOKEN
  exec go run ./cmd/metronome "$@"
elif command -v host-spawn >/dev/null 2>&1; then
  exec host-spawn flatpak run --filesystem=host \
    --env=METRONOME_PORT="$METRONOME_PORT" \
    --env=METRONOME_BIND="$METRONOME_BIND" \
    --env=METRONOME_DB="$METRONOME_DB" \
    --env=METRONOME_PASSPHRASE="$METRONOME_PASSPHRASE" \
    --env=METRONOME_TOKEN="$METRONOME_TOKEN" \
    --env=GOCACHE="$DIR/.metronome/gocache" \
    --env=GOPATH="$DIR/.metronome/go" \
    --env=GOTOOLCHAIN=local \
    --env=CGO_ENABLED=0 \
    --command=/usr/lib/sdk/golang/bin/go \
    org.freedesktop.Sdk//26.08 -C "$DIR" run ./cmd/metronome "$@"
else
  echo "error: no 'go' on PATH and no 'host-spawn'; install Go 1.24+ to run." >&2
  exit 1
fi
