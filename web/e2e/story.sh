#!/usr/bin/env bash
# A PR's story (#3360): one short video that shows a reviewer what the PR does,
# in the console, the CLI, or both, recorded on the author's machine and shown
# at the top of the PR body. A person records on their machine; an agent records
# in its own run (#3369). No CI job records stories.
#
#   story.sh record ID        record web/e2e/stories/ID.yaml (a walkthrough
#                             script; cli steps show the terminal) on a
#                             throwaway lab, to web/e2e/stories/out/ID/
#   story.sh commit N ID      the first half of publish alone: the evidence
#                             commit, pushed through origin (no gh)
#   story.sh publish N ID     commit that recording and its script to the
#                             evidence ref of PR or issue N
#                             (refs/walkthroughs/pr-N, never a branch), then
#                             write its clip into that PR's or issue's body
#                             between the clip markers (an issue's story is a
#                             bug's repro video)
#
# The script is the walkthrough format (web/e2e/walkthroughlib.mjs) and is held
# to its budget. It is not committed: web/e2e/stories/ is gitignored, and the
# script travels with its video on the evidence ref.
#
# Prereqs: docker and `make` (make story runs it) to record; git push access
# and an authenticated gh to publish. With the gh image extension and a
# browser signed in to GitHub (gh image check-token), publish also uploads the
# video so the body plays it inline with controls.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
DIR=web/e2e/stories
OUT=$DIR/out

usage() {
  echo "usage: $0 record ID | commit N ID | publish N ID (N a PR or an issue)" >&2
  exit 2
}
valid_id() {
  [[ $1 =~ ^[a-z0-9][a-z0-9-]*$ ]] || { echo "story: id \"$1\" must be lowercase letters, digits and hyphens" >&2; exit 2; }
}

mode=${1:-}
case "$mode" in
record)
  [ $# -eq 2 ] || usage
  id=$2
  valid_id "$id"
  [ -f "$DIR/$id.yaml" ] || { echo "story: no script $DIR/$id.yaml (a walkthrough script; see web/e2e/walkthroughlib.mjs)" >&2; exit 2; }
  # The clip names the commit it was recorded from; uncommitted changes would
  # make that a claim about code the commit does not hold.
  if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
    echo "story: warning: the tree has uncommitted changes; the clip will name $(git rev-parse --short HEAD), so commit first and record again" >&2
  fi
  # A fetched build (make fetch-build, #3960) is one commit's: record it only
  # from that commit's checkout, so the clip names what the video shows.
  if [ -f bin/omniglass.fetched ] && [ -x bin/omniglass ]; then
    read -r build commit image <bin/omniglass.fetched
    if [ "$(bin/omniglass --version | awk '{print $NF}')" = "$build" ] && [ "$(git rev-parse HEAD)" != "$commit" ]; then
      echo "story: bin/omniglass is the fetched build of ${commit:0:7}, this checkout is at $(git rev-parse --short HEAD); check out ${commit:0:7}, or fetch again" >&2
      exit 1
    fi
    # An image the lab will not take by itself (a main image published before #3970) is named to it.
    if [ "$(bin/omniglass --version | awk '{print $NF}')" = "$build" ] && [ -n "$image" ]; then
      export OMNIGLASS_LAB_IMAGE="${OMNIGLASS_LAB_IMAGE:-$image}"
    fi
  fi
  git rev-parse HEAD >"$DIR/.recorded-$id"
  WALK_DIR=$DIR WALK_KIND=story bash web/e2e/walkthroughs.sh record "$id"
  ;;
commit | publish)
  [ $# -eq 3 ] || usage
  pr=$2 id=$3
  [[ $pr =~ ^[0-9]+$ ]] || { echo "story: N must be a PR or issue number" >&2; exit 2; }
  valid_id "$id"
  manifest="$OUT/$id/walkthrough.json"
  [ -f "$manifest" ] || { echo "story: no recording at $OUT/$id; run make story ID=$id first" >&2; exit 1; }

  # The files to publish: what the manifest names (validated: it carries the
  # budget mark), plus the script, each under <id>/. Nothing else the
  # recorder left in out/ is published.
  files_list=$(node web/e2e/walkthrough-pr.mjs files "$manifest") || exit 1
  mapfile -t files <<<"$files_list"
  tmp=$(mktemp -d)
  trap 'rm -r -- "$tmp"' EXIT
  mkdir -p "$tmp/tree/$id"
  for f in "${files[@]}"; do cp -- "$OUT/$f" "$tmp/tree/$f"; done
  cp -- "$DIR/$id.yaml" "$tmp/tree/$id/story.yaml"

  # The evidence commit is built in this checkout's own repository, with an
  # index of its own (no branch, no work tree touched), and pushed through
  # origin: whatever lets this checkout push (a person's credentials, an
  # agent's token-wired checkout) pushes the evidence too. It stacks on the
  # ref's last commit, so an older clip's SHA stays reachable.
  ref="refs/walkthroughs/pr-$pr"
  gd=$(git rev-parse --absolute-git-dir)
  g() { git --git-dir="$gd" -c core.hooksPath=/dev/null "$@"; }
  parents=()
  if [ -n "$(g ls-remote origin "$ref")" ]; then
    g fetch -q --no-tags origin "+$ref:refs/evidence/pr-$pr"
    parents=(-p "$(g rev-parse "refs/evidence/pr-$pr")")
  fi
  GIT_INDEX_FILE="$tmp/index" g --work-tree="$tmp/tree" -C "$tmp/tree" add -A .
  tree=$(GIT_INDEX_FILE="$tmp/index" g write-tree)
  sha=$(g commit-tree "$tree" "${parents[@]}" -m "story evidence for #$pr")
  g push -q origin "$sha:$ref"
  [ "${#parents[@]}" -eq 0 ] || g update-ref -d "refs/evidence/pr-$pr"
  echo "story: committed $sha to $ref"
  [ "$mode" = publish ] || exit 0

  repo=$(gh repo view --json nameWithOwner --jq .nameWithOwner)
  # A PR's story is checked against its head; an issue (a bug's repro) has none.
  kind=pr
  head=$(gh pr view "$pr" --json headRefOid --jq .headRefOid 2>/dev/null) || { kind=issue; head=""; }
  recorded=$(cat "$DIR/.recorded-$id" 2>/dev/null || echo "")
  [ -n "$recorded" ] || recorded=${head:-$(git rev-parse HEAD)}
  if [ -n "$head" ] && [ "$recorded" != "$head" ]; then
    echo "story: note: recorded from ${recorded:0:7}, the PR head is ${head:0:7}; re-record if the change since moved what it shows" >&2
  fi

  # GitHub's page plays inline only a video uploaded to GitHub, with pause and
  # scrub controls; gh image uploads it with the browser's GitHub session,
  # which a workstation has and a headless machine does not. Without it the
  # clip falls back to the animated preview, which loops with no controls.
  video=""
  if gh image --version >/dev/null 2>&1 && gh image check-token >/dev/null 2>&1; then
    video=$(gh image --repo "$repo" "$OUT/$id/$id.mp4" | grep -o 'https://github.com/user-attachments/assets/[0-9a-f-]*' | head -n 1) || video=""
    [ -n "$video" ] && echo "story: uploaded the video to GitHub; the body plays it inline with controls"
  fi
  [ -n "$video" ] || echo "story: note: no GitHub browser session here (gh image check-token), so the body shows the looping preview; publish from a workstation to embed the playable video" >&2

  # The clip into the body, between its markers.
  REPO=$repo SHA=$sha HEAD_SHA=$recorded VIDEO=$video node web/e2e/story.mjs clip "$manifest" >"$tmp/clip.md"
  gh "$kind" view "$pr" --json body --jq .body >"$tmp/body.md"
  node web/e2e/story.mjs splice "$tmp/body.md" "$tmp/clip.md" >"$tmp/new.md"
  if cmp -s "$tmp/body.md" "$tmp/new.md"; then
    echo "story: the PR body's clip is already current"
  else
    gh "$kind" edit "$pr" --body-file "$tmp/new.md" >/dev/null
    echo "story: wrote the clip into #$pr's body"
  fi
  ;;
*) usage ;;
esac
