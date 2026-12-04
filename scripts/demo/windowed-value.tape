# Read a value this period against the last
#
# A windowed value reads period over period (#3173): one read of a key on a component or a system
# answers its value as of the end of a standard window's current span (or now) and of the span before,
# and their change, computed from the recorded series with no second rule. A panel's audio level was
# recorded a week and a day ago and again just now; the read says this week against last, and the same
# key by calendar day in a zone. A key the calc rules write answers from its own series, a window past
# what its samples are kept is refused naming the limit, and one with nothing recorded before the
# previous span's end has no previous and no change rather than an invented one.

Type "# A panel of this demo's own to record for"
Enter
Wait
Type `omniglass component create --name window-demo-panel --product generic-device --location regional-01.regional-01-main | jq -c '{name}'`
Enter
Wait
Type `c='regional-01.regional-01-main.$comp.window-demo-panel'`
Enter
Wait

Type "# Its audio level was -30 eight days ago and is -21 now"
Enter
Wait
Type `omniglass telemetry push --owner "{\"kind\":\"component\",\"ref\":\"$c\"}" --metrics "[{\"name\":\"audio-level\",\"value\":-30,\"ts\":\"$(date -u -d '8 days ago' +%FT%TZ)\"},{\"name\":\"audio-level\",\"value\":-21}]" | jq -c .accepted`
Enter
Wait

Type "# This week against last week: current, previous and their change"
Enter
Wait
Type `omniglass view windowed-value list --kind component --ref "$c" --key audio-level --window last_7d | jq -c '{window, current: .current.value, previous: .previous.value, change}'`
Enter
Wait
Type "# Each side is a recorded sample, with the instant it was recorded, and the spans are exact"
Enter
Wait
Type `omniglass view windowed-value list --kind component --ref "$c" --key audio-level --window last_7d | jq -c '{current_span, previous_span, current, previous}'`
Enter
Wait

Type "# A calendar window resolves in a zone: today against yesterday in Denver"
Enter
Wait
Type `omniglass view windowed-value list --kind component --ref "$c" --key audio-level --window day --zone America/Denver | jq -c '{window, zone, current_span, current: .current.value, previous: .previous.value}'`
Enter
Wait

Type "# A key the calc rules write: the huddle room's occupancy has nothing before last week, so no previous"
Enter
Wait
Type `omniglass view windowed-value list --kind system --ref hq-huddle-room-1 --key occupancy-count --window last_7d | jq -c '{current: .current.value, previous, change, covered_from}'`
Enter
Wait
Type "# A month reaches past what its samples are kept, and says so"
Enter
Wait
Type `{ omniglass view windowed-value list --kind system --ref hq-huddle-room-1 --key occupancy-count --window month 2>&1 || true; } | sed -n 's/.*"detail": "\(.*\)",/\1/p'`
Enter
Wait
