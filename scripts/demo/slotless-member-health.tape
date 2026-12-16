# A system shows the alarms of members outside its slots
#
# A hand-built system has no standard, so no slots. A technician puts one amplifier in a system in
# the branch office's Mille Lacs room and powers it off with a high alarm. The system's health read
# lists the amplifier, outside a slot, with its alarm, and still reads healthy, as does the location
# above it: only rules somebody declared, the slots and their impact, decide a system's health
# (ADR-2459). Clearing the alarm empties the list.

Hide
Type `demo_hush 'omniglass user create --username tech --email tech@example.com && omniglass user grant create tech --role admin --scope-kind all'`
Enter
Wait
Type `demo_hush 'export OMNIGLASS_TOKEN=$(omniglass user impersonate tech --mode act_as | jq -r .token)'`
Enter
Wait
Type "clear"
Enter
Wait
Show

Type "# A hand-built system in the branch office's Mille Lacs room, one amplifier in it and no slots"
Enter
Wait
Type `omniglass system create --name branch-rack --label "Branch rack" --location branch-01-main-2-01 | jq -c '{name, standard}'`
Enter
Wait
Type `omniglass component create --name branch-amp --product generic-device --system branch-rack | jq -c '{name}'`
Enter
Wait
Type "# The amplifier powers off"
Enter
Wait
Type `a=$(omniglass component alarm create branch-amp --severity high --message 'amplifier powered off' --dedup-key power | jq -r .id)`
Enter
Wait
Type "# The system shows the alarm, marks the member outside a slot, and its health does not move"
Enter
Wait
Type `omniglass system health get branch-rack | jq -c '{health, reason, members: [.members[] | {name, health, outside_slot, alarms: [.alarms[].message]}]}'`
Enter
Wait
Type "# Nor does the location above it"
Enter
Wait
Type `omniglass location health get branch-01-main-2-01 | jq -c '{health, systems: [.systems[] | select(.name == "branch-rack")]}'`
Enter
Wait
Type "# Power back: the alarm clears"
Enter
Wait
Type `omniglass component alarm delete branch-amp "$a" && omniglass system health get branch-rack | jq -c '{health, members: [.members[] | {name, alarms: (.alarms | length)}]}'`
Enter
Wait
