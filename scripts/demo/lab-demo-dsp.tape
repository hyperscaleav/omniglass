# The conference room's DSP reports its mute and level
#
# The headquarters conference room's DSP is a simulated Polaris DSP 16 on its product's own driver,
# polaris-dsp-snmp, so it reports its program mute and level like every other Polaris DSP 16 in the
# world (#1507; the dev fleet's worked reachability check DSP retired with the one world, #2933).

Type "# The headquarters conference room's DSP"
Enter
Wait
Type `dsp='hq-divisible-conference-1-dsp-1'`
Enter
Wait
Hide
Type `demo_until 120 'omniglass component metric list "$dsp" | jq -e "[.metrics[] | select(.metric_type_name == \"audio-level\")] | length >= 1"'`
Enter
Wait@130s
Type "clear"
Enter
Wait
Show
Type "# The driver its product is on, at its simulated address"
Enter
Wait
Type `id=$(omniglass component get "$dsp" | jq -r .id); omniglass endpoint list | jq -c --arg id "$id" '.endpoints[] | select(.component_id == $id) | {name, transport, driver}'`
Enter
Wait
Type "# The program output, read over SNMP by polaris-dsp-snmp"
Enter
Wait
Type `omniglass component metric list "$dsp" | jq -c '.metrics[] | select(.metric_type_name == "audio-level") | {metric: .metric_type_name, endpoint: .instance, value}'`
Enter
Wait
Type `omniglass component property list "$dsp" | jq -c '.properties[] | select(.property_type_name == "mute") | {property: .property_type_name, is: .reconciliation.is}'`
Enter
Wait
