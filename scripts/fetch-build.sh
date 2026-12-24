#!/usr/bin/env bash
# Fetch the build CI already made, instead of making it again (#3960). Nothing
# here builds.
#
#   fetch-build.sh pr N   the omniglass-build artifact of the successful `test`
#                         run for PR N's current head: the image and the binary
#   fetch-build.sh main   the image main last published, and the binary in it
#
# Either way the image is loaded as omniglass:dev-<build id> and the binary is
# put at bin/omniglass, which is what `omniglass lab run` and the SKIP_BUILD=1
# targets use. The shared omniglass:dev is left as it was. bin/omniglass.fetched
# holds "<build id> <commit> [image]", so make story can tell what it is
# recording, and name the image to the lab when the lab would not take it.
#
# Needs docker, unzip, flock, and an authenticated gh.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
REPO=hyperscaleav/omniglass
API=repos/$REPO

die() {
  echo "fetch-build: $*" >&2
  exit 1
}
usage() {
  echo "usage: make fetch-build PR=<n> | MAIN=1 (or $0 pr N | main)" >&2
  exit 2
}

shared=omniglass:dev
keep=omniglass:fetch-keep-$$
had_shared=""
loading=""
tmp=""
cid=""
# docker load sets every tag in the archive, the shared one included; put it
# back the way it was, on every exit path.
restore_shared() {
  [ -n "$loading" ] || return 0
  loading=""
  if [ -n "$had_shared" ]; then
    docker tag "$keep" "$shared" && docker rmi "$keep" >/dev/null
  elif docker image inspect "$shared" >/dev/null 2>&1; then
    docker rmi "$shared" >/dev/null
  fi
}
cleanup() {
  restore_shared || echo "fetch-build: could not restore $shared" >&2
  [ -z "$cid" ] || docker rm "$cid" >/dev/null || true
  if [ -n "$tmp" ]; then
    rm -f -- "$tmp/build.zip" "$tmp/image.tar.zst" "$tmp/omniglass"
    rmdir -- "$tmp"
  fi
}
trap cleanup EXIT

version_of() { "$1" --version | awk '{print $NF}'; }

# install_build BINARY VERSION COMMIT [IMAGE]: put the binary in place and note
# what it is. IMAGE is named when the lab must be told to run it.
install_build() {
  local bin=$1 version=$2 commit=$3 image=${4:-}
  mkdir -p bin
  install -m 0755 "$bin" bin/omniglass
  echo "$version $commit${image:+ $image}" >bin/omniglass.fetched
  echo "fetch-build: loaded omniglass:dev-$version and bin/omniglass (commit ${commit:0:7})"
}

pr_head() { gh api "$API/pulls/$1" --jq .head.sha; }

fetch_pr() {
  local n=$1 head runs id status conclusion art="" running="" failed="" succeeded="" version
  [ "$(uname -m)" = x86_64 ] || die "CI builds linux/amd64 only; on this machine, build with make"
  head=$(pr_head "$n")
  local of="#$n's head ${head:0:7}"
  runs=$(gh api "$API/actions/workflows/test.yml/runs?head_sha=$head&event=pull_request&per_page=50" \
    --jq '.workflow_runs[] | "\(.id) \(.status) \(.conclusion)"')
  [ -n "$runs" ] || die "no build: there is no test run for $of yet"
  # Newest first: the latest successful run that still holds its build.
  while read -r id status conclusion; do
    if [ "$status" != completed ]; then
      running=$id
    elif [ "$conclusion" != success ]; then
      failed=$id
    else
      succeeded=$id
      art=$(gh api "$API/actions/runs/$id/artifacts" \
        --jq "[.artifacts[] | select(.name == \"omniglass-build\" and (.expired | not) and .workflow_run.head_sha == \"$head\")][0].id // empty")
      [ -z "$art" ] || break
    fi
  done <<<"$runs"
  if [ -z "$art" ]; then
    [ -z "$running" ] || die "no build yet: the test run for $of is still running (run $running)"
    [ -z "$succeeded" ] || die "no build for $of: the run passed but kept none (the push did not change the app, the PR is a draft, or the build expired)"
    die "no build: the test run for $of did not succeed (run $failed)"
  fi

  tmp=$(mktemp -d)
  echo "fetch-build: downloading the build of $of"
  gh api "$API/actions/artifacts/$art/zip" >"$tmp/build.zip" ||
    die "the download failed. GitHub serves artifacts from *.blob.core.windows.net; check this network allows it"
  unzip -q "$tmp/build.zip" image.tar.zst omniglass -d "$tmp"
  [ "$(pr_head "$n")" = "$head" ] || die "#$n's head moved while downloading; run it again"
  chmod +x "$tmp/omniglass"
  version=$(version_of "$tmp/omniglass")

  # One fetch at a time moves the shared tag: two at once would each save and
  # put back the other's.
  exec 9<>"${TMPDIR:-/tmp}/omniglass-fetch-build-$(id -u).lock"
  flock 9
  if docker image inspect "$shared" >/dev/null 2>&1; then
    docker tag "$shared" "$keep"
    had_shared=1
  fi
  loading=1
  # docker load reads zstd itself, so no zstd tool is needed.
  docker load -q -i "$tmp/image.tar.zst"
  restore_shared
  flock -u 9
  local label
  label=$(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.version"}}' "omniglass:dev-$version") ||
    die "the image omniglass:dev-$version did not arrive with the binary"
  [ "$label" = "$version" ] || die "the image omniglass:dev-$version is build $label, not the binary's $version"
  install_build "$tmp/omniglass" "$version" "$head"
}

fetch_main() {
  local sha head ref
  sha=$(gh api "$API/actions/workflows/image.yml/runs?branch=main&event=push&status=success&per_page=1" \
    --jq '.workflow_runs[0].head_sha // empty')
  [ -n "$sha" ] || die "no build: main has no published image"
  head=$(gh api "$API/commits/main" --jq .sha)
  [ "$sha" = "$head" ] || echo "fetch-build: main is at ${head:0:7}, not published yet; taking the last published ${sha:0:7}"
  ref=ghcr.io/$REPO:sha-$sha
  docker pull -q "$ref" ||
    die "the pull failed. ghcr.io serves layers from pkg-containers.githubusercontent.com; check this network allows it"
  tmp=$(mktemp -d)
  cid=$(docker create "$ref")
  docker cp "$cid:/omniglass" "$tmp/omniglass"
  docker rm "$cid" >/dev/null
  cid=""
  chmod +x "$tmp/omniglass"
  local version
  version=$(version_of "$tmp/omniglass")
  [ "$version" = "$sha" ] || die "the binary in $ref is build $version, not $sha"
  docker tag "$ref" "omniglass:dev-$sha"
  local label
  label=$(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.version"}}' "omniglass:dev-$sha")
  if [ "$label" = "$sha" ]; then
    install_build "$tmp/omniglass" "$sha" "$sha"
    return
  fi
  # An image published before #3970 is labelled "latest", not the commit, so
  # the lab would refuse it by default: it is run with --image.
  install_build "$tmp/omniglass" "$sha" "$sha" "omniglass:dev-$sha"
  echo "fetch-build: run it with ./bin/omniglass lab run --image omniglass:dev-$sha (make story does this itself)"
}

[ "$(uname -s)" = Linux ] || die "CI builds Linux binaries only; on this machine, build with make"
case "${1:-}" in
pr)
  if [ $# -ne 2 ] || ! [[ $2 =~ ^[0-9]+$ ]]; then usage; fi
  fetch_pr "$2"
  ;;
main)
  [ $# -eq 1 ] || usage
  fetch_main
  ;;
*) usage ;;
esac
