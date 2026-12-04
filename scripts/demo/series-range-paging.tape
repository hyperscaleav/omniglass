# A metric's raw history pages through every sample in a range
#
# The raw series read takes an explicit from and to, of any age within retention, and a cursor: a
# page that comes back full carries next_cursor, and walking it to its absence returns every sample
# of the range exactly once, newest first. Here the server's own request counts, a busy series with
# many instances per report window, are read five at a time and compared with one wide read of the
# same range (#3111).

Hide
Type `demo_until 150 'omniglass component metric sample list server http-request-count --hours 1 --limit 6 | jq -e ".samples | length >= 6"'`
Enter
Wait@180s
Type "clear"
Enter
Wait
Show

Type "# A range, read five samples a page, newest first: a full page hands back a cursor"
Enter
Wait
Type `to=$(date -u +%FT%TZ); from=$(date -u -d '2 days ago' +%FT%TZ)`
Enter
Wait
Type `omniglass component metric sample list server http-request-count --from $from --to $to --limit 5 | jq -c '{returned: (.samples | length), more: (.next_cursor != null)}'`
Enter
Wait

Type "# Walk the cursor to the start of the range, counting what comes back"
Enter
Wait
Type `c=; n=0; while :; do r=$(omniglass component metric sample list server http-request-count --from $from --to $to --limit 5 ${c:+--cursor $c}); n=$((n + $(jq '.samples | length' <<<"$r"))); c=$(jq -r '.next_cursor // empty' <<<"$r"); [ -z "$c" ] && break; done; echo "paged $n samples"`
Enter
Wait
Type "# One wide read of the same range holds exactly as many"
Enter
Wait
Type `omniglass component metric sample list server http-request-count --from $from --to $to --limit 2000 | jq -c --argjson n $n '{samples: (.samples | length), same_as_paged: ((.samples | length) == $n)}'`
Enter
Wait

Type "# A range older than the old 30 day window is a read, not a refusal"
Enter
Wait
Type `omniglass component metric sample list server http-request-count --from "$(date -u -d '90 days ago' +%FT%TZ)" --to "$(date -u -d '80 days ago' +%FT%TZ)" | jq -c '{samples: (.samples | length)}'`
Enter
Wait

Type "# The hours form and a range are two ways to give one window: refused"
Enter
Wait
Type `omniglass component metric sample list server http-request-count --hours 2 --from $from 2>&1 >/dev/null | sed '/^error:/,$d' | jq -c '{status, detail}' || true`
Enter
Wait
