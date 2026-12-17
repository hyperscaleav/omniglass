# A switch port is a connection, and the switch's tables propose them
#
# The conference room's network switch reads its LLDP neighbor table and its forwarding table, and
# the server proposes each component plugged into one of its ports, with the table entries as its
# evidence. Nothing is recorded until an operator accepts one: the camera is accepted on its port,
# the people counter is dismissed, and the switch's relationships name the port each is plugged into and the
# port's link as the switch reports it (#2875).

Type "# The headquarters conference room's network switch"
Enter
Wait
Type `s='hq-divisible-conference-1-network-switch-1'`
Enter
Wait

Hide
Type `demo_until 300 'omniglass approval list --component "$s" --state waiting | jq -e ".items | length >= 2"'`
Enter
Wait@330s
Type "clear"
Enter
Wait
Show

Type "# What its tables say is plugged into each port: proposals, each with its evidence"
Enter
Wait
Type `omniglass approval list --component "$s" --state waiting | jq -c '.items[] | {summary, port: .details.relationship.upstream_instance, evidence: [.evidence[] | .table + " " + .field]}'`
Enter
Wait
Type "# Proposed is not recorded: the switch has no connections yet"
Enter
Wait
Type `omniglass component relationship list "$s" | jq -c --arg s "$s" '{connected: [.relationships[] | select(.type == "connection" and .upstream == $s) | .downstream]}'`
Enter
Wait

Type "# Accept the camera on its port"
Enter
Wait
Type `id=$(omniglass approval list --component "$s" --state waiting | jq -r '.items[] | select(.details.relationship.downstream | endswith("camera-1")) | .id')`
Enter
Wait
Type `omniglass approval approve --ids "[\"$id\"]" | jq -c '.results[] | {result, relationship: (.relationship | {type, upstream, downstream, upstream_instance})}'`
Enter
Wait

Type "# Reject the people counter: the same connection is not proposed again"
Enter
Wait
Type `id=$(omniglass approval list --component "$s" --state waiting | jq -r '.items[] | select(.details.relationship.downstream | endswith("people-counter-1")) | .id')`
Enter
Wait
Type `omniglass approval reject --ids "[\"$id\"]" | jq -c '.results[] | {id, result}'`
Enter
Wait

Type "# The switch now names the camera's port, and the port's link as the switch last reported it"
Enter
Wait
Type `omniglass component relationship list "$s" | jq -c --arg s "$s" '.relationships[] | select(.type == "connection" and .upstream == $s) | {downstream, port: .upstream_instance, link: (.upstream_state // "not reported yet")}'`
Enter
Wait
