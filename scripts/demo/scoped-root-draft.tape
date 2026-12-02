# A scoped create form drafts the root its create serves
#
# A location grant creates a root system or component at a location inside it (ADR-1498), and the
# :renderLabel draft a create form shows now admits exactly the roots its create admits (#3006). The
# regional field tech, granted deploy under Regional Office 01 only, drafts the name and label of a
# root system placed inside its grant, then creates it; a root placed nowhere is refused by the draft
# with the create's own refusal.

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
Type "# Draft a root system placed inside the grant: served, as the create is"
Enter
Wait
Type `omniglass system renderLabel --name regional-draft --location regional-01.regional-01-main | jq -c '{name, label}'`
Enter
Wait
Type `omniglass system create --name regional-draft --location regional-01.regional-01-main | jq -c '{name, location}'`
Enter
Wait
Type "# The same for a root component"
Enter
Wait
Type `omniglass component renderLabel --name regional-panel --product generic-device --location regional-01.regional-01-main | jq -c '{name, label}'`
Enter
Wait
Type "# A root placed nowhere: the draft refuses it as the create does"
Enter
Wait
Type `omniglass system renderLabel --name loose 2>&1 >/dev/null | jq -r '.status, .detail' 2>/dev/null | fold -s -w 110 || true`
Enter
Wait
