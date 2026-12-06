# A system rule folds the system's own health into its availability
#
# A fold input on a system rule reads the system's own recorded series of its key, not its members'
# (#3171, epic #3103), so a meeting room's availability is a system rule folding the health the rollup
# records on the room: time_in_state("healthy") over today in Denver, the share of the day so far the
# room read healthy. health is foldable on a system rule alone (ADR-3171): a plain input naming it is
# still refused, since an alarm moves it.

Type "# The meeting room's own health, as the rollup records it"
Enter
Wait
Type `s=hq-mr86-1`
Enter
Wait
Type `omniglass system health get "$s" | jq -c '{health, reason}'`
Enter
Wait

Type "# Its availability today (Denver), as a percentage: a system rule folding the room's own health"
Enter
Wait
Type `omniglass metric-type create --name room-availability --data-type float | jq -c '{name}'`
Enter
Wait
Type `omniglass system-calc-rule create --name room-availability --inputs '[{"alias":"avail","key":"health","window":"day","zone":"America/Denver","fold":"time_in_state(\"healthy\")"}]' --reduce '{"expr":"avail * 100"}' --output-key room-availability | jq -c '{name, owner_kind, inputs: [.inputs[] | {alias, key, window, zone, fold}]}'`
Enter
Wait
Type "# It computes where it is bound"
Enter
Wait
Type `omniglass system-calc-rule binding create room-availability --system "$s" | jq -c '{rule, address}'`
Enter
Wait

Type "# health read as a current value is still refused: an alarm moves it"
Enter
Wait
Type `omniglass system-calc-rule create --name room-health-now --inputs '[{"alias":"h","key":"health"}]' --reduce '{"expr":"1.0"}' --output-key room-availability 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r '.errors[0] | "\(.location): \(.message)"' || true`
Enter
Wait

Hide
Type `demo_until 30 'omniglass system-calc-rule state list room-availability | jq -e ".owners[0].value != null"'`
Enter
Wait@40s
Type "clear"
Enter
Wait
Show
Type "# The room's share, the day's span, and the part of it its recorded health covers"
Enter
Wait
Type `omniglass system-calc-rule state list room-availability | jq -c '.owners[] | {owner, value, window_start, window_end, covered_from, covered_through}'`
Enter
Wait
