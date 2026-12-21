# A driver stars the keys that matter
#
# A shipped driver's stars read back resolved, each with its lane and the
# namespace the search path resolves it to. A spec that stars a key it never
# emits, or one instance of a key, is refused naming the key (#3159, #3160).
# An owner's At a glance is one read: the values whose producing driver stars
# them, a meeting platform's on the room it reports for (#3069).

Type "# The shipped Kestrel driver stars a codec's headline values"
Enter
Wait
Type `omniglass driver get kestrel-api | jq -c '.stars[]'`
Enter
Wait

Type "# A star must be a key the spec emits: serial-number is not one of this spec's"
Enter
Wait
Type `omniglass driver get newtron-panel-nvp | jq '.spec | .stars = ["video-input", "serial-number"]' > spec.json`
Enter
Wait
Type `omniglass driver validate --spec "$(cat spec.json)" | jq -c '{valid, findings: [.findings[] | .message]}'`
Enter
Wait

Type "# A star covers every instance of its key, so it never names one"
Enter
Wait
Type `jq '.stars = ["video-input[hdmi1]"]' spec.json > one.json && omniglass driver validate --spec "$(cat one.json)" | jq -c '{valid, findings: [.findings[] | .message]}'`
Enter
Wait

Type "# A system's At a glance: the meeting platform's driver stars what it fans out to the system"
Enter
Wait
Hide
Type `demo_until 120 'omniglass system glance hq-huddle-room-1 | jq -e "[.keys[].key] | index(\"room-status\") != null"'`
Enter
Wait@150s
Show
Type `omniglass system glance hq-huddle-room-1 | jq -c '[.keys[].key], [.members[] | {(.component): [.keys[].key]}]'`
Enter
Wait
