#!/usr/bin/env bash
# The shell half of agent-test (#3944, ADR-3944): what its jobs do with git,
# docker and gh. The decisions are web/e2e/agenttestlib.mjs's, and who may start
# a run is agent-trust.sh's.
#
#   agent-test.sh gather DIR HEAD BASE   write what the plan needs of the diff to DIR, from this
#                                        repository's objects: nothing of the PR is checked out or run
#   agent-test.sh build SRC OUT          build SRC's image and take the binary out of it. It runs
#                                        SRC's code, so only a job that holds nothing may call it
#   agent-test.sh ready                  print yes when a security finding has somewhere private to
#                                        go (SEAL_PUBLIC_KEY, and the App APP_SLUG may write advisories)
#   agent-test.sh evidence N DIR         commit DIR on top of PR N's evidence ref, print the commit
#   agent-test.sh post N BOT FILE        make FILE the one comment by BOT on PR N
#   agent-test.sh advise FILE            open FILE as a draft security advisory, unless one with its
#                                        title is open already
#
# post and advise need gh with GH_TOKEN, and REPO. Prereqs: bash 4.4+, git, jq.
set -euo pipefail
shopt -s inherit_errexit

usage() { sed -n '/^#   agent-test/,/^#$/s/^# \{0,1\}//p' "$0" >&2; exit 64; }
number() { [[ $1 =~ ^[0-9]+$ ]] || { echo "agent-test: $1 is not a PR number" >&2; exit 64; }; }
sha() { [[ $1 =~ ^[0-9a-f]{40}$ ]] || { echo "agent-test: $1 is not a full commit id" >&2; exit 64; }; }

mode=${1:-}
[ $# -eq 0 ] || shift
case "$mode" in
gather)
  [ $# -eq 3 ] || usage
  dir=$1 head=$2 base=$3
  sha "$head"; sha "$base"
  git diff --name-only --no-renames "$base" "$head" >"$dir/files.txt"
  # Generated files are left out by this checkout's own .gitattributes.
  git diff --no-ext-diff --no-textconv "$base" "$head" -- . ':(exclude,attr:linguist-generated)' ':(exclude)web/pnpm-lock.yaml' ':(exclude)go.sum' >"$dir/diff.patch"
  git show "$head:web/src/lib/routemanifest.ts" >"$dir/routes.ts" 2>/dev/null || : >"$dir/routes.ts"
  git grep -nE "(from|import) *\(?['\"]\.\.?/" "$head" -- web/src | sed "s/^$head://" >"$dir/imports.txt" || : >"$dir/imports.txt"
  ;;
build)
  [ $# -eq 2 ] || usage
  src=$1 out=$2
  tag="omniglass-agent-test-build:$$"
  version=$(sed -nE 's/^go ([0-9.]+)$/\1/p' "$src/go.mod" | head -n 1)
  docker build --quiet --build-arg "GO_VERSION=$version" -t "$tag" "$src" >/dev/null
  id=$(docker create "$tag")
  docker cp "$id:/omniglass" "$out"
  docker rm "$id" >/dev/null
  ;;
ready)
  [ -n "${SEAL_PUBLIC_KEY:-}" ] || { echo no; exit 0; }
  may=$(gh api "apps/${APP_SLUG:?}" --jq '.permissions.repository_advisories // ""' 2>/dev/null) || may=""
  if [ "$may" = write ]; then echo yes; else echo no; fi
  ;;
evidence)
  [ $# -eq 2 ] || usage
  number "$1"
  ref="refs/walkthroughs/pr-$1"
  mine="refs/evidence/agent-test-$1"
  dir=$(cd -- "$2" && pwd)
  gd=$(git rev-parse --absolute-git-dir)
  # Not sparse, or git add would skip a folder the job did not check out.
  g() { git --git-dir="$gd" --work-tree="$dir" -c core.hooksPath=/dev/null -c core.sparseCheckout=false "$@"; }
  work=$(mktemp -d)
  export GIT_INDEX_FILE="$work/index"
  trap 'rm -- "$work/index"; rmdir -- "$work"' EXIT
  parents=()
  # On top of what is there, so the PR's story keeps its place (story.sh).
  if [ -n "$(g ls-remote origin "$ref")" ]; then
    g fetch -q --no-tags origin "+$ref:$mine"
    parents=(-p "$(g rev-parse "$mine")")
    g read-tree "$mine"
  else
    g read-tree --empty
  fi
  (cd -- "$dir" && g add -f --ignore-removal .)
  commit=$(g commit-tree "$(g write-tree)" "${parents[@]}" -m "agent-test captures for #$1")
  g push -q origin "$commit:$ref"
  echo "$commit"
  ;;
post)
  [ $# -eq 3 ] || usage
  number "$1"
  bot=$2 file=$3
  id=$(gh api "repos/${REPO:?}/issues/$1/comments" --paginate --jq '.[] | {id, user: .user.login, body}' |
    jq -rs --arg bot "$bot" '[.[] | select((.user | ascii_downcase) == ($bot | ascii_downcase) and (.body | startswith("<!-- agent-test -->")))][0].id // ""')
  if [ -n "$id" ]; then
    jq -Rs '{body: .}' "$file" | gh api -X PATCH "repos/$REPO/issues/comments/$id" --input - --silent
    echo "agent-test: updated the comment"
  else
    jq -Rs '{body: .}' "$file" | gh api -X POST "repos/$REPO/issues/$1/comments" --input - --silent
    echo "agent-test: posted the comment"
  fi
  ;;
advise)
  [ $# -eq 1 ] || usage
  title=$(jq -r .summary "$1")
  open=$(gh api "repos/${REPO:?}/security-advisories?state=draft&per_page=100" --paginate --jq '.[].summary')
  grep -qxF -- "$title" <<<"$open" || gh api -X POST "repos/$REPO/security-advisories" --input "$1" --silent
  ;;
*) usage ;;
esac
