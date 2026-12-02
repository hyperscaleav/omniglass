# A field tech commissions the device it adds
#
# The regional field tech holds the deploy role under the regional offices only. It adds a lectern
# PC in Regional Office 01 and attaches the endpoint that makes it collect, then reads it back: a location grant
# reaches the endpoints of the components placed in it for read and create, as it reaches the
# components (#2687, ADR-2687). Editing the endpoint keeps the component tier, so that is refused.

Hide
Type `demo_hush 'export OMNIGLASS_TOKEN=$(omniglass user impersonate tech-regional --mode act_as | jq -r .token)'`
Enter
Wait
Show

Type "# Acting as tech-regional: deploy under the regional offices, nothing anywhere else"
Enter
Wait
Type `omniglass auth me | jq -c '{user: .person.username}'`
Enter
Wait
Type "# Place a lectern PC in Regional Office 01"
Enter
Wait
Type `omniglass component create --name lectern-pc --label "Lectern PC" --product generic-device --location regional-01.regional-01-main | jq -c '{name, label}'`
Enter
Wait
Type "# Attach the endpoint that makes it collect"
Enter
Wait
Type `omniglass endpoint create --component lectern-pc --transport icmp --params '{"target":"127.0.0.1"}' | jq -c '{name, transport, component}'`
Enter
Wait
Type "# The tech reads back what it commissioned"
Enter
Wait
Type `omniglass endpoint list | jq -c '[.endpoints[] | select(.component == "lectern-pc") | {name, transport, component}]'`
Enter
Wait
Type "# Editing an endpoint still takes a grant on the device itself"
Enter
Wait
Type `omniglass endpoint update lectern-pc/icmp --label Lectern 2>&1 >/dev/null | sed '/^error:/,$d' | jq -c '{status, detail}' || true`
Enter
Wait
