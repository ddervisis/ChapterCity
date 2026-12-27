#!/usr/bin/env bash
# Hardened distroless container smoke test shared by CI and Release workflows.
# Usage: scripts/smoke-test-container.sh <image> <expected-version-substring>
set -euo pipefail

IMAGE="${1:?usage: smoke-test-container.sh <image> <expected-version>}"
EXPECTED_VERSION="${2:?usage: smoke-test-container.sh <image> <expected-version>}"

VER_OUT="$(docker run --rm "$IMAGE" --version)"
echo "$VER_OUT"
echo "$VER_OUT" | grep -F "chaptercity ${EXPECTED_VERSION}"

TMP_CFG="$(mktemp -d)"
chmod 0777 "$TMP_CFG"
CID=""
cleanup() {
  if [ -n "$CID" ]; then
    docker rm -f "$CID" >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP_CFG"
}
trap cleanup EXIT

CID="$(docker run -d \
  --read-only \
  --cap-drop=ALL \
  --security-opt=no-new-privileges:true \
  --tmpfs /tmp \
  --user "$(id -u):$(id -g)" \
  -v "${TMP_CFG}:/config" \
  "$IMAGE")"

for i in $(seq 1 20); do
  if docker exec "$CID" /usr/local/bin/chaptercity --healthcheck; then
    echo "Container healthcheck passed on attempt ${i}."
    exit 0
  fi
  sleep 1
done

echo "Container failed healthcheck; logs:"
docker logs "$CID" || true
exit 1
