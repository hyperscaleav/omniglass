#!/usr/bin/env bash
# Record walkthroughs (#924) on the lab (omniglass lab run, #1193; #1197): a
# throwaway lab per invocation, torn down on every exit path
# (web/e2e/lib/lab.sh).
#
#   walkthroughs.sh record [ID...]  record web/e2e/walkthroughs/<ID>.yaml (default: every
#                                 one) to web/e2e/walkthroughs/out/<ID>/: <ID>.mp4,
#                                 preview.webp, poster.png, step-NN.png,
#                                 walkthrough.json; the ids
#                                 that failed are listed in out/failed.txt, and
#                                 out/stack-up marks that the lab came up, and
#                                 out/infra that it did not because the registry
#                                 refused an image pull for its rate limit
#                                 (#2020); WALK_DIR records from another
#                                 directory under web/ (a PR's story, #3360)
#   walkthroughs.sh selftest      the recorder's own test: a broken step fails naming the
#                                 step and its wait, keeping its stills; an over-budget
#                                 walkthrough (or preview) fails naming which limit,
#                                 and a preview opening on a blank frame, or a recording
#                                 whose title card never paints, fails
#
# Per walkthrough: the recorder (web/e2e/walkthrough.mjs) plays the script in a
# Playwright container on the lab network (after the script's setup, if any)
# and writes a webm; ffmpeg, in its
# own pinned container with no network, converts it to H.264 mp4 and encodes the
# animated WebP preview from that mp4 (#937); ffprobe reads the mp4's duration;
# and the budget gate (MAX_SECONDS, MAX_BYTES and MAX_PREVIEW_BYTES in
# walkthroughlib.mjs) passes or fails it. A walkthrough is a test: any failure
# exits non-zero, naming it.
#
# Prereqs: docker, and `make` run first (make walkthroughs does): the lab is
# the binary and the image it builds.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
. web/e2e/lib/lab.sh

# The walkthroughs need the world's locations, outpost and simulated
# components; a fresh install (STACK_SCENARIO=empty) has none.
if [ "${STACK_SCENARIO:-}" = empty ]; then
  echo "$(basename "$0"): STACK_SCENARIO=empty has no world to walk through; use make probe for a fresh install" >&2
  exit 2
fi

# Static ffmpeg with libx264, pinned by digest. The tag publishes one amd64
# manifest and no multi-platform index, so this is amd64 only (an arm64 host
# needs amd64 emulation registered with Docker).
FFMPEG_IMG=jrottenberg/ffmpeg:7.1-alpine@sha256:8ec1ee1f6a0fcd37c97725827b6b7832795c9596e3439b8da56d7700d61ae778
# WALK_DIR records scripts from another directory under web/ (a PR's story,
# web/e2e/stories, #3360) with the same recorder, lab and budget.
DIR=${WALK_DIR:-web/e2e/walkthroughs}
[[ $DIR == web/* && $DIR != *..* ]] || { echo "walkthroughs: WALK_DIR must be a directory under web/" >&2; exit 2; }
OUT=$DIR/out

# The animated preview (#937): what plays inline on the PR comment and a docs
# page, so it is cut down from the mp4 to a size a page can load (a 50s
# walkthrough lands under 1 MB) while the caption bar and the console's text stay
# legible: 8 frames a second (the cursor's glide still reads as motion), 960px
# wide (lanczos keeps small text sharp), lossy quality 70, looping forever.
PREVIEW_FPS=8
PREVIEW_WIDTH=960
PREVIEW_QUALITY=70

mode=${1:-record}
[ $# -eq 0 ] || shift

# A walkthrough id names its script, its out dir and its mp4: lowercase
# letters, digits and hyphens only (the recorder holds the same rule).
valid_id() {
  [[ $1 =~ ^[a-z0-9-]+$ ]] || { echo "walkthroughs: walkthrough id \"$1\" must be lowercase letters, digits and hyphens" >&2; return 1; }
}

case "$mode" in
record)
  if [ $# -gt 0 ]; then
    files=()
    for id in "$@"; do
      [ -f "$DIR/$id.yaml" ] || { echo "walkthroughs: no walkthrough $DIR/$id.yaml" >&2; exit 2; }
      files+=("$DIR/$id.yaml")
    done
  else
    mapfile -t files < <(ls "$DIR"/*.yaml)
    [ "${#files[@]}" -gt 0 ] || { echo "walkthroughs: none under $DIR" >&2; exit 2; }
  fi
  ;;
selftest) ;;
*)
  echo "usage: $0 record [ID...] | selftest" >&2
  exit 2
  ;;
esac
if [ "$mode" = record ]; then
  for f in "${files[@]}"; do valid_id "$(basename "$f" .yaml)" || exit 2; done
fi

# The ffmpeg image (or ffprobe, with --entrypoint ffprobe) on directory $1,
# mounted at /o, as this user, offline. Labeled as the lab's and run in the
# background like lab_run, so a signal reaches the trap at once and the lab's
# teardown (or the reaper) stops the container; not lab_run itself, which
# joins the lab network.
ffmpeg_in() {
  local dir=$1 rc=0
  shift
  docker run --rm "${LAB_LABEL_ARGS[@]}" --network none --user "$(id -u):$(id -g)" -v "$ROOT/$dir:/o" "$@" &
  LAB_FG_PID=$!
  wait "$LAB_FG_PID" || rc=$?
  LAB_FG_PID=""
  return "$rc"
}

# Record $1 (a script, <dir>/<id>.yaml) into $2 (an out dir, repo-relative,
# out/<id>/ for a shipped walkthrough): the webm, then the mp4, its preview,
# and their budget.
# Env overrides for the recorder (the lowered budget) pass
# through budget_one's -e flags in $WT_ENV.
walkthrough_one() {
  local file=$1 out=$2 id
  id=$(basename "$file" .yaml)
  valid_id "$id" || return 1
  echo "walkthrough $id: recording" >&2
  lab_pw node e2e/walkthrough.mjs record "${file#web/}" "${out#web/}" || return 1
  ffmpeg_in "$out" "$FFMPEG_IMG" -hide_banner -loglevel error -y -i "/o/$id.webm" \
    -c:v libx264 -preset slow -crf 26 -pix_fmt yuv420p -movflags +faststart -an "/o/$id.mp4" || return 1
  rm -- "$out/$id.webm"
  # The preview opens on a frame of the painted card, chosen from the
  # recording (#1271), past the video's blank lead-in.
  local start
  start=$(preview_start "$out" "$id") || return 1
  ffmpeg_in "$out" "$FFMPEG_IMG" -hide_banner -loglevel error -y -ss "$start" -i "/o/$id.mp4" \
    -vf "fps=$PREVIEW_FPS,scale=$PREVIEW_WIDTH:-2:flags=lanczos" \
    -c:v libwebp_anim -lossless 0 -quality "$PREVIEW_QUALITY" -compression_level 6 -loop 0 -an /o/preview.webp || return 1
  local seconds ymax
  seconds=$(ffmpeg_in "$out" --entrypoint ffprobe "$FFMPEG_IMG" -v error \
    -show_entries format=duration -of default=noprint_wrappers=1:nokey=1 "/o/$id.mp4") || return 1
  ymax=$(opening_ymax "$out" "$id" "$start") || return 1
  budget_one "$out" "$id" "$seconds" "$ymax" "${WT_ENV[@]}"
}

# Where the preview of out dir $1's mp4 ($2) opens, in seconds, printed: the
# first frame at or after the title card's paint time (card-painted.txt, the
# recorder's) through the card's hold whose brightest luma reaches the card's
# text (previewStartFromLumas in walkthroughlib.mjs, run by `node
# e2e/walkthrough.mjs preview-start`). One signalstats YMAX per frame over the
# mp4, which that function windows; the choice is made from the recording, not a
# guessed lag, so a loaded runner's slow video only moves the start later.
# Fails, naming the window and the brightest luma, when the card never painted.
preview_start() {
  local out=$1 id=$2
  rm -f -- "$out/preview-lumas.txt"
  ffmpeg_in "$out" "$FFMPEG_IMG" -hide_banner -loglevel error -y -i "/o/$id.mp4" \
    -vf "signalstats,metadata=mode=print:key=lavfi.signalstats.YMAX:file=/o/preview-lumas.txt" -f null - || return 1
  lab_run -v "$ROOT:/w" -w /w/web --user "$(id -u):$(id -g)" -e HOME=/tmp \
    "$LAB_PWIMG" node e2e/walkthrough.mjs preview-start "$id" "${out#web/}/card-painted.txt" "${out#web/}/preview-lumas.txt"
}

# The brightest luma (ffmpeg signalstats YMAX) of the frame the preview opens
# on: the mp4's frame at $3 seconds, the one the preview encode seeks to (an
# animated WebP is not something this ffmpeg decodes). Empty if unmeasured,
# which the budget gate fails.
opening_ymax() {
  local out=$1 id=$2 start=$3 y
  ffmpeg_in "$out" "$FFMPEG_IMG" -hide_banner -loglevel error -ss "$start" -i "/o/$id.mp4" -frames:v 1 \
    -vf "signalstats,metadata=mode=print:key=lavfi.signalstats.YMAX:file=/o/preview-opening.txt" -f null - || return 1
  y=$(sed -n 's/^lavfi\.signalstats\.YMAX=//p' "$out/preview-opening.txt")
  rm -- "$out/preview-opening.txt"
  echo "${y:-NaN}"
}

# The budget gate on out dir $1's mp4 ($2) with its duration $3 and preview
# opening luma $4; any further arguments are docker run flags (the lowered
# limits the selftest passes).
budget_one() {
  local out=$1 id=$2 seconds=$3 ymax=$4
  shift 4
  lab_run -v "$ROOT:/w" -w /w/web --user "$(id -u):$(id -g)" -e HOME=/tmp "$@" \
    "$LAB_PWIMG" node e2e/walkthrough.mjs budget "${out#web/}/$id.mp4" "$seconds" "$ymax"
}
# WALK_KIND=story (story.sh) records under a story's budget (#3360).
WT_ENV=()
[ "${WALK_KIND:-}" != story ] || WT_ENV=(-e OG_WALKTHROUGH_KIND=story)

# Reset before the lab comes up, so a lab that never comes up leaves no
# previous run's list behind.
if [ "$mode" = record ]; then
  mkdir -p "$OUT"
  : >"$OUT/failed.txt"
  [ ! -e "$OUT/stack-up" ] || rm -- "$OUT/stack-up"
  [ ! -e "$OUT/infra" ] || rm -- "$OUT/infra"
fi

lab_init ogwalk
# A walkthrough whose lab runs the identity provider (lab: [sso], #2362) has
# the lab run it, with single sign-on configured against it; the others are
# recorded on a lab without one.
lab_flags=()
if [ "$mode" = record ] && grep -qE '^lab:.*\bsso\b' "${files[@]}"; then lab_flags+=(--sso); fi
if [ "$mode" = record ]; then LAB_UP_LOG="$OUT/lab-up.log"; fi
lab_up ${lab_flags[@]+"${lab_flags[@]}"} || {
  [ "$mode" != record ] || lab_note_infra "$OUT/infra" "$OUT/lab-up.log"
  exit 1
}
[ "$mode" != record ] || : >"$OUT/stack-up"

if [ "$mode" = record ]; then
  failed=()
  for f in "${files[@]}"; do
    id=$(basename "$f" .yaml)
    mkdir -p "$OUT/$id"
    walkthrough_one "$f" "$OUT/$id" || { failed+=("$id"); echo "$id" >>"$OUT/failed.txt"; }
    lab_assert_intact
  done
  echo
  for f in "${files[@]}"; do
    id=$(basename "$f" .yaml)
    # Only the ones that passed: a failed walkthrough's leftovers are not output.
    [[ " ${failed[*]} " == *" $id "* ]] ||
      printf '  %s\n' "$OUT/$id/$id.mp4 ($(du -h "$OUT/$id/$id.mp4" | cut -f1)), preview.webp ($(du -h "$OUT/$id/preview.webp" | cut -f1))"
  done
  if [ "${#failed[@]}" -gt 0 ]; then
    echo "walkthroughs FAILED: ${failed[*]}" >&2
    exit 1
  fi
  echo "walkthroughs: ${#files[@]} recorded under $OUT"
  exit 0
fi

# ---- selftest ----------------------------------------------------------------
# Asserts on what the recorder prints and leaves behind, never on internals.
fail() {
  echo "walkthroughs selftest FAILED: $*" >&2
  exit 1
}
ST=$OUT/_selftest
FIX=$DIR/fixtures

# 1. A broken step: the run fails, naming the walkthrough, step 2, its kind and
#    what it waited for; step 1's still is kept, and the failing frame with it.
mkdir -p "$ST/broken-wait"
log=$(walkthrough_one "$FIX/broken-wait.yaml" "$ST/broken-wait" 2>&1) && fail "the broken walkthrough passed"
echo "$log" | sed 's/^/  | /'
want='walkthrough broken-wait: step 2 (wait) failed at visible: waited 2s for text "This text is never on the page" to be visible'
grep -qF "$want" <<<"$log" || fail "the failure did not say: $want"
[ -f "$ST/broken-wait/step-01.png" ] || fail "the still from step 1 was not kept"
[ -f "$ST/broken-wait/step-02-failed.png" ] || fail "the failing frame was not kept"
[ ! -f "$ST/broken-wait/poster.png" ] || fail "a failed run wrote a poster"
echo "ok: a broken step fails naming its step and wait, keeping the partial stills"

# 2. Over budget: a small walkthrough (it also types, at the recorded pace), checked against limits lowered below
#    what it measures, fails naming the duration, the size and the preview.
mkdir -p "$ST/tiny"
WT_ENV=(-e OG_WALKTHROUGH_MAX_SECONDS=1 -e OG_WALKTHROUGH_MAX_BYTES=1000 -e OG_WALKTHROUGH_MAX_PREVIEW_BYTES=1000)
log=$(walkthrough_one "$FIX/tiny.yaml" "$ST/tiny" 2>&1) && fail "the over-budget walkthrough passed"
echo "$log" | sed 's/^/  | /'
grep -qF 'walkthrough tiny: over budget: duration' <<<"$log" || fail "the duration overrun was not named"
grep -qF 'walkthrough tiny: over budget: size' <<<"$log" || fail "the size overrun was not named"
grep -qF 'walkthrough tiny: over budget: preview' <<<"$log" || fail "the preview overrun was not named"
[ -s "$ST/tiny/preview.webp" ] || fail "no preview.webp was encoded beside the mp4"
grep -qF '"budget"' "$ST/tiny/walkthrough.json" && fail "an over-budget recording's manifest carries the budget mark"
echo "ok: an over-budget walkthrough fails naming which limit"

# 3. Within the real budget the same recording passes, and its manifest names
#    the preview.
WT_ENV=()
seconds=$(ffmpeg_in "$ST/tiny" --entrypoint ffprobe "$FFMPEG_IMG" -v error \
  -show_entries format=duration -of default=noprint_wrappers=1:nokey=1 /o/tiny.mp4)
start=$(preview_start "$ST/tiny" tiny) || fail "the tiny walkthrough's title card was not found painted in its recording"
ymax=$(opening_ymax "$ST/tiny" tiny "$start")
budget_one "$ST/tiny" tiny "$seconds" "$ymax" || fail "the tiny walkthrough failed the real budget"
grep -qF '"budget"' "$ST/tiny/walkthrough.json" || fail "a recording that passed the budget has no budget mark in its manifest"
grep -qF '"preview": "preview.webp"' "$ST/tiny/walkthrough.json" || fail "a recording that passed the budget does not name its preview"
echo "ok: only a recording within budget carries the budget mark (preview opens at ${start}s, luma ${ymax})"

# 4. The mp4 within its budget is not enough: a preview over its own limit
#    fails the same recording, naming the preview's limit, and takes back the
#    mark and the preview's name the pass above wrote.
log=$(budget_one "$ST/tiny" tiny "$seconds" "$ymax" -e OG_WALKTHROUGH_MAX_PREVIEW_BYTES=1000 2>&1) && fail "an over-budget preview passed"
echo "$log" | sed 's/^/  | /'
grep -qF 'walkthrough tiny: over budget: preview' <<<"$log" || fail "the preview overrun was not named"
grep -qF 'the limit is under 1000 bytes' <<<"$log" || fail "the preview overrun did not name its limit"
grep -qF 'over budget: duration' <<<"$log" && fail "the mp4 was blamed for the preview"
grep -qF '"budget"' "$ST/tiny/walkthrough.json" && fail "a recording whose preview is over budget kept the budget mark"
grep -qF '"preview"' "$ST/tiny/walkthrough.json" && fail "a recording whose preview is over budget kept the preview's name"
echo "ok: an over-budget preview fails naming its limit, and the mark needs both"

# 5. A preview opening on a blank frame (the luma a blank lead-in measures)
#    fails the final assertion, naming it, and the mark stays off.
log=$(budget_one "$ST/tiny" tiny "$seconds" 26 2>&1) && fail "a preview opening on a blank frame passed"
echo "$log" | sed 's/^/  | /'
grep -qF 'walkthrough tiny: the preview opens on a blank frame' <<<"$log" || fail "the blank opening frame was not named"
grep -qF '"budget"' "$ST/tiny/walkthrough.json" && fail "a preview opening on a blank frame got the budget mark"
echo "ok: a preview that opens on a blank frame fails"

# 6. A recording whose title card never paints (a black video) has no frame to
#    open the preview on: the scan fails, naming the window it looked in and the
#    brightest luma it found, and no start is chosen.
mkdir -p "$ST/blank"
ffmpeg_in "$ST/blank" "$FFMPEG_IMG" -hide_banner -loglevel error -y -f lavfi -i "color=c=black:s=320x200:r=25:d=5" \
  -c:v libx264 -pix_fmt yuv420p /o/blank.mp4 || fail "could not make the blank recording"
echo 0.5 >"$ST/blank/card-painted.txt"
log=$(preview_start "$ST/blank" blank 2>&1) && fail "a recording whose card never painted chose a preview start"
echo "$log" | sed 's/^/  | /'
grep -qF 'walkthrough blank: the title card never painted between 0.50s and 2.70s' <<<"$log" || fail "the scan window was not named"
grep -qF 'brightest luma 16' <<<"$log" || fail "the brightest luma was not named"
echo "ok: a recording whose card never paints fails naming the window and its brightest luma"
lab_assert_intact
echo "walkthroughs selftest: passed"
