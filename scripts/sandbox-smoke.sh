#!/usr/bin/env bash
# Starts the sandbox (omniglass lab sandbox, ADR-3945) once on this machine, with
# keys set in the shell that starts it, and shows that it comes up, that no
# process in either container was handed one, and that it leaves nothing behind.
# agent-test (#3944) tries pull requests in the sandbox on CI's runners, so CI
# runs this on the same kind of runner: a runner whose Docker the sandbox
# refuses fails here, not on someone's pull request.
#
# Usage: IMAGE=<image> OMNIGLASS=<binary> scripts/sandbox-smoke.sh
set -euo pipefail

IMAGE=${IMAGE:-omniglass:dev}
OMNIGLASS=${OMNIGLASS:-./bin/omniglass}
dir=$(mktemp -d)
ready="$dir/ready.env" log="$dir/log"
canary="canary-$RANDOM$RANDOM"
pid=""
stop() { [ -z "$pid" ] || { kill -INT "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; pid=""; }; }
trap 'rc=$?; stop; [ "$rc" = 0 ] || cat "$log" >&2; exit "$rc"' EXIT

echo "sandbox-smoke: Docker $(docker version --format '{{.Server.Version}}, API {{.Server.APIVersion}}')"
GH_TOKEN=$canary GITHUB_TOKEN=$canary CLAUDE_CODE_OAUTH_TOKEN=$canary ACTIONS_RUNTIME_TOKEN=$canary \
  "$OMNIGLASS" lab sandbox --image "$IMAGE" --port 0 --ready-file "$ready" >"$log" 2>&1 &
pid=$!
for _ in $(seq 180); do
  [ ! -s "$ready" ] || break
  kill -0 "$pid" 2>/dev/null || { echo "sandbox-smoke: the sandbox ended before it was ready" >&2; exit 1; }
  sleep 1
done
[ -s "$ready" ] || { echo "sandbox-smoke: not ready in 180 seconds" >&2; exit 1; }
# shellcheck disable=SC1090
. "$ready"
curl -sf "$LAB_HOST_URL/api/v1/auth/status" | grep -q '"lab":true' || { echo "sandbox-smoke: the console does not answer as a lab" >&2; exit 1; }

project=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "$LAB_SANDBOX")
looked=0
for c in $(docker ps -q --filter "label=com.docker.compose.project=$project"); do
  # What Docker was told, and what each process holds, read as root.
  docker inspect "$c" >"$dir/inspect"
  docker exec --user 0 --privileged "$c" sh -c 'for p in /proc/[0-9]*; do tr "\0" "\n" <"$p/environ"; tr "\0" " " <"$p/cmdline"; echo; done 2>/dev/null; true' >"$dir/procs"
  [ -s "$dir/procs" ] || { echo "sandbox-smoke: could not read the processes of $c" >&2; exit 1; }
  if grep -q "$canary" "$dir/inspect" "$dir/procs"; then echo "sandbox-smoke: a key reached the container $c" >&2; exit 1; fi
  looked=$((looked + 1))
done
[ "$looked" -ge 2 ] || { echo "sandbox-smoke: found $looked containers, want the sandbox and its relay" >&2; exit 1; }
if grep -q "$canary" "$ready"; then echo "sandbox-smoke: a key is in the ready file" >&2; exit 1; fi

stop
trap - EXIT
left=$(docker ps -aq --filter "label=com.docker.compose.project=$project")
[ -z "$left" ] || { echo "sandbox-smoke: the sandbox left containers behind: $left" >&2; exit 1; }
echo "sandbox-smoke: ok, $looked containers and no key in either"
