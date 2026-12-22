# A location's health names only the systems its reader can open
#
# lee holds a self grant on the branch office's Mille Lacs room: the room itself, and nothing
# placed in it. kim holds a subtree grant on the same room, which reaches the systems placed there.
# Each reads the location's health and lists the systems: the health names exactly what the list
# serves, so lee is told the location's health but never the name of a system lee cannot open, and kim
# sees the room's systems in both (#2487, ADR-2487).

Hide
Type `demo_hush 'omniglass system create --name branch-rack --label "Branch rack" --location branch-01-main-2-01'`
Enter
Wait
Type `demo_hush 'omniglass user create --username lee --email lee@example.com && omniglass user grant create lee --role viewer --scope-kind location --scope-id branch-01-main-2-01 --scope-op self'`
Enter
Wait
Type `demo_hush 'omniglass user create --username kim --email kim@example.com && omniglass user grant create kim --role viewer --scope-kind location --scope-id branch-01-main-2-01'`
Enter
Wait
Type `demo_hush 'lee=$(omniglass user impersonate lee --mode view_as | jq -r .token); kim=$(omniglass user impersonate kim --mode view_as | jq -r .token)'`
Enter
Wait
Type "clear"
Enter
Wait
Show

Type "# lee reads the Mille Lacs room itself; kim reads the room and what is placed in it"
Enter
Wait
Type `for u in lee kim; do omniglass user get "$u" | jq -c '{user: .person.username, grants: [.grants[] | {role, scope_kind, scope_op}]}'; done`
Enter
Wait
Type "# kim lists the location's systems, and the location's health names the same ones"
Enter
Wait
Type `OMNIGLASS_TOKEN=$kim omniglass system list | jq -c '[.systems[].name] | sort'`
Enter
Wait
Type `OMNIGLASS_TOKEN=$kim omniglass location health get branch-01-main-2-01 | jq -c '{health, systems: ([.systems[].name] | sort)}'`
Enter
Wait
Type "# lee lists no system, so the location's health names none, while it still reads the location's own health"
Enter
Wait
Type `OMNIGLASS_TOKEN=$lee omniglass system list | jq -c '[.systems[].name]'`
Enter
Wait
Type `OMNIGLASS_TOKEN=$lee omniglass location health get branch-01-main-2-01 | jq -c '{health, systems: [.systems[].name]}'`
Enter
Wait
Type "# and a system it was never shown is not there to open"
Enter
Wait
Type `OMNIGLASS_TOKEN=$lee omniglass system get branch-rack 2>&1 >/dev/null | sed '/^error:/,$d' | jq -c '{status, detail}' || true`
Enter
Wait
