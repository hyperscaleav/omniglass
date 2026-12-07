# A component that moves product is judged by the rules it moves across
#
# An event rule watches for an endpoint that reads down, bound to a product classified as a display.
# The Curie room's video bar is unplugged, so its reachability reads down and stays down: an input
# that reports only on change sends nothing more. Moving the bar onto that product brings it under the
# rule, which judges its latest reading in the same write and raises at once; moving it back to its
# own product takes it out of the rule, and the alarm clears (#941, #1920, #3224).

Hide
Type `demo_hush 'bar=hq-mr65-2-video-bar-1; own=$(omniglass component get "$bar" | jq -r .product)'`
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

Type "# A rule in the catalog: it raises a high alarm when an endpoint reads down"
Enter
Wait
Type `omniglass event-rule create --name displays-unreachable --sample-key endpoint-reachable --fire-criteria '{"expr":"value == \"down\""}' --fire-event-type rule-fired --severity high | jq -c '{name, severity}'`
Enter
Wait
Type "# A product classified as a display, on the bar's own driver, and the rule bound to it"
Enter
Wait
Type `drv=$(omniglass product get "$own" | jq -r .driver)`
Enter
Wait
Type `omniglass product create --name curie-bar-as-display --label 'Curie bar as a display' --kind device --component-type display --driver-id "$drv" | jq -c '{name, component_type}'`
Enter
Wait
Type `omniglass event-rule binding create displays-unreachable --product curie-bar-as-display | jq -c '{rule, point}'`
Enter
Wait
Type "# The Curie room's bar is unplugged and reads down, but its product is not bound: the rule does not watch it"
Enter
Wait
Type `omniglass component property sample list "$bar" endpoint-reachable --limit 1 | jq -c '.samples[0] | {instance, value}'`
Enter
Wait
Type `omniglass component alarm list "$bar" | jq -c '[.alarms[] | select(.raised_by_rule == "displays-unreachable")] | length'`
Enter
Wait
Type "# Move the bar onto the bound product"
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
Type "# Move the bar back to its own product: it leaves the rule, and the alarm clears"
Enter
Wait
Type `omniglass component update "$bar" --product "$own" | jq -c '{name, product}'`
Enter
Wait
Type `omniglass component alarm list "$bar" | jq -c '[.alarms[] | select(.raised_by_rule == "displays-unreachable" and .cleared_at == null)] | length'`
Enter
Wait
