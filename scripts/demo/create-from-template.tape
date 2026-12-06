# A floor of meeting rooms is created from a template
#
# One call turns a location template into one plan and lands it whole, every
# piece the ordinary create in the caller's scope with its own audit row, and
# nothing points back at the template (#1328). The floor's systems are named
# by their standard with the product of each slot named in the template
# (ADR-3287); a single system is created with its slots by POST /systems
# (create-system-with-slots).

Type "# A floor of meeting rooms under the headquarters tower, systems and all"
Enter
Wait
Type `omniglass location createFromTemplate --template meeting-floor --parent hq.hq-tower --name hq-tower-35 --label 'Tower 35' | jq -c '{locations: [.locations[] | "\(.parent)/\(.location) (\(.type))"], systems: [.systems[] | "\(.location): \(.standard)"], to_attach: (.to_attach | length)}'`
Enter
Wait

Type "# A floor cannot sit under a room: the types refuse the pair"
Enter
Wait
Type `omniglass location createFromTemplate --template meeting-floor --parent hq.hq-tower.hq-tower-35.mr-1 --name hq-tower-36 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
