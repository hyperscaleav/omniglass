# A calc rule reads the default window through the variable cascade
#
# A fold input may name window default (#3172, epic #3103): each computation resolves the calc-window
# variable for the rule's owner through the variable cascade (component, its primary system, its
# location, the platform; last_30d with none bound), and the state records the span it resolved to. A
# calc-window that is not a window is refused at the variable write, and every write of one re-marks
# the rules reading the default.

Type "# One default window for the platform: this week, in Denver"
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
Type `omniglass variable create --name calc-window --owner-kind platform --value-type json --value '{"window":"week","zone":"America/Denver"}' | jq -c '{name, owner_kind, value}'`
Enter
Wait

Type "# A default that is not a window is refused at the variable write"
Enter
Wait
Type `omniglass variable update calc-window --value '{"window":"fortnight"}' 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r '.detail' || true`
Enter
Wait

Type "# A rule whose input names window default"
Enter
Wait
Type `omniglass metric-type create --name amp-on-default --data-type float | jq -c '{name}'`
Enter
Wait
Type `omniglass calc-rule create --name amp-on-default --inputs '[{"alias":"on","key":"outlet-state","instance":"3","window":"default","fold":"time_in_state(\"on\")"}]' --reduce '{"expr":"on * 100"}' --output-key amp-on-default | jq -c '.inputs[] | {alias, key, window, fold}'`
Enter
Wait
Type "# It computes where it is bound"
Enter
Wait
Type `omniglass calc-rule binding create amp-on-default --component "$p" | jq -c '{rule, address}'`
Enter
Wait
Hide
Type `demo_until 30 'omniglass calc-rule state list amp-on-default | jq -e ".owners[0].window_start != null"'`
Enter
Wait@40s
Type "clear"
Enter
Wait
Show
Type "# It reads the platform's week: the span starts on Monday, Denver midnight"
Enter
Wait
Type `omniglass calc-rule state list amp-on-default | jq -c '.owners[] | {owner, value, window_start, window_end}'`
Enter
Wait

Hide
Type `we=$(omniglass calc-rule state list amp-on-default | jq -r '.owners[0] | "\(.window_start) \(.window_end)"')`
Enter
Wait
Show
Type "# The PDU shadows the platform with its own default: today"
Enter
Wait
Type `omniglass variable create --name calc-window --owner-kind component --owner "$p" --value-type json --value '{"window":"day","zone":"America/Denver"}' | jq -c '{name, owner_kind, owner, value}'`
Enter
Wait
Hide
Type `demo_until 30 'omniglass calc-rule state list amp-on-default | jq -e --arg we "$we" ".owners[0] | \"\\(.window_start) \\(.window_end)\" != \$we"'`
Enter
Wait@40s
Type "clear"
Enter
Wait
Show
Type "# The write re-marked the rule: its next computation reads the day"
Enter
Wait
Type `omniglass calc-rule state list amp-on-default | jq -c '.owners[] | {owner, value, window_start, window_end}'`
Enter
Wait
