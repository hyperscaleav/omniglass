#!/usr/bin/env bash
# Runs before the script, off camera, with the lab's address and token set.
set -euo pipefail
omniglass system list >/dev/null
echo "prep ran" > /out/prepped.txt
