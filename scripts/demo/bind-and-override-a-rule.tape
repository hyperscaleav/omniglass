# A rule is written once, bound to a product, and overridden on one component
#
# An event rule lives in the catalog and watches nothing until it is bound. Bound to the video bar
# product, it reaches every bar of it: the Curie room's bar is unplugged and reads down, so the rule
# raises at once. A component binding overrides the rule on that bar alone (here, off), and the alarm
# clears; handing the field back to the rule judges the bar again (#3224, #3251, #3252).

Hide
Type `demo_hush 'bar=hq-mr65-2-video-bar-1; prod=$(omniglass component get "$bar" | jq -r .product)'`
Enter
Wait
Type `demo_hush 'omniglass component impairment set "$bar" --unplugged'`
Enter
Wait
Type `demo_until 120 'omniglass component property sample list "$bar" endpoint-reachable --limit 1 | jq -e ".samples[0].value == \"down\""'`
Enter
Wait@150s
Type "clear"
Enter
Wait
Show

Type "# Write the rule once, in the catalog: it raises a high alarm when an endpoint reads down"
Enter
Wait
Type `omniglass event-rule create --name bar-unreachable --sample-key endpoint-reachable --fire-criteria '{"expr":"value == \"down\""}' --fire-event-type rule-fired --severity high | jq -c '{name, severity}'`
Enter
Wait
Type "# It is bound nowhere yet, so it watches nothing"
Enter
Wait
Type `omniglass event-rule binding list bar-unreachable | jq -c '.bindings | length'`
Enter
Wait
Type "# Bind it to the video bar product: every bar of it is judged at once"
Enter
Wait
Type `omniglass event-rule binding create bar-unreachable --product "$prod" | jq -c '{rule, point}'`
Enter
Wait
Type "# The Curie room's bar is unplugged and reads down: the rule raised on it without waiting for a sample"
Enter
Wait
Type `omniglass component alarm list "$bar" | jq -c '[.alarms[] | select(.raised_by_rule == "bar-unreachable" and .cleared_at == null) | {raised_by_rule, severity}]'`
Enter
Wait
Type "# Override the rule on this one bar: off here, while every other bar keeps it"
Enter
Wait
Type `omniglass event-rule binding create bar-unreachable --component "$bar" --enabled=false | jq -c '{address, overrides}'`
Enter
Wait
Type `omniglass component alarm list "$bar" | jq -c '[.alarms[] | select(.raised_by_rule == "bar-unreachable" and .cleared_at == null)] | length'`
Enter
Wait
Type "# Hand the field back to the rule: the bar is judged again, and the alarm returns"
Enter
Wait
Type `omniglass event-rule binding update bar-unreachable "component:$bar" --enabled null | jq -c '{address, overrides}'`
Enter
Wait
Type `omniglass component alarm list "$bar" | jq -c '[.alarms[] | select(.raised_by_rule == "bar-unreachable" and .cleared_at == null) | {raised_by_rule, severity}]'`
Enter
Wait
Type "# Where the rule is bound, and what each binding overrides"
Enter
Wait
Type `omniglass event-rule binding list bar-unreachable | jq -c '.bindings[] | {address, overrides}'`
Enter
Wait
