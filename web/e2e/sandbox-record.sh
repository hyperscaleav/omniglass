#!/usr/bin/env bash
# Play one walkthrough script against a running sandbox (`omniglass lab sandbox
# --ready-file FILE`, #3945) and record it, with a still per step.
#
#   web/e2e/sandbox-record.sh <ready-file> <walkthrough.yaml> <out-dir>
#
# The browser runs on this machine, able to reach the sandbox's console and
# nothing else, and a cli step's command runs inside the container
# (sandbox.mjs). Run it from a checkout you trust: it is this checkout's
# recorder that drives the sandbox, whatever build is in there. Needs node and
# the Playwright Chromium (cd web && pnpm install && pnpm exec playwright install
# chromium).
set -euo pipefail
[ $# -eq 3 ] || { echo "usage: $0 <ready-file> <walkthrough.yaml> <out-dir>" >&2; exit 2; }
set -a
# shellcheck disable=SC1090
. "$1"
set +a
[ -n "${LAB_SANDBOX:-}" ] || { echo "$0: $1 is not a sandbox's ready file" >&2; exit 2; }
script=$(realpath "$2") out=$(realpath -m "$3")
cd "$(dirname "${BASH_SOURCE[0]}")/.."
OG_E2E_BASE=$LAB_HOST_URL OG_TOKEN=$LAB_TOKEN OG_E2E_USER=$LAB_USER OG_E2E_PASSWORD=$LAB_PASSWORD \
  exec node e2e/walkthrough.mjs record "$script" "$out"
