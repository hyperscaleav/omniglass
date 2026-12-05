# A component and a floor are created from templates
#
# Two sizes, one primitive: each call turns a template into one plan and
# lands it whole, every piece the ordinary create in the caller's scope with
# its own audit row, and nothing points back at the template (#1326, #1328).
# A floor's systems are named by their standard and get the components its
# slots pin (ADR-3287); a single system comes from a standard
# (create-system-from-standard).

Type "# A floor of meeting rooms under the headquarters tower, systems and all"
Enter
Wait
Type `omniglass location createFromTemplate --template meeting-floor --parent hq.hq-tower --name hq-tower-35 --label 'Tower 35' | jq -c '{locations: [.locations[] | "\(.parent)/\(.location) (\(.type))"], systems: [.systems[] | "\(.location): \(.standard), empty \(.empty_slots | join(","))"]}'`
Enter
Wait

Type "# A single component, unattached until it is given an address"
Enter
Wait
Type `omniglass component createFromTemplate --template boreal-edge-55 --location hq.hq-tower.hq-tower-35 | jq -c '{component, product, attached}'`
Enter
Wait
Type "# A floor cannot sit under a room: the types refuse the pair"
Enter
Wait
Type `omniglass location createFromTemplate --template meeting-floor --parent hq.hq-tower.hq-tower-35.mr-1 --name hq-tower-36 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
