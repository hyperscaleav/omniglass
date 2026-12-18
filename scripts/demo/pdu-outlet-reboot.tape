# Rebooting a PDU outlet darkens what it feeds until each boots, and the command still settles
#
# A simulated PDU's outlet powers what it feeds (#2915). The simulator is handed each component's power
# power relationships, so the conference room's video bar, on outlet 1, goes dark the moment set-outlet's reboot cuts
# the outlet, stays dark for the PDU's 5 s cycle and the bar's own 30 s boot, and answers again after. The
# reboot holds the bar's endpoints while it is dark, past the quiet a down result releases nothing, and
# the bar's first up reading after its boot reopens them. The PDU itself stays powered, so the command
# settles on its own walk. Read down for longer than the reachability rule's 15 s sustain, the bar still
# raises no Reachability lost: the reboot's hold holds the rule's fire until its own up reading (#2927).

Type "# The conference room's PDU, and what each of its outlets feeds"
Enter
Wait
Type `p=hq-divisible-conference-1-power-1; b=hq-divisible-conference-1-video-bar-1`
Enter
Wait
Type `omniglass component relationship list "$p" | jq -c --arg p "$p" '.relationships[] | select(.type == "power" and .upstream == $p) | {downstream, outlet: .upstream_instance, state: (.upstream_state // "not reported yet")}'`
Enter
Wait

Hide
Type `demo_until 150 'omniglass component property sample list "$p" outlet-state | jq -e "[.samples[] | select(.instance == \"1\" and .provenance == \"observed\")][0].value == \"on\""'`
Enter
Wait@180s
Type `demo_until 150 'omniglass component reachability list "$b" | jq -e "[.endpoints[] | .gate_reasons // [] | length] | add == 0"'`
Enter
Wait@180s
Type "clear"
Enter
Wait
Show

Type "# The bar on outlet 1 answers, every gate open"
Enter
Wait
Type `omniglass component reachability list "$b" | jq -c '.endpoints[] | {endpoint, gate_reasons: [(.gate_reasons // [])[] | .kind]}'`
Enter
Wait

Type "# Reboot outlet 1: the PDU cuts it for its 5 s cycle and brings it back by itself"
Enter
Wait
Type `omniglass component command issue "$p" --command-type set-outlet --params '{"outlet": 1, "state": "reboot"}' | jq -c '{command_type, params, status}'`
Enter
Wait

Hide
Type `demo_until 90 'omniglass component reachability list "$b" | jq -e "[.endpoints[] | .gate_reasons // [] | .[] | .kind] | index(\"unreachable\")"'`
Enter
Wait@120s
Show

Type "# Past the quiet the bar is still booting: held by the reboot, and its probe reads it down"
Enter
Wait
Type `omniglass component reachability list "$b" | jq -c '.endpoints[] | {endpoint, gate_reasons: [(.gate_reasons // [])[] | .kind]}'`
Enter
Wait
Type "# The PDU stayed up: its walk saw outlet 1 off and on again, so the reboot settled"
Enter
Wait
Hide
Type `demo_until 90 'omniglass component command list "$p" --limit 1 | jq -e ".commands[0].status == \"settled\""'`
Enter
Wait@120s
Show
Type `omniglass component command list "$p" --limit 1 | jq -c '.commands[0] | {command_type, params, status, settled_by}'`
Enter
Wait

Type "# The bar answers again after its 30 s boot, and its first up reading reopens its gates"
Enter
Wait
Hide
Type `demo_until 150 'omniglass component reachability list "$b" | jq -e "[.endpoints[] | .gate_reasons // [] | length] | add == 0"'`
Enter
Wait@180s
Show
Type `omniglass component reachability list "$b" | jq -c '.endpoints[] | {endpoint, gate_reasons}'`
Enter
Wait

Type "# Its probe read it down through the boot, longer than the reachability rule's 15 s sustain"
Enter
Wait
Type `omniglass component property sample list "$b" endpoint-reachable --hours 1 | jq -c '[.samples[:4][] | "\(.instance) \(.value)"]'`
Enter
Wait
Type "# Yet the bar raised no Reachability lost: the reboot's hold held the rule's fire until it was back"
Enter
Wait
Type `omniglass alarm list --state all --limit 200 | jq -c --arg b "$b" '{alarms_on_the_bar: [.alarms[] | select(.component == $b)] | length}'`
Enter
Wait
