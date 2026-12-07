# A calc rule folds an outlet's time on over today
#
# A calc input can fold its key over a standard window on the server (#3168, epic #3103): window, zone and
# fold go together, and the alias binds one number. time_in_state("on") is the share of the window's span
# so far the outlet was on, exact over its transitions and the value carried in. The rule's state carries
# the resolved span and the part recorded data covers, and a window that reaches past what the hourly
# time-in-state rollup keeps (#3169) is refused at write, naming the fold and the limit.

Type "# The conference room's PDU reports each outlet's state, one instance per outlet"
Enter
Wait
Type `p=hq-divisible-conference-1-power-1`
Enter
Wait
Hide
Type `demo_until 150 'omniglass component property sample list "$p" outlet-state | jq -e "[.samples[] | select(.instance == \"3\" and .provenance == \"observed\")] | length > 0"'`
Enter
Wait@180s
Show

Type "# Outlet 3's share of today (Denver) spent on, as a percentage"
Enter
Wait
Type `omniglass metric-type create --name amp-on-today --data-type float | jq -c '{name}'`
Enter
Wait
Type `omniglass calc-rule create --name amp-on-today --inputs '[{"alias":"on","key":"outlet-state","instance":"3","window":"over(day)","zone":"America/Denver","fold":"time_in_state(\"on\")"}]' --reduce '{"expr":"on * 100"}' --output-key amp-on-today | jq -c '.inputs[] | {alias, key, instance, window, zone, fold}'`
Enter
Wait
Type "# It computes where it is bound"
Enter
Wait
Type `omniglass calc-rule binding create amp-on-today --component "$p" | jq -c '{rule, address}'`
Enter
Wait

Type "# A window past what the time-in-state rollup keeps is refused, naming the fold and the limit"
Enter
Wait
Type `omniglass calc-rule create --name amp-on-2y --inputs '[{"alias":"on","key":"outlet-state","instance":"3","window":"previous(year)","fold":"time_in_state(\"on\")"}]' --reduce '{"expr":"on * 100"}' --output-key amp-on-today 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r '.errors[0] | "\(.location): \(.message)"' || true`
Enter
Wait

Hide
Type `demo_until 30 'omniglass calc-rule state list amp-on-today | jq -e ".owners[0].value != null"'`
Enter
Wait@40s
Type "clear"
Enter
Wait
Show
Type "# The share, the day's span, and the part of it the outlet's transitions cover"
Enter
Wait
Type `omniglass calc-rule state list amp-on-today | jq -c '.owners[] | {owner, value, window_start, window_end, covered_from, covered_through}'`
Enter
Wait
