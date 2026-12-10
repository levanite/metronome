#!/usr/bin/env sh
# Runs the homelab controller. Works on the host (go) or inside the Zed flatpak (host-spawn).
set -eu

DIR="$(cd "$(dirname "$0")" && pwd)"

: "${HOMELAB_PORT:=8080}"
: "${HOMELAB_BIND:=127.0.0.1}"
: "${HOMELAB_DB:=$DIR/.homelab/state.json}"
: "${HOMELAB_PASSPHRASE:=}"
: "${HOMELAB_TOKEN:=}"

if command -v go >/dev/null 2>&1; then
  cd "$DIR"
  export HOMELAB_PORT HOMELAB_BIND HOMELAB_DB HOMELAB_PASSPHRASE HOMELAB_TOKEN
  exec go run ./cmd/homelab "$@"
elif command -v host-spawn >/dev/null 2>&1; then
  exec host-spawn flatpak run --filesystem=host \
    --env=HOMELAB_PORT="$HOMELAB_PORT" \
    --env=HOMELAB_BIND="$HOMELAB_BIND" \
    --env=HOMELAB_DB="$HOMELAB_DB" \
    --env=HOMELAB_PASSPHRASE="$HOMELAB_PASSPHRASE" \
    --env=HOMELAB_TOKEN="$HOMELAB_TOKEN" \
    --env=GOCACHE="$DIR/.homelab/gocache" \
    --env=GOPATH="$DIR/.homelab/go" \
    --env=GOTOOLCHAIN=local \
    --env=CGO_ENABLED=0 \
    --command=/usr/lib/sdk/golang/bin/go \
    org.freedesktop.Sdk//26.08 -C "$DIR" run ./cmd/homelab "$@"
else
  echo "error: no 'go' on PATH and no 'host-spawn'; install Go 1.24+ to run." >&2
  exit 1
fi
