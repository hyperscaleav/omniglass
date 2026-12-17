# A name check cannot probe for a parent the caller cannot read
#
# The :checkName advisories resolve the parent they are asked about within the caller's read scope
# (#3008), as the creates, drafts and moves already do (ADR-1964). The regional field tech, granted
# deploy under Regional Office 01 only, gets the same not-found for a headquarters system it cannot
# read as for one that exists nowhere, so the advisory no longer says which parents exist, or which
# names sit under them. A parent inside its grant still gets the availability answer, and a rename
# form checks its name with the rename itself and validate_only, which writes nothing.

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
Type "# Is a name free under a headquarters system tech-regional cannot read?"
Enter
Wait
Type `omniglass system checkName --name probe --parent "$hqsys" 2>&1 >/dev/null | jq -c '{status, detail}' 2>/dev/null || true`
Enter
Wait
Type "# Under a system that exists nowhere: the same answer, so nothing is disclosed"
Enter
Wait
Type `omniglass system checkName --name probe --parent nowhere 2>&1 >/dev/null | jq -c '{status, detail}' 2>/dev/null || true`
Enter
Wait
Type "# Inside the grant the advisory answers as before"
Enter
Wait
Type `omniglass system create --name regional-check --location regional-01.regional-01-main | jq -c '{name, location}'`
Enter
Wait
Type `omniglass system checkName --name regional-check --location regional-01.regional-01-main | jq -c '{valid, available}'`
Enter
Wait
Type "# A rename form asks the rename itself, with validate_only: it answers as the rename would"
Enter
Wait
Type "# (the grant renames locations under Regional Office 01, not the systems in them)"
Enter
Wait
Type `omniglass location rename regional-01.regional-01-main --name regional-main --validate-only | jq -c '{name}'`
Enter
Wait
Type "# and writes nothing: the location keeps its name"
Enter
Wait
Type `omniglass location get regional-01.regional-01-main | jq -c '{name}'`
Enter
Wait
