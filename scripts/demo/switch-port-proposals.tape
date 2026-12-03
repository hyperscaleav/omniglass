# A switch port is a path dependency, and the switch's tables propose them
#
# The conference room's network switch reads its LLDP neighbor table and its forwarding table, and
# the server proposes each component plugged into one of its ports, with the table entries as its
# evidence. Nothing is recorded until an operator accepts one: the camera is accepted on its port,
# the people counter is dismissed, and the switch's dependents name the port each hangs off and the
# port's link as the switch reports it (#2875).

Type "# The headquarters conference room's network switch"
Enter
Wait
Type `s='hq-divisible-conference-1-network-switch-1'`
Enter
Wait

Hide
Type `demo_until 300 'omniglass dependency-proposal list --component "$s" --state open | jq -e ".proposals | length >= 2"'`
Enter
Wait@330s
Type "clear"
Enter
Wait
Show

Type "# What its tables say is plugged into each port: proposals, each with its evidence"
Enter
Wait
Type `omniglass dependency-proposal list --component "$s" --state open | jq -c '.proposals[] | {component, port, evidence: [.evidence[] | .table + " " + .field]}'`
Enter
Wait
Type "# Proposed is not recorded: the switch has no dependents yet"
Enter
Wait
Type `omniglass component dependency list "$s" | jq -c '{dependents: [.dependents[] | .component]}'`
Enter
Wait

Type "# Accept the camera on its port"
Enter
Wait
Type `id=$(omniglass dependency-proposal list --component "$s" --state open | jq -r '.proposals[] | select(.component | endswith("camera-1")) | .id')`
Enter
Wait
Type `omniglass dependency-proposal accept "$id" | jq -c '{state: .proposal.state, dependency: (.dependency | {component, upstream, kind, port})}'`
Enter
Wait

Type "# Dismiss the people counter: the same edge is not proposed again"
Enter
Wait
Type `id=$(omniglass dependency-proposal list --component "$s" --state open | jq -r '.proposals[] | select(.component | endswith("people-counter-1")) | .id')`
Enter
Wait
Type `omniglass dependency-proposal dismiss "$id" | jq -c '{component, port, state}'`
Enter
Wait

Type "# The switch's dependents now name the camera's port, and the port's link as the switch reports it"
Enter
Wait
Type `omniglass component dependency list "$s" | jq -c '.dependents[] | {component, kind, port, port_state}'`
Enter
Wait
