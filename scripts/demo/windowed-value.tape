# Read a value this month against last month
#
# A windowed value reads period over period (#3173): one read of a key on a component or a system
# answers its value as of the end of a standard window's current span (or now) and of the span before,
# and their change, computed from the recorded series with no second rule. The huddle room's occupancy
# is recorded at the end of last month and again just now; the read says this month against last, the
# same key over a rolling 30 days, and a key with nothing recorded before the previous span's end
# answers no previous and no change rather than an invented one.

Type "# The huddle room's occupancy was 2 at the end of last month and is 5 now"
Enter
Wait
Type `first=$(date -u +%Y-%m-01)`
Enter
Wait
Type `omniglass telemetry push --owner '{"kind":"system","ref":"hq-huddle-room-1"}' --source room-booking-cloud --metrics "[{\"name\":\"occupancy-count\",\"value\":2,\"ts\":\"$(date -u -d "$first -1 hour" +%FT%TZ)\"},{\"name\":\"occupancy-count\",\"value\":5}]" | jq -c .accepted`
Enter
Wait

Type "# This month against last month: current, previous and their change"
Enter
Wait
Type `omniglass view windowed-value list --kind system --ref hq-huddle-room-1 --key occupancy-count --window month | jq -c '{window, zone, current: .current.value, previous: .previous.value, change}'`
Enter
Wait
Type "# Each side is a recorded sample, with the instant it was recorded"
Enter
Wait
Type `omniglass view windowed-value list --kind system --ref hq-huddle-room-1 --key occupancy-count --window month | jq -c '{current_span, previous_span, current, previous}'`
Enter
Wait

Type "# The same key over a rolling 30 days, in a calendar zone for a calendar window"
Enter
Wait
Type `omniglass view windowed-value list --kind system --ref hq-huddle-room-1 --key occupancy-count --window last_30d | jq -c '{window, current: .current.value, previous: .previous.value}'`
Enter
Wait
Type `omniglass view windowed-value list --kind system --ref hq-huddle-room-1 --key occupancy-count --window month --zone America/Denver | jq -c '{window, zone, current_span}'`
Enter
Wait

Type "# A key with nothing recorded before the previous span's end has no previous and no change"
Enter
Wait
Type `omniglass telemetry push --owner '{"kind":"system","ref":"hq-huddle-room-1"}' --source room-booking-cloud --properties '[{"name":"occupancy-state","value":"occupied"}]' | jq -c .accepted`
Enter
Wait
Type `omniglass view windowed-value list --kind system --ref hq-huddle-room-1 --key occupancy-state --window month | jq -c '{current: .current.value, previous, change}'`
Enter
Wait
