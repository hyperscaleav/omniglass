# A component that changes type is judged by the rules it moves across
#
# An event rule watches the display types for an endpoint that reads down. The Curie room's video bar
# is unplugged, so its reachability reads down and stays down: an input that reports only on change
# sends nothing more. Moving the bar to a product classified as a display brings it under the rule,
# which judges its latest reading in the same write and raises at once; reclassifying that product
# back to a video bar takes every component on it out of the rule, and the alarm clears (#941, #1920).

Hide
Type `demo_hush 'bar=hq-mr65-2-video-bar-1'`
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

Type "# A rule on the display types: it raises a high alarm when an endpoint reads down"
Enter
Wait
Type `omniglass event-rule create --name displays-unreachable --sample-key endpoint-reachable --selector '{"component_types":["display"]}' --fire-criteria '{"expr":"value == \"down\""}' --fire-event-type rule-fired --severity high | jq -c '{name, selector}'`
Enter
Wait
Type "# The Curie room's bar is unplugged and reads down, but it is a video bar: the rule does not watch it"
Enter
Wait
Type `omniglass component property sample list "$bar" endpoint-reachable --limit 1 | jq -c '.samples[0] | {instance, value}'`
Enter
Wait
Type `omniglass component alarm list "$bar" | jq -c '[.alarms[] | select(.raised_by_rule == "displays-unreachable")] | length'`
Enter
Wait
Type "# Move the bar to a product classified as a display, on the bar's own driver"
Enter
Wait
Type `drv=$(omniglass product get "$(omniglass component get "$bar" | jq -r .product)" | jq -r .driver)`
Enter
Wait
Type `omniglass product create --name curie-bar-as-display --label 'Curie bar as a display' --kind device --component-type display --driver-id "$drv" | jq -c '{name, component_type}'`
Enter
Wait
Type `bar=$(omniglass component update "$bar" --product curie-bar-as-display | jq -r .name)`
Enter
Wait
Type "# No new reading arrived: the rule judged the bar's latest one the moment the bar came under it"
Enter
Wait
Type `omniglass component alarm list "$bar" | jq -c '[.alarms[] | select(.raised_by_rule == "displays-unreachable") | {raised_by_rule, severity}]'`
Enter
Wait
Type "# Reclassify the product itself as a video bar: every component on it leaves the rule, and the alarm clears"
Enter
Wait
Type `omniglass product update curie-bar-as-display --component-type video-bar | jq -c '{name, component_type}'`
Enter
Wait
Type `omniglass component alarm list "$bar" | jq -c '[.alarms[] | select(.raised_by_rule == "displays-unreachable")] | length'`
Enter
Wait
