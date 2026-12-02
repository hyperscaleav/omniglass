# A location create cannot probe for a location it cannot read
#
# POST /locations resolves its parent under the caller's location:read scope
# before its location:create scope (#1343). The regional field tech, granted deploy
# under Regional Office 01 only, gets the same 404 for a parent that exists outside
# their read (the headquarters tower) as for one that exists nowhere, byte for byte,
# and creates under a location inside their grant.

Hide
Type `demo_hush 'export OMNIGLASS_TOKEN=$(omniglass user impersonate tech-regional --mode act_as | jq -r .token)'`
Enter
Wait
Show

Type "# Acting as tech-regional: deploy under Regional Office 01, nothing at headquarters"
Enter
Wait
Type `omniglass auth me | jq -c '{user: .person.username}'`
Enter
Wait
Type "# A parent that exists, but outside what tech-regional can read"
Enter
Wait
Type `omniglass location create --name probe --location-type floor --parent hq.hq-tower 2>&1 >/dev/null | sed '/^error:/,$d' | jq -c '{status, detail}' || true`
Enter
Wait
Type "# A parent that exists nowhere: the same answer, so nothing is disclosed"
Enter
Wait
Type `omniglass location create --name probe --location-type floor --parent hq.nowhere 2>&1 >/dev/null | sed '/^error:/,$d' | jq -c '{status, detail}' || true`
Enter
Wait
Type "# Inside the grant, the create is served"
Enter
Wait
Type `omniglass location create --name regional-01-main-9 --location-type floor --parent regional-01.regional-01-main | jq -c '{name, parent}'`
Enter
Wait
