# Every value says when it was last observed
#
# A property is stored only when it changes, so its own time is when it last changed. Each value read
# now carries observed_at (#3091): for a property, when its series last delivered the value, which
# advances on every poll while the value stands still; for a metric, its newest sample's time; for a
# probe's reading, the last probe run that delivered it.

Type "# The conference room's PDU reads each outlet's state over SNMP"
Enter
Wait
Type `p=hq-divisible-conference-1-power-1`
Enter
Wait
Hide
Type `demo_until 150 'omniglass component property list "$p" | jq -e ".properties[] | select(.property_type_name == \"outlet-state\") | .observed_at"'`
Enter
Wait@180s
Type "clear"
Enter
Wait
Show
Type "# The outlet state as it stands, and when a poll last delivered it"
Enter
Wait
Type `omniglass component property list "$p" | jq -c '.properties[] | select(.property_type_name == "outlet-state") | {is: .reconciliation.is, observed_at}'`
Enter
Wait
Type "# Its last stored row: when the value last changed"
Enter
Wait
Type `omniglass component property sample list "$p" outlet-state | jq -c '[.samples[] | select(.provenance == "observed")] | max_by(.ts) | {instance, value, ts}'`
Enter
Wait

Type "# A few polls later the value has not changed, so no row was written, yet observed_at moved on"
Enter
Wait
Type `sleep 15`
Enter
Wait@20s
Type `omniglass component property list "$p" | jq -c '.properties[] | select(.property_type_name == "outlet-state") | {is: .reconciliation.is, observed_at}'`
Enter
Wait
Type `omniglass component property sample list "$p" outlet-state | jq -c '[.samples[] | select(.provenance == "observed")] | max_by(.ts) | {instance, value, ts}'`
Enter
Wait

Type "# A metric keeps every reading, so its observed_at is its newest sample's time"
Enter
Wait
Type `omniglass component metric list "$p" | jq -c '[.metrics[] | select(.is_sampled)][0] | {metric_type_name, value, observed_at}'`
Enter
Wait

Type "# A probe's reading changed long ago; the probe read it moments ago"
Enter
Wait
Type `omniglass component reachability list "$p" | jq -c '.endpoints[0] | {endpoint, reachability: (.reachability | {value, ts, observed_at})}'`
Enter
Wait
