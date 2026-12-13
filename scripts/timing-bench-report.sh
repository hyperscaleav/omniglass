#!/usr/bin/env bash
# What the nightly timing-bench workflow says about a run (#3493).
#
#   timing-bench-report.sh summary <log>
#       markdown for the job summary: each bench's result, then the log.
#   timing-bench-report.sh issue <run url> <commit> <result>
#       open the failure issue, or comment on it while it is open. Needs gh,
#       with GH_TOKEN and GH_REPO set.
set -euo pipefail

title='ci: nightly timing benches failed'

case "${1:-}" in
  summary)
    log=${2:?log file}
    printf '## Timing benches\n\n'
    if [ ! -s "$log" ]; then
      printf 'There is no log: the run stopped before the benches started.\n'
      exit 0
    fi
    printf '```\n'
    grep -E '^(--- (PASS|FAIL|SKIP)|ok |FAIL|panic:)' "$log" || printf 'No bench reported a result.\n'
    printf '```\n\n<details><summary>Log</summary>\n\n````\n'
    # A step summary holds 1 MiB; the figures and failures are at the end of
    # each test, so keep the tail.
    tail -c 500000 "$log"
    printf '\n````\n\n</details>\n'
    ;;
  issue)
    url=${2:?run url} commit=${3:?commit} result=${4:?result}
    note="The run on ${commit} ended in ${result}: ${url}"
    number=$(gh issue list --state open --search "\"${title}\" in:title" --json number,title |
      jq -r --arg t "$title" 'map(select(.title == $t)) | .[0].number // empty')
    if [ -n "$number" ]; then
      gh issue comment "$number" --body "$note"
    else
      gh issue create --title "$title" --label area:ci --body "${note}

The timing benches (\`make test-timing\`) run nightly and block no merge. Read the job summary for which bench failed. A slow runner and a real slowdown look alike, so compare with the nights before. Later failures comment here; close this once a night passes."
    fi
    ;;
  *)
    echo "usage: timing-bench-report.sh summary <log> | issue <run url> <commit> <result>" >&2
    exit 2
    ;;
esac
