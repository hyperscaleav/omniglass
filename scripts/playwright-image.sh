#!/usr/bin/env bash
# playwright-image.sh [pnpm-lock.yaml]: the Playwright Docker image that matches
# the @playwright/test version the web package resolves (#3828). A library and
# its browser come together: the image carries the browser build the library
# looks for, so the tag follows the lockfile and is never written by hand.
set -euo pipefail
lock=${1:-"$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/web/pnpm-lock.yaml"}
version=$(awk '
  /^ +.@playwright\/test.:$/ { want = 1; next }
  want && /^ +version: / { sub(/^ +version: /, ""); sub(/\(.*/, ""); print; exit }
  want && /^ +.[^ ]+.:$/ { want = 0 }
' "$lock")
[ -n "$version" ] || { printf 'playwright-image: %s resolves no @playwright/test\n' "$lock" >&2; exit 1; }
printf 'mcr.microsoft.com/playwright:v%s-jammy\n' "$version"
