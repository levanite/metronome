#!/usr/bin/env sh
# Build and run the Metronome controller as a container (podman or docker).
# Idempotent: rebuilds the image, recreates the container, keeps the data volume.
set -eu

DIR="$(cd "$(dirname "$0")/.." && pwd)"
IMAGE="${METRONOME_IMAGE:-localhost/metronome:latest}"
NAME="${METRONOME_NAME:-metronome}"
PORT="${METRONOME_PORT:-8080}"
VOLUME_NAME="${METRONOME_VOLUME:-metronome-data}"
ENV_FILE="${METRONOME_ENV_FILE:-$DIR/.metronome/instance.env}"
BIND_HOST="${METRONOME_BIND_HOST:-0.0.0.0}"

if [ -n "${METRONOME_RUNTIME:-}" ]; then
  RT="$METRONOME_RUNTIME"
elif command -v docker >/dev/null 2>&1; then
  RT=docker
elif command -v podman >/dev/null 2>&1; then
  RT=podman
else
  echo "error: need docker or podman on PATH" >&2
  exit 1
fi

# Generate credentials once. Never print them; the user reads the file.
if [ ! -f "$ENV_FILE" ]; then
  mkdir -p "$(dirname "$ENV_FILE")"
  OLD_UMASK="$(umask)"
  umask 077
  {
    printf 'METRONOME_PASSPHRASE=%s\n' "$(openssl rand -hex 24)"
    printf 'METRONOME_TOKEN=%s\n' "$(openssl rand -hex 24)"
  } > "$ENV_FILE"
  umask "$OLD_UMASK"
  echo "Generated credentials in $ENV_FILE (mode 600)."
fi

echo "==> Building $IMAGE with $RT"
"$RT" build -t "$IMAGE" "$DIR"

# Recreate the container, preserving the named volume (data + vault).
"$RT" rm -f "$NAME" >/dev/null 2>&1 || true

echo "==> Starting $NAME"
"$RT" run -d --name "$NAME" \
  -p "$BIND_HOST:$PORT:8080" \
  -v "$VOLUME_NAME:/data" \
  --env-file "$ENV_FILE" \
  "$IMAGE" >/dev/null

echo
echo "Metronome is running at http://$BIND_HOST:$PORT"
echo "Credentials (do not commit) are in: $ENV_FILE"
echo "Open the URL and enter METRONOME_TOKEN on the login screen."
