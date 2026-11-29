# An operator switches a PDU outlet, and switching it off holds what it powers
#
# The rack's Ferrite PDU 4C gains a driver for its http control face, and with it two command types:
# set-outlet (#2891, which replaced outlet-off and outlet-on), naming the outlet and the state; it is a power
# command whose state off is disruptive, its outlet parameter the power marker.
# Switching an outlet off closes the gate of every endpoint of the component that outlet feeds, so the
# outpost holds its polls instead of reading the cut as failures, while the PDU itself and what its other
# outlets feed stay open. The outlet reads off over SNMP (outlet-state at instance 2, #2891), and switching it back on with the device's
# first up verdict reopens the gate (#1653).

Type "# set-outlet holds what the outlet feeds when its state is off, and its outlet parameter is the power marker"
Enter
Wait
Type `omniglass command-type get set-outlet | jq -c '{name, disruptive, disruptive_when, quiet_seconds, hold_seconds, power_outlet_param}'`
Enter
Wait
Type `omniglass command-type get set-outlet | jq -c '{instance_param, value_param, target_property_type, params: .params_schema.properties}'`
Enter
Wait

Type "# The rack's PDU, and what each of its outlets feeds"
Enter
Wait
Type `d='hq.west.level-2.boardroom-a.$comp'; p="$d.power-1"; a="$d.amp-1"`
Enter
Wait
Type `omniglass component dependency list "$p" | jq -c '.dependents[] | {component, kind, outlet}'`
Enter
Wait

Hide
Type `demo_until 150 'omniglass component property sample list "$p" outlet-state | jq -e "[.samples[] | select(.instance == \"2\" and .provenance == \"observed\")][0].value == \"on\""'`
Enter
Wait@180s
Type `demo_until 150 'omniglass endpoint poll run "$a/snmp" status > /dev/null 2>&1'`
Enter
Wait@180s
Type "clear"
Enter
Wait
Show

Type "# An outlet is required and has to exist on a four outlet PDU"
Enter
Wait
Type `omniglass component command issue "$p" --command-type set-outlet --params '{"state": "off"}' 2>/dev/null | jq -r '"\(.status) \(.detail)"' || true`
Enter
Wait
Type `omniglass component command issue "$p" --command-type set-outlet --params '{"outlet": 5, "state": "off"}' 2>/dev/null | jq -r '"\(.status) \(.detail)"' || true`
Enter
Wait

Type "# Switch off outlet 2, the amplifier's"
Enter
Wait
Type `omniglass component command issue "$p" --command-type set-outlet --params '{"outlet": 2, "state": "off"}' | jq -c '{command_type, params, instance, status}'`
Enter
Wait
Type "# The simulator powers nothing, so unplug the amplifier to stand in for the cut"
Enter
Wait
Type `omniglass component impairment set "$a" --unplugged | jq -c '{unplugged}'`
Enter
Wait
Hide
Type `demo_until 60 'omniglass component reachability list "$a" | jq -e "[.endpoints[] | .gate_reasons // [] | .[] | .kind] | index(\"disrupted\")"'`
Enter
Wait@90s
Show

Type "# Only what outlet 2 feeds is held: not the PDU, not the video bar on outlet 1"
Enter
Wait
Type `for c in amp-1 power-1 videobar-1; do omniglass component reachability list "$d.$c" | jq -c --arg c "$c" '.endpoints[] | {component: $c, endpoint, gate_reasons: [(.gate_reasons // [])[] | .kind]}'; done`
Enter
Wait
Type "# A run now is held, nothing is sent, and the 409 names the set-outlet"
Enter
Wait
Type `omniglass endpoint poll run "$a/snmp" status 2>/dev/null | jq -r '"\(.status) \(.detail)"' || true`
Enter
Wait

Hide
Type `demo_until 150 'omniglass component property sample list "$p" outlet-state | jq -e "[.samples[] | select(.instance == \"2\" and .provenance == \"observed\")][0].value == \"off\""'`
Enter
Wait@180s
Type `demo_until 150 'omniglass component reachability list "$a" | jq -e "[.endpoints[] | .gate_reasons // [] | .[] | .kind] | index(\"unreachable\")"'`
Enter
Wait@180s
Type "clear"
Enter
Wait
Show

Type "# The PDU reads outlet 2 off over SNMP, one outlet-state instance per outlet"
Enter
Wait
Type `omniglass component property sample list "$p" outlet-state | jq -c '[.samples[] | select(.provenance == "observed")] | group_by(.instance)[] | {outlet: .[0].instance, is: (max_by(.ts) | .value)}'`
Enter
Wait
Type "# Past the quiet the amplifier is still dark: its probe reads it down, and a down verdict releases nothing"
Enter
Wait
Type `omniglass component reachability list "$a" | jq -c '.endpoints[] | {endpoint, gate_reasons: [(.gate_reasons // [])[] | .kind]}'`
Enter
Wait

Type "# Switch outlet 2 back on; the amplifier's first up verdict reopens its gate"
Enter
Wait
Type `omniglass component command issue "$p" --command-type set-outlet --params '{"outlet": 2, "state": "on"}' | jq -c '{command_type, params, instance, status}'`
Enter
Wait
Type `omniglass component impairment set "$a" | jq -c '{unplugged}'`
Enter
Wait
Hide
Type `demo_until 150 'omniglass component reachability list "$a" | jq -e "[.endpoints[] | .gate_reasons // [] | length] | add == 0"'`
Enter
Wait@180s
Show
Type `omniglass component reachability list "$a" | jq -c '.endpoints[] | {endpoint, gate_reasons}'`
Enter
Wait
Type `omniglass endpoint poll run "$a/snmp" status | jq -c '{stored, poll, samples: [.samples[] | .name]}'`
Enter
Wait
