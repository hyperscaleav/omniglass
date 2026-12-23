#!/usr/bin/env bash
# Proof for #3962 that the extra certificate stays out of the server image:
# builds it with a throwaway certificate added to EXTRA_CA_CERT, then reads
# every file of the image, its config and its history for that certificate.
# Needs Docker and openssl; behind a proxy that checks secure connections, set
# EXTRA_CA_CERT as for any build. Run by hand after a change to how the
# Dockerfile takes the secret.
# Usage: scripts/check-image-extra-ca.sh
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
image=omniglass-extra-ca-check:$$
container=""
cleanup() {
  [ -z "$container" ] || docker rm "$container" >/dev/null
  docker image rm "$image" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=omniglass extra CA check $$" \
  -keyout "$tmp/key.pem" -out "$tmp/marker.pem" 2>/dev/null
cp "$tmp/marker.pem" "$tmp/bundle.pem"
[ -z "${EXTRA_CA_CERT:-}" ] || cat "$EXTRA_CA_CERT" >>"$tmp/bundle.pem"
# One full base64 line from the middle of the certificate, unique to it.
marker=$(sed -n '8p' "$tmp/marker.pem")

# No layer cache: a changed secret does not rebuild a step, so a cached layer
# that kept an earlier certificate would hide from this one's marker.
docker build --no-cache --secret id=extra_ca,src="$tmp/bundle.pem" \
  --build-arg GO_VERSION="$(bash scripts/go-version.sh)" -t "$image" .
container=$(docker create "$image")
docker export "$container" >"$tmp/image.tar"
tar -xOf "$tmp/image.tar" >"$tmp/files"
docker image inspect "$image" >"$tmp/meta"
docker history --no-trunc "$image" >>"$tmp/meta"

[ -s "$tmp/files" ] || { echo "check-image-extra-ca: the image's files read as empty" >&2; exit 1; }
if grep -qaF -- "$marker" "$tmp/files" "$tmp/meta"; then
  echo "check-image-extra-ca: FAIL, the extra certificate is in $image" >&2
  exit 1
fi
echo "check-image-extra-ca: ok, the extra certificate is not in the image ($(tar -tf "$tmp/image.tar" | wc -l) entries read)"
