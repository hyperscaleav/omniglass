# Read events and logs over a time range
#
# A detail page reads one time range on every tab (#2750), so the events and logs reads take --since
# and --until like the alarms and health reads do, and read the last 24 hours when given neither. The
# Curie room's touch panel takes a push that lands as an event and a diagnostics line as a log line;
# they are read back over the last hour, over a range that ended before them, and over the system, and a
# range that ends before it starts is refused.

Type "# The Curie room's touch panel, by its name"
Enter
Wait
Type `panel='hq-mr65-2-touch-control-1'`
Enter
Wait
Hide
Type `demo_until 120 'omniglass component reachability list "$panel" | jq -e ".endpoints[] | select(.endpoint == \"tcp\") | .session.state == \"up\""'`
Enter
Wait@150s
Type "clear"
Enter
Wait
Show

Type "# The panel switches input and logs a warning"
Enter
Wait
Type `omniglass component simulation fire "$panel" --surface nvp --command "SET INPUT hdmi3" | jq -r .body`
Enter
Wait
Type `omniglass component simulation fire "$panel" --surface http-api --method POST --path /api/diagnostics/log --body '{"line":"WARN demo backlight driver reset"}' | jq -c .status`
Enter
Wait
Hide
Type `demo_until 15 'omniglass component event list "$panel" | jq -e "[.events[] | select(.key == \"input-changed\")] | length > 0"'`
Enter
Wait@30s
Type `demo_until 15 'omniglass component log list "$panel" | jq -e "[.logs[] | select(.severity == \"warning\")] | length > 0"'`
Enter
Wait@30s
Show

Type "# With no range, the last 24 hours: both are there"
Enter
Wait
Type `omniglass component event list "$panel" | jq -c '[.events[] | .key] | unique'`
Enter
Wait
Type "# Over the last hour, the same"
Enter
Wait
Type `omniglass component log list "$panel" --since "$(date -u -d '1 hour ago' +%FT%TZ)" | jq -c '[.logs[] | select(.severity == "warning") | .message]'`
Enter
Wait
Type "# A range that ended an hour ago holds none of it"
Enter
Wait
Type `omniglass component event list "$panel" --since "$(date -u -d '2 hours ago' +%FT%TZ)" --until "$(date -u -d '1 hour ago' +%FT%TZ)" | jq -c '[.events[].key]'`
Enter
Wait
Type `omniglass component log list "$panel" --since "$(date -u -d '2 hours ago' +%FT%TZ)" --until "$(date -u -d '1 hour ago' +%FT%TZ)" | jq -c '[.logs[].message]'`
Enter
Wait
Type "# The system's read takes the same range, each row naming its owner"
Enter
Wait
Type `omniglass system event list hq-mr65-2 --since "$(date -u -d '1 hour ago' +%FT%TZ)" | jq -c '[.events[] | select(.key == "input-changed") | {owner, key}][0]'`
Enter
Wait
Type "# A range that ends before it starts is refused"
Enter
Wait
Type `omniglass component event list "$panel" --since "$(date -u +%FT%TZ)" --until "$(date -u -d '1 hour ago' +%FT%TZ)" 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
