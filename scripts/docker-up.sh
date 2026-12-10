#!/usr/bin/env sh
# Build and run the Homelab controller as a container (podman or docker).
# Idempotent: rebuilds the image, recreates the container, keeps the data volume.
set -eu

DIR="$(cd "$(dirname "$0")/.." && pwd)"
IMAGE="${HOMELAB_IMAGE:-localhost/homelab:latest}"
NAME="${HOMELAB_NAME:-homelab}"
PORT="${HOMELAB_PORT:-8080}"
VOLUME_NAME="${HOMELAB_VOLUME:-homelab-data}"
ENV_FILE="${HOMELAB_ENV_FILE:-$DIR/.homelab/instance.env}"
BIND_HOST="${HOMELAB_BIND_HOST:-127.0.0.1}"

if [ -n "${HOMELAB_RUNTIME:-}" ]; then
  RT="$HOMELAB_RUNTIME"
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
    printf 'HOMELAB_PASSPHRASE=%s\n' "$(openssl rand -hex 24)"
    printf 'HOMELAB_TOKEN=%s\n' "$(openssl rand -hex 24)"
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
echo "Homelab is running at http://$BIND_HOST:$PORT"
echo "Credentials (do not commit) are in: $ENV_FILE"
echo "Open the URL and enter HOMELAB_TOKEN on the login screen."
