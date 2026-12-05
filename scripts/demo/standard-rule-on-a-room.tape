# A standard's rule raises its alarm on the room
#
# A standard declares rules over its slots together, compiled at save
# against its slots and the catalog. Preview a draft against a conforming
# room, save it, and the room it evaluates raises the alarm on the system,
# naming the slot and the member it read (#3200, #3205, #3207).

Type "# The meeting room standard's rule reads its display slot's keys"
Enter
Wait
Type `omniglass standard rule list mr86 | jq -r '.rules[] | "\(.name): \(.severity), reads \([.reads[] | "\(.slot)/\(.key)"] | join(", "))"'`
Enter
Wait

Type "# Preview a draft against the Hubble room before saving: its display has lost its signal"
Enter
Wait
Type `omniglass standard rule preview mr86 --system hq-mr86-1 --fire-criteria 'slot["main-display"]["signal-state"] == "absent"' | jq -c '.rules[].bindings[] | {would, display: .slots[0].component, signal: .slots[0].values["signal-state"]}'`
Enter
Wait

Type "# A key the catalog does not hold is refused at save, naming where"
Enter
Wait
Type `omniglass standard rule create mr86 --name typo --fire-criteria 'slot["main-display"]["signal-stat"] == "absent"' --severity high 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait

Type "# Save it: every room built to the standard is evaluated at once"
Enter
Wait
Type `omniglass standard rule create mr86 --name display-dark --label 'Display dark' --fire-criteria 'slot["main-display"]["signal-state"] == "absent"' --clear-criteria 'slot["main-display"]["signal-state"] == "present"' --severity high | jq -c '{name, severity, reads: [.reads[] | "\(.slot)/\(.key)"]}'`
Enter
Wait

Hide
Type `demo_until 90 'omniglass alarm list | jq -e ".alarms[] | select(.raised_by_rule == \"display-dark\")" >/dev/null'`
Enter
Wait@100s
Show

Type "# The alarm is the room's: it names the slot and the display it read"
Enter
Wait
Type `omniglass alarm list | jq -c '.alarms[] | select(.raised_by_rule == "display-dark") | {owner: .owner_kind, system, severity, message, slots: [.slots[] | "\(.slot) \(.component)"]}'`
Enter
Wait

Type "# Withdraw the rule and its alarm clears with it"
Enter
Wait
Type `omniglass standard rule delete mr86 display-dark && omniglass alarm list | jq '[.alarms[] | select(.raised_by_rule == "display-dark")] | length'`
Enter
Wait
