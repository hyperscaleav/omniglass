# Every operator resource answers to its name
#
# A component by its dotted address, an endpoint as <component>/<endpoint> (by a
# bare component name too, where only one component carries it, as the world
# names each of its components once), the
# endpoint retried by name, a secret rotated by name and, sealed at a second
# owner, refused with the two spellings that resolve; a group, its member, a file
# and a grant's scope by name; and the uuid each answer carries, still working.
# No uuid is typed (#1133).

Type "# A component, by its dotted address"
Enter
Wait
Type `panel='hq.hq-tower.hq-tower-7.hq-tower-7-01.$comp.hq-mr65-1-touch-control-1'`
Enter
Wait
Type `omniglass component get "$panel" | jq -c '{name, label, product, path}'`
Enter
Wait

Type "# Its endpoints are <component>/<endpoint name>"
Enter
Wait
Type `omniglass endpoint get "$panel/telnet" | jq -c '{component, name, label, driver}'`
Enter
Wait
Type "# One component in the fleet carries that name, so the bare name resolves too"
Enter
Wait
Type `omniglass component list | jq '[.components[] | select(.name == "hq-mr65-1-touch-control-1")] | length'`
Enter
Wait
Type `omniglass endpoint get hq-mr65-1-touch-control-1/udp | jq -c '{component, name, label}'`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# Retry it by name: the audit row keys on its uuid, never the spelling that found it"
Enter
Wait
Type `omniglass endpoint retry "$panel/telnet" | jq -c '{component, name}'`
Enter
Wait
Type `omniglass audit-log list --resource endpoint --limit 1 | jq -c '.events[0] | {verb, keyed_on_a_uuid: (.resource_id | test("^[0-9a-f-]{36}$"))}'`
Enter
Wait

Type "# A login secret, rotated by name"
Enter
Wait
Type `omniglass secret create --name wilkins-panel-login --owner-kind platform --secret-type basic-auth --fields '{"username":"admin","password":"newtron"}' | jq -c '{name, owner_kind}'`
Enter
Wait
Type `omniglass secret update wilkins-panel-login --fields '{"password":"rotated"}' | jq -c '{name, owner_kind}'`
Enter
Wait
Type "# Seal the same name at the Wilkins room too: the bare name names two now, and says how to pick one"
Enter
Wait
Type `omniglass secret create --name wilkins-panel-login --owner-kind location --owner hq.hq-tower.hq-tower-7.hq-tower-7-01 --secret-type basic-auth --fields '{"username":"admin","password":"wilkins"}' | jq -c '{name, owner_kind}'`
Enter
Wait
Type `omniglass secret update wilkins-panel-login --fields '{"password":"which-one"}' 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
Type `omniglass secret update '$platform/wilkins-panel-login' --fields '{"password":"rotated-again"}' | jq -c '{name, owner_kind}'`
Enter
Wait
Type `omniglass secret reveal hq.hq-tower.hq-tower-7.hq-tower-7-01/wilkins-panel-login | jq -c .fields`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# A group, its member, a file and a grant's scope, each by name"
Enter
Wait
Type `omniglass user-group create --name night-shift | jq -c '{name}'`
Enter
Wait
Type `omniglass user-group member create night-shift --user-id dev && omniglass user-group member list night-shift | jq -c '[.members[] | .name]'`
Enter
Wait
Type `omniglass file download codec-firmware-2.1.4.txt | jq -c '{name, content_type}'`
Enter
Wait
Type `omniglass user-group grant create night-shift --role viewer --scope-kind location --scope-id hq.hq-tower.hq-tower-7.hq-tower-7-01 | jq -c '{role, scope_kind}'`
Enter
Wait

Type "# The uuid every answer carries still addresses the same endpoint"
Enter
Wait
Hide
Type `demo_hush 'ep=$(omniglass endpoint get "$panel/telnet" | jq -r .id)'`
Enter
Wait
Show
Type `omniglass endpoint get "$ep" | jq -c '{component, name, label}'`
Enter
Wait
