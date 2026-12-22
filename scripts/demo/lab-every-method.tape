# Every collection method runs healthy in the lab
#
# The lab runs every way omniglass collects, each healthy on a component that is no planted fault,
# on both tiers: its built-in data (it reads up, or a pushed endpoint has been heard) and the values
# its driver reads from the device. The headquarters conference room holds the methods the rest of
# the fleet does not use; the simulated meeting service is subscribed to its webhook endpoint from
# the start; and a simulated booking service, a component nothing polls, pushes a record of each of
# its systems' bookings through the API, as a user that may push as it and do nothing else (#1370, #3633).

Type "# The headquarters conference room's extra endpoints: the methods the rest of the fleet never attaches"
Enter
Wait
Type `omniglass endpoint list | jq -c '.endpoints[] | select(.component_id != null and (.label // "" | test("^(Display web admin|Panel web|Panel shell|Panel Telnet|Panel ping)$"))) | {component, transport, driver, label}'`
Enter
Wait
Type `panel='hq-divisible-conference-1-touch-control-1'`
Enter
Wait
Type "# Each reads up: built in, whatever its driver"
Enter
Wait
Type `omniglass component reachability list "$panel" | jq -c '.endpoints[] | select(.label != null) | {label, transport, reachability: .reachability.value}'`
Enter
Wait
Type "# And each driver's own values land, under the endpoint they came through"
Enter
Wait
Type `bar='hq-divisible-conference-1-video-bar-1'`
Enter
Wait
Type `omniglass component metric list "$bar" | jq -c '.metrics[] | select(.metric_type_name == "volume") | {metric: .metric_type_name, endpoints: [.observers[].source] | sort}'`
Enter
Wait
Type `omniglass component property sample list "$panel" model-number | jq -c '[.samples[] | .source] | unique'`
Enter
Wait

Type "# The meeting service was subscribed to its webhook endpoint when the lab came up, and has posted"
Enter
Wait
Type `ucc='hq-meeting-1'`
Enter
Wait
Hide
Type `demo_until 150 'omniglass component reachability list "$ucc" | jq -e ".endpoints[] | select(.transport == \"webhook\") | .last_seen != null"'`
Enter
Wait@160s
Type "clear"
Enter
Wait
Show
Type `omniglass component reachability list "$ucc" | jq -c '.endpoints[] | select(.transport == "webhook") | {label, transport, heard: (.last_seen != null)}'`
Enter
Wait

Type "# A booking service pushes a record of each headquarters system's bookings through POST /telemetry:push"
Enter
Wait
Type `omniglass user list | jq -c '.users[] | select(.machine.name == "hq-booking-1") | {service: .machine.name, grants: [.grants[] | {role, scope_kind, scope_op}]}'`
Enter
Wait
Type `sys='hq-divisible-conference-1'`
Enter
Wait
Hide
Type `demo_until 90 'omniglass system metric list "$sys" | jq -e "[.metrics[] | select(.metric_type_name == \"booking-count\" and .is_sampled)] | length == 1"'`
Enter
Wait@100s
Type "clear"
Enter
Wait
Show
Type `omniglass system metric list "$sys" | jq -c '.metrics[] | select(.metric_type_name == "booking-count") | {metric: .metric_type_name, sampled: .is_sampled}'`
Enter
Wait
Type `omniglass system property list "$sys" | jq -c '.properties[] | select(.property_type_name == "booking-state") | {property: .property_type_name, value: .reconciliation.is}'`
Enter
Wait
