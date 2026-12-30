# What is plugged into a switch port is a network link, and the switch's tables propose them
#
# The conference room's network switch reads its LLDP neighbor table and its forwarding table, and
# the server proposes each component plugged into one of its ports, with the table entries as its
# evidence. Nothing is recorded until an operator approves one: the camera is approved on its port,
# the people counter is rejected, and the switch's connections name the port each is on and the
# port's link as the switch reports it (#2875, #4167).

Type "# The headquarters conference room's network switch"
Enter
Wait
Type `s='hq-divisible-conference-1-network-switch-1'`
Enter
Wait

Hide
Type `demo_until 300 'omniglass approval list --kind proposed_connection --upstream "$s" | jq -e ".approvals | length >= 2"'`
Enter
Wait@330s
Type "clear"
Enter
Wait
Show

Type "# What its tables say is plugged into each port: proposals, each with its evidence"
Enter
Wait
Type `omniglass approval list --kind proposed_connection --upstream "$s" | jq -c '.approvals[] | {port: .subject.name, component: .choices[0].name, evidence: [.connection.evidence[] | .table + " " + .field]}'`
Enter
Wait
Type "# Proposed is not recorded: the switch is connected to nothing yet"
Enter
Wait
Type `omniglass component relationship list "$s" --type connection | jq -c '{connected: [.relationships[] | .downstream]}'`
Enter
Wait

Type "# Approve the camera on its port"
Enter
Wait
Type `id=$(omniglass approval list --kind proposed_connection --upstream "$s" | jq -r '.approvals[] | select(.choices[0].name | endswith("camera-1")) | .id')`
Enter
Wait
Type `omniglass approval approve --items "[{\"id\": \"$id\"}]" | jq -c '.results[] | {outcome, relationship_id}'`
Enter
Wait

Type "# Reject the people counter: the same connection is not proposed again"
Enter
Wait
Type `id=$(omniglass approval list --kind proposed_connection --upstream "$s" | jq -r '.approvals[] | select(.choices[0].name | endswith("people-counter-1")) | .id')`
Enter
Wait
Type `omniglass approval reject --ids "[\"$id\"]" | jq -c '.results[] | {outcome}'`
Enter
Wait

Type "# The switch's connections now name the camera's port, and the port's link as the switch reports it"
Enter
Wait
Type `omniglass component relationship list "$s" --type connection | jq -c '.relationships[] | {downstream, kind, upstream_port, port_state}'`
Enter
Wait
