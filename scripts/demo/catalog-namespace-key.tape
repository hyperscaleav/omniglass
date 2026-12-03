# A catalog row is addressed as namespace/key
#
# Every catalog row lives in a namespace: builtin for the rows Omniglass ships, local for the ones you
# make (#318). Every catalog route now takes the namespace as its own path segment,
# /metric-types/{namespace}/{key}, so a shipped row and yours of the same name each answer their own
# address (#1434). The CLI takes the same pair as one argument, ns/key, or a bare name it reads the
# way the platform does: yours first, then the shipped one.

Type "# icmp-rtt-avg ships with Omniglass, so its address is builtin/icmp-rtt-avg"
Enter
Wait
Type `omniglass metric-type get builtin/icmp-rtt-avg | jq -c '{namespace, name, official}'`
Enter
Wait

Type "# A metric you create lands in local"
Enter
Wait
Type `omniglass metric-type create --name chiller-flow --data-type float --unit lpm --label "Chiller flow" | jq -c '{namespace, name, official}'`
Enter
Wait
Type `omniglass metric-type get local/chiller-flow | jq -c '{namespace, name, unit}'`
Enter
Wait

Type "# A bare name is read yours first, then the shipped one"
Enter
Wait
Type `omniglass metric-type get chiller-flow | jq -c '{namespace, name}'`
Enter
Wait
Type `omniglass metric-type get icmp-rtt-avg | jq -c '{namespace, name}'`
Enter
Wait

Type "# A child route reads each key in its own namespace: your standard, the shipped metric"
Enter
Wait
Type `omniglass standard metric update local/meeting-room builtin/audio-level --required=false | jq -c '{metric_type_name, required}'`
Enter
Wait
Type `omniglass standard metric list local/meeting-room | jq -c '[.metrics[].metric_type_name]'`
Enter
Wait
