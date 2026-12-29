#!/usr/bin/env bash
# An older release with real data, moved to the build in this tree (#4163). It is how a
# finder looks for what an upgrade loses, changes or refuses.
#
#   upgrade.sh start <version>   download that release (0.2.0), check it against its
#                                checksums, and run its own lab, keeping its data. Use it as
#                                a person would, to give it data worth losing.
#   upgrade.sh swap              stop it and start this tree's build (make) on the same data
#   upgrade.sh release           stop whichever runs and remove its containers and volumes
#
# start and swap write web/e2e/probe/out/stack.env, the file probe.sh hold writes, so
# probe.sh replay, probe.sh outpost and the CLI reach this lab the same way. The token in it
# is for PROBE_USER (default operator). Snapshot before and after with upgradesnap.mjs.
#
# The lab puts its own seed back on every start, so a seeded row the upgrade lost can come
# back. Things a person made on the old release do not: judge an upgrade by those first.
#
# One at a time per tree. Prereqs: docker, curl, sha256sum; make before swap.
set -euo pipefail
# This lab signs in with the well-known login, whatever password this shell sets for another.
unset OMNIGLASS_LAB_OWNER_PASSWORD
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
OUT=web/e2e/probe/out
UP=$OUT/upgrade
STATE=$UP/state

die() { echo "upgrade: $*" >&2; exit 1; }
usage() { echo "usage: $0 start <version> | swap | release" >&2; exit 2; }

# The lab's process, only when it is still this project's lab.
owner() {
  local pid
  pid=$(sed -n "s/^LAB_OWNER_PID='\{0,1\}\([0-9]*\)'\{0,1\}$/\1/p" "$UP/lab.env" 2>/dev/null || true)
  [ -n "$pid" ] && ps -o args= -p "$pid" 2>/dev/null | grep -q -- "--project $PROJECT" && echo "$pid"
  return 0
}

stop_lab() {
  local pid
  pid=$(owner)
  [ -n "$pid" ] || return 0
  kill -TERM "$pid"
  for _ in $(seq 1 90); do
    kill -0 "$pid" 2>/dev/null || return 0
    sleep 1
  done
  die "the lab (process $pid) did not stop within 90 seconds"
}

# Run a binary's own learner's lab, kept, and wait until it says it is ready.
run_lab() {
  local bin=$1 log=$2
  : >"$UP/lab.env"
  nohup "$bin" lab run --project "$PROJECT" --port 0 --ready-file "$ROOT/$UP/lab.env" >"$log" 2>&1 </dev/null &
  local pid=$!
  until [ -s "$UP/lab.env" ]; do
    kill -0 "$pid" 2>/dev/null || { tail -20 "$log" >&2; die "the lab stopped before it was ready (log: $log)"; }
    sleep 2
  done
  set -a
  # shellcheck disable=SC1091
  . "$UP/lab.env"
  set +a
  local user=${PROBE_USER:-operator} token
  token=$(docker run --rm --network "$LAB_NETWORK" -e OMNIGLASS_DSN="$LAB_DSN" "$LAB_IMAGE" token "$user" --description finder 2>/dev/null |
    grep -o 'ogp_[A-Za-z0-9_-]*') || die "could not mint a token for $user"
  cat >"$OUT/stack.env" <<ENV
OG_E2E_BASE=$LAB_HOST_URL
OMNIGLASS_SERVER=$LAB_HOST_URL
OMNIGLASS_TOKEN=$token
OG_E2E_USER=$user
OG_E2E_PASSWORD=dev
OG_OWNER_TOKEN=$LAB_TOKEN
OG_STACK_NET=$LAB_NETWORK
OG_STACK_IMAGE=$LAB_IMAGE
OG_STACK_SRV_URL=$LAB_SERVER_URL
OG_STACK_LABELS='$LAB_LABELS'
ENV
  echo "upgrade: $("$bin" --version) at $LAB_HOST_URL/web as $user; $OUT/stack.env says how to reach it"
}

case "${1:-}" in
start)
  version=${2:-}
  [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || usage
  [ ! -s "$STATE" ] || die "an upgrade lab is already up ($(cat "$STATE")); run $0 release first"
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64 | arm64) arch=arm64 ;; *) die "no release for $(uname -m)" ;; esac
  dir=$UP/$version
  mkdir -p "$dir"
  tar=omniglass_${version}_${os}_${arch}.tar.gz
  base=${UPGRADE_RELEASES:-https://github.com/hyperscaleav/omniglass/releases/download}/v$version
  curl -fsSL -o "$dir/checksums.txt" "$base/checksums.txt" || die "no release $version at $base"
  curl -fsSL -o "$dir/$tar" "$base/$tar" || die "release $version has no $tar"
  (cd "$dir" && grep "  $tar\$" checksums.txt | sha256sum -c - >/dev/null) || die "$tar does not match its checksum"
  tar -xzf "$dir/$tar" -C "$dir" omniglass
  PROJECT=ogup-$$-$(od -An -N3 -tx1 /dev/urandom | tr -d ' \n')
  echo "$PROJECT" >"$STATE"
  run_lab "$ROOT/$dir/omniglass" "$UP/old.log"
  ;;
swap)
  [ -s "$STATE" ] || die "nothing to upgrade; run $0 start <version> first"
  [ -x bin/omniglass ] || die "no bin/omniglass; run make first"
  PROJECT=$(cat "$STATE")
  stop_lab
  run_lab "$ROOT/bin/omniglass" "$UP/new.log"
  ;;
release)
  [ -s "$STATE" ] || { echo "upgrade: nothing to release" >&2; exit 0; }
  PROJECT=$(cat "$STATE")
  stop_lab
  # The lab keeps its data on purpose; these volumes are this script's own.
  mapfile -t vols < <(docker volume ls -q --filter "label=omniglass.lab=$PROJECT")
  [ "${#vols[@]}" -eq 0 ] || docker volume rm "${vols[@]}" >/dev/null
  : >"$STATE"
  : >"$OUT/stack.env"
  echo "upgrade: released $PROJECT"
  ;;
*) usage ;;
esac
