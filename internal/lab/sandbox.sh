# The sandbox's supervisor (#3945). It runs as root, is passed to bash by
# `omniglass lab sandbox`, and is ours: nothing in it comes from the image being
# tried. That image's binary arrives on stdin, runs only as an unprivileged
# user, and is never started before the seal below is checked. The lines that
# start each process are written after this by sandboxScript, from the same plan
# `omniglass lab run` starts its containers from.
set -uo pipefail

BIN=/opt/omniglass/omniglass
declare -A NAMES=()

say() { echo "sandbox: $*"; }
die() {
  echo "sandbox: $*" >&2
  exit 1
}
# Leaving ends the container, and every process in it with it.
trap 'exit 143' TERM INT

# as UID CAPS COMMAND...: run a command as an unprivileged user that can gain
# nothing, holding only the capabilities named (",+net_admin", or none).
as() {
  local uid=$1 caps=$2
  shift 2
  exec setpriv --reuid "$uid" --regid "$uid" --clear-groups --no-new-privs \
    --inh-caps="-all$caps" --ambient-caps="-all$caps" -- "$@"
}

# start NAME UID CAPS COMMAND...: a long-lived process, its output prefixed
# with its name by a process that holds nothing either.
start() {
  local name=$1
  shift
  (as "$@") </dev/null 2>&1 | (as 65534 '' sed -u "s/^/$name: /") &
  NAMES[$!]=$name
}

# once NAME UID CAPS COMMAND...: a process that must finish well. It runs in
# the background and is waited for, so a stop ends the wait at once.
once() {
  local name=$1
  start "$@"
  local pid=$!
  unset "NAMES[$pid]"
  wait "$pid" || die "the $name failed (exit $?)"
}

# running: every process started so far still runs, or say which stopped. They
# are other users', whom a root without CAP_KILL may not signal, so it looks.
running() {
  local pid rc
  for pid in "${!NAMES[@]}"; do
    if [ ! -d "/proc/$pid" ]; then
      wait "$pid"
      rc=$?
      die "the ${NAMES[$pid]} stopped (exit $rc)"
    fi
  done
}

# await WHAT COMMAND...: wait for a command to succeed, up to two minutes.
await() {
  local what=$1 deadline=$((SECONDS + 120))
  shift
  until "$@" >/dev/null 2>&1; do
    running
    [ "$SECONDS" -lt "$deadline" ] || die "timed out waiting for $what"
    sleep 0.2
  done
}

listening() { (exec 9<>"/dev/tcp/127.0.0.1/$1"); }

# resolves: a name on the internet has an address here, which it must not.
resolves() { timeout 3 getent hosts example.com >/dev/null; }

# sealed: this network has no way out, checked from inside before anything of
# the image being tried runs.
sealed() {
  local iface dest rest
  while read -r iface dest rest; do
    [ "$dest" != 00000000 ] || die "not sealed: $iface has a default route"
  done </proc/net/route
  [ ! -s /proc/net/if_inet6 ] || die "not sealed: IPv6 is on"
  [ "$(cat /proc/sys/net/ipv6/conf/default/disable_ipv6)" = 1 ] || die "not sealed: a new interface would have IPv6"
  if resolves; then die "not sealed: names on the internet resolve"; fi
}

# keep: hold the sandbox up while every process runs.
keep() {
  say "every process is up"
  while :; do
    running
    sleep 1 &
    wait $!
  done
}

# The binary first, then the stream stays open: when the command that started
# the sandbox goes away, however hard it was killed, the stream closes and the
# sandbox ends.
exec 3<&0
head -c "$1" <&3 >"$BIN.part" || die "could not take the binary"
[ "$(stat -c %s "$BIN.part")" = "$1" ] || die "the binary arrived cut short"
chmod 0755 "$BIN.part" && mv "$BIN.part" "$BIN" || die "could not place the binary"
(
  cat <&3 >/dev/null
  say "the command that started this sandbox is gone"
  kill -TERM $$
) &
exec 3<&-
sealed
say "sealed: no route out, no IPv6, no names"

