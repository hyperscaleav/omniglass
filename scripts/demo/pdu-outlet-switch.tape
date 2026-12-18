# An operator switches a PDU outlet, and switching it off holds what it powers
#
# The rack's Ferrite PDU 4C gains a driver for its http control face, and with it one command type,
# set-outlet (#2891, which replaced outlet-off and outlet-on), naming the outlet and the state; it is a power
# command whose state off is disruptive, its outlet parameter the power marker.
# Switching an outlet off closes the gate of every endpoint of the component that outlet feeds, so the
# outpost holds its polls instead of reading the cut as failures, while the PDU itself and what its other
# outlets feed stay open. The simulated outlet really powers the amplifier (#2915), so the amplifier goes dark with
# the cut. The outlet reads off over SNMP (outlet-state at instance 3, #2891), and switching it back on, the
# amplifier's first up result after its boot reopens the gate (#1653).

Type "# set-outlet holds what the outlet feeds when its state is off, and its outlet parameter is the power marker"
Enter
Wait
Type `omniglass command-type get set-outlet | jq -c '{name, disruptive, disruptive_when, quiet_seconds, hold_seconds, power_outlet_param}'`
Enter
Wait
Type `omniglass command-type get set-outlet | jq -c '{instance_param, value_param, target_property_type, params: .params_schema.properties}'`
Enter
Wait

Type "# The conference room's PDU, and what each of its outlets feeds"
Enter
Wait
Type `d=hq-divisible-conference-1; p=$d-power-1; a=$d-amplifier-1`
Enter
Wait
Type `omniglass component relationship list "$p" | jq -c --arg p "$p" '.relationships[] | select(.upstream == $p) | {downstream, type, outlet: .upstream_instance, state: (.upstream_state // "not reported yet")}'`
Enter
Wait

Hide
Type `demo_until 150 'omniglass component property sample list "$p" outlet-state | jq -e "[.samples[] | select(.instance == \"3\" and .provenance == \"observed\")][0].value == \"on\""'`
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
Type `omniglass component command issue "$p" --command-type set-outlet --params '{"state": "off"}' 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r '"\(.status) \(.detail)"' || true`
Enter
Wait
Type `omniglass component command issue "$p" --command-type set-outlet --params '{"outlet": 5, "state": "off"}' 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r '"\(.status) \(.detail)"' || true`
Enter
Wait

Type "# Switch off outlet 3, the amplifier's"
Enter
Wait
Type `omniglass component command issue "$p" --command-type set-outlet --params '{"outlet": 3, "state": "off"}' | jq -c '{command_type, params, instance, status}'`
Enter
Wait
Hide
Type `demo_until 60 'omniglass component reachability list "$a" | jq -e "[.endpoints[] | .gate_reasons // [] | .[] | .kind] | index(\"disrupted\")"'`
Enter
Wait@90s
Show

Type "# Only what outlet 3 feeds is held: not the PDU, not the video bar on outlet 1"
Enter
Wait
Type `for c in amplifier-1 power-1 video-bar-1; do omniglass component reachability list "$d-$c" | jq -c --arg c "$c" '.endpoints[] | {component: $c, endpoint, gate_reasons: [(.gate_reasons // [])[] | .kind]}'; done`
Enter
Wait
Type "# A run now is held, nothing is sent, and the 409 names the set-outlet"
Enter
Wait
Type `omniglass endpoint poll run "$a/snmp" status 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r '"\(.status) \(.detail)"' || true`
Enter
Wait

Hide
Type `demo_until 150 'omniglass component property sample list "$p" outlet-state | jq -e "[.samples[] | select(.instance == \"3\" and .provenance == \"observed\")][0].value == \"off\""'`
Enter
Wait@180s
Type `demo_until 150 'omniglass component reachability list "$a" | jq -e "[.endpoints[] | .gate_reasons // [] | .[] | .kind] | index(\"unreachable\")"'`
Enter
Wait@180s
Type "clear"
Enter
Wait
Show

Type "# The PDU reads outlet 3 off over SNMP, one outlet-state instance per outlet"
Enter
Wait
Type `omniglass component property sample list "$p" outlet-state | jq -c '[.samples[] | select(.provenance == "observed")] | group_by(.instance)[] | {outlet: .[0].instance, is: (max_by(.ts) | .value)}'`
Enter
Wait
Type "# Past the quiet the amplifier is still dark: its probe reads it down, and a down result releases nothing"
Enter
Wait
Type `omniglass component reachability list "$a" | jq -c '.endpoints[] | {endpoint, gate_reasons: [(.gate_reasons // [])[] | .kind]}'`
Enter
Wait

Type "# Switch outlet 3 back on; the amplifier boots and its first up result reopens its gate"
Enter
Wait
Type `omniglass component command issue "$p" --command-type set-outlet --params '{"outlet": 3, "state": "on"}' | jq -c '{command_type, params, instance, status}'`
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
