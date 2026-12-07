#!/usr/bin/env bash
# A PR's story (#3360): one short video that shows a reviewer what the PR does,
# in the console, the CLI, or both, recorded on the author's machine and shown
# at the top of the PR body. Nothing records in CI.
#
#   story.sh record ID        record web/e2e/stories/ID.yaml (a walkthrough
#                             script; cli steps show the terminal) on a
#                             throwaway lab, to web/e2e/stories/out/ID/
#   story.sh publish PR ID    commit that recording and its script to the PR's
#                             evidence ref (refs/walkthroughs/pr-PR, never the
#                             branch), then write its clip into the PR body
#                             between the clip markers
#
# The script is the walkthrough format (web/e2e/walkthroughlib.mjs) and is held
# to its budget. It is not committed: web/e2e/stories/ is gitignored, and the
# script travels with its video on the evidence ref.
#
# Prereqs: docker and `make` (make story runs it) to record; git push access
# and an authenticated gh to publish.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
DIR=web/e2e/stories
OUT=$DIR/out

usage() {
  echo "usage: $0 record ID | publish PR ID" >&2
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
  git rev-parse HEAD >"$DIR/.recorded-$id"
  WALK_DIR=$DIR bash web/e2e/walkthroughs.sh record "$id"
  ;;
publish)
  [ $# -eq 3 ] || usage
  pr=$2 id=$3
  [[ $pr =~ ^[0-9]+$ ]] || { echo "story: PR must be a number" >&2; exit 2; }
  valid_id "$id"
  manifest="$OUT/$id/walkthrough.json"
  [ -f "$manifest" ] || { echo "story: no recording at $OUT/$id; run make story ID=$id first" >&2; exit 1; }
  repo=$(gh repo view --json nameWithOwner --jq .nameWithOwner)
  head=$(gh pr view "$pr" --json headRefOid --jq .headRefOid)
  recorded=$(cat "$DIR/.recorded-$id" 2>/dev/null || echo "")
  [ -n "$recorded" ] || recorded=$head
  if [ "$recorded" != "$head" ]; then
    echo "story: note: recorded from ${recorded:0:7}, the PR head is ${head:0:7}; re-record if the change since moved what it shows" >&2
  fi

  # The files to publish: what the manifest names (validated: it carries the
  # budget mark), plus the script, each under <id>/.
  mapfile -t files < <(node web/e2e/walkthrough-pr.mjs files "$manifest")
  [ "${#files[@]}" -gt 0 ] || exit 1
  tmp=$(mktemp -d)
  trap 'rm -r -- "$tmp"' EXIT
  mkdir -p "$tmp/tree/$id"
  for f in "${files[@]}"; do cp -- "$OUT/$f" "$tmp/tree/$f"; done
  cp -- "$DIR/$id.yaml" "$tmp/tree/$id/story.yaml"

  # Commit on top of the ref's last commit (so an older clip's SHA stays
  # reachable) in a scratch repository, and push only that ref.
  ref="refs/walkthroughs/pr-$pr"
  url=$(git remote get-url origin)
  g() { git --git-dir="$tmp/git" -c core.hooksPath=/dev/null "$@"; }
  git init -q --bare "$tmp/git"
  parents=()
  if [ -n "$(g ls-remote "$url" "$ref")" ]; then
    g fetch -q --no-tags --depth=1 "$url" "+$ref:refs/evidence/parent"
    parents=(-p "$(g rev-parse refs/evidence/parent)")
  fi
  g --work-tree="$tmp/tree" add -A .
  tree=$(g write-tree)
  sha=$(g commit-tree "$tree" "${parents[@]}" -m "story evidence for #$pr")
  g push -q "$url" "$sha:$ref"
  echo "story: committed $sha to $ref"

  # The clip into the body, between its markers.
  REPO=$repo SHA=$sha HEAD_SHA=$recorded node web/e2e/story.mjs clip "$manifest" >"$tmp/clip.md"
  gh pr view "$pr" --json body --jq .body >"$tmp/body.md"
  node web/e2e/story.mjs splice "$tmp/body.md" "$tmp/clip.md" >"$tmp/new.md"
  if cmp -s "$tmp/body.md" "$tmp/new.md"; then
    echo "story: the PR body's clip is already current"
  else
    gh pr edit "$pr" --body-file "$tmp/new.md" >/dev/null
    echo "story: wrote the clip into #$pr's body"
  fi
  ;;
*) usage ;;
esac
