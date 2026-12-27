#!/usr/bin/env bash
# Starts a built program or image and checks its version, health and console.
#   smoke.sh binary PATH VERSION
#   smoke.sh image NAME VERSION
set -euo pipefail

kind="${1:?binary or image}" target="${2:?program or image}" version="${3:?version}"
data_port=28080 admin_port=28081
work="$(mktemp -d)"
name="entitybase-smoke-$$"
pid=""

cleanup() {
  if [ -n "$pid" ]; then
    # Bash can lose a signal sent while it starts the program: repeat it.
    for _ in $(seq 1 50); do
      kill "$pid" 2>/dev/null || break
      sleep 0.2
    done
    kill -KILL "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  if [ "$kind" = image ]; then docker rm --force --volumes "$name" >/dev/null 2>&1 || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

check_version() {
  if [ "$1" != "$version" ]; then
    echo "version is $1, want $version" >&2
    exit 1
  fi
}

case "$kind" in
  binary)
    check_version "$("$target" version)"
    ENTITYBASE_AUTH_DISABLED=true ENTITYBASE_UI_ENABLED=true ENTITYBASE_DATA_DIR="$work/data" \
      ENTITYBASE_DATA_ADDRESS="127.0.0.1:$data_port" ENTITYBASE_ADMIN_ADDRESS="127.0.0.1:$admin_port" \
      "$target" serve >"$work/log" 2>&1 &
    pid=$!
    ;;
  image)
    check_version "$(docker run --rm "$target" version)"
    # A public test key: the server only needs a valid key set to start.
    printf '%s' '{"keys":[{"kty":"OKP","crv":"Ed25519","kid":"a","x":"11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo"}]}' >"$work/jwks.json"
    chmod 644 "$work/jwks.json"
    docker create --name "$name" -p "127.0.0.1:$data_port:8080" -p "127.0.0.1:$admin_port:8081" \
      -e ENTITYBASE_ADMIN_ADDRESS=0.0.0.0:8081 -e ENTITYBASE_AUTH_ISSUER=https://issuer.example \
      -e ENTITYBASE_AUTH_AUDIENCE=entitybase -e ENTITYBASE_AUTH_ADMIN_ROLE=admin \
      -e ENTITYBASE_AUTH_JWKS_FILE=/jwks.json -e ENTITYBASE_UI_ENABLED=true -e ENTITYBASE_UI_CLIENT_ID=console \
      -e ENTITYBASE_UI_AUTHORIZATION_URL=https://issuer.example/authorize \
      -e ENTITYBASE_UI_TOKEN_URL=https://issuer.example/token "$target" >/dev/null
    docker cp --quiet "$work/jwks.json" "$name:/jwks.json"
    docker start "$name" >/dev/null
    ;;
  *) echo "unknown kind: $kind" >&2; exit 2 ;;
esac

for url in "http://127.0.0.1:$data_port/readyz" "http://127.0.0.1:$admin_port/ui/"; do
  if ! curl --fail --silent --output /dev/null --retry 20 --retry-delay 1 --retry-all-errors --max-time 5 "$url"; then
    echo "no answer from $url" >&2
    if [ "$kind" = image ]; then docker logs "$name" >&2; else cat "$work/log" >&2; fi
    exit 1
  fi
done
if [ -n "$pid" ] && ! kill -0 "$pid" 2>/dev/null; then
  echo "the program stopped: another server may be using the ports" >&2
  exit 1
fi
echo "$target $version works"
