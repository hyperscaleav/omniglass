# A scoped create cannot probe for a parent it cannot read, and its refusals say why
#
# A component or system create, its :renderLabel draft and its :move resolve the parent under the
# caller's read scope before the write scope (#1964). The regional field tech, granted deploy under
# Regional Office 01 only, gets the same 404 for a headquarters system it cannot read as for one that
# exists nowhere, byte for byte. A root create its grant does not admit is told what would admit it
# rather than a bare forbidden (#1499), and a create inside the grant is served.

Hide
Type `demo_hush 'hqsys=$(omniglass system list | jq -r "[.systems[] | select(.path | startswith(\"hq.\"))][0].path")'`
Enter
Wait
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
Type "# A parent system that exists at headquarters, outside what tech-regional can read"
Enter
Wait
Type `omniglass system create --name probe --parent "$hqsys" 2>&1 >/dev/null | sed '/^error:/,$d' | jq -c '{status, detail}' || true`
Enter
Wait
Type "# A parent that exists nowhere: the same answer, so nothing is disclosed"
Enter
Wait
Type `omniglass system create --name probe --parent nowhere 2>&1 >/dev/null | sed '/^error:/,$d' | jq -c '{status, detail}' || true`
Enter
Wait
Type "# The draft a create form shows answers the same way"
Enter
Wait
Type `omniglass system renderLabel --name probe --parent "$hqsys" 2>&1 >/dev/null | sed '/^error:/,$d' | jq -c '{status, detail}' || true`
Enter
Wait
Type "# A root with no location: the refusal says what would admit it"
Enter
Wait
Type `omniglass system create --name probe 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r '.status, .detail' | fold -s -w 110 || true`
Enter
Wait
Type "# Inside the grant, the create is served, and so is a child under it"
Enter
Wait
Type `omniglass system create --name regional-probe --location regional-01.regional-01-main | jq -c '{name, location}'`
Enter
Wait
Type `omniglass system create --name regional-probe-sub --parent regional-probe | jq -c '{name, parent}'`
Enter
Wait
