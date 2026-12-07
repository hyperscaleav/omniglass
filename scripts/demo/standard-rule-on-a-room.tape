# A system event rule bound to a standard fires on the room
#
# A system event rule is a catalog entry, compiled at save against the
# slots it names and the catalog. Preview it against a room, bind it to the
# room's standard, and every room built to the standard evaluates it: the
# alarm it opens is the system's, naming the slot and the member it read
# (#3200, #3205, #3207, #3253).

Type "# The rules bound to the meeting room standard, and the keys they read"
Enter
Wait
Type `omniglass standard system-event-rule list mr86 | jq -r '.system_event_rules[] | "\(.rule): \(.severity), reads \([.reads[] | "\(.slot)/\(.key)"] | join(", "))"'`
Enter
Wait

Type "# A key the catalog does not hold is refused at save, naming where"
Enter
Wait
Type `omniglass system-event-rule create --name typo --fire-criteria '{"expr":"slot[\"main-display\"][\"signal-stat\"] == \"absent\""}' --fire-event-type rule-fired --severity high 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait

Type "# Write the rule into the catalog: it names its slot, and is bound nowhere yet"
Enter
Wait
Type `omniglass system-event-rule create --name display-dark --label 'Display dark' --fire-criteria '{"expr":"slot[\"main-display\"][\"signal-state\"] == \"absent\""}' --clear-criteria '{"expr":"slot[\"main-display\"][\"signal-state\"] == \"present\""}' --severity high --fire-event-type rule-fired --clear-event-type rule-cleared | jq -c '{name, severity, slots}'`
Enter
Wait

Type "# Preview it against the Hubble room before binding: its display has lost its signal"
Enter
Wait
Type `omniglass system-event-rule preview --name display-dark --system hq-mr86-1 | jq -c '.owners[0] | {bound, fills: [.fills[] | {would, display: .slots[0].component, signal: .slots[0].values["signal-state"]}]}'`
Enter
Wait

Type "# Bind it to the standard: every room built to it is evaluated"
Enter
Wait
Type `omniglass system-event-rule binding create display-dark --standard mr86 | jq -c '{address, point}'`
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

Type "# Unbind it from the standard and its alarm clears with it"
Enter
Wait
Type `omniglass system-event-rule binding delete display-dark standard:mr86 && omniglass alarm list | jq '[.alarms[] | select(.raised_by_rule == "display-dark" and .cleared_at == null)] | length'`
Enter
Wait
