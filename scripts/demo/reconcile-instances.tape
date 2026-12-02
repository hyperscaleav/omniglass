# The properties read reconciles every observer of a property
#
# A display declared to show HDMI 1 is observed through two of its endpoints, each reporting the
# input it sees and naming itself as the source (#2885); a push whose source names a transport the
# display has no endpoint of is refused. The display's properties read carries each property's
# reconciliation, resolving every observer worst case: drift while any endpoint
# disagrees with the declaration, the value shown naming the observer it came from, and no drift
# once every endpoint agrees (#456, ADR-0456). A property only observed is listed too, with
# nothing wanted and nothing to drift from (#1297).

Type "# A display of this demo's own in the regional office's Lincoln room, declared to show HDMI 1"
Enter
Wait
Type `omniglass component create --name two-path-display --product generic-device --location regional-01-main-5-01 | jq -c '{name, product}'`
Enter
Wait
Type `d='two-path-display'`
Enter
Wait
Type `omniglass component property update "$d" video-input --value '"hdmi1"' | jq -c '{property: .property_type_name, value}'`
Enter
Wait
Type "# Two endpoints observe it: a webhook a cloud service posts to, and its ssh control port"
Enter
Wait
Type `omniglass endpoint create --component "$d" --transport webhook | jq -c '{name}'`
Enter
Wait
Type `omniglass endpoint create --component "$d" --transport ssh --params '{"target":"192.0.2.40:22"}' | jq -c '{name}'`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# A source naming a transport the display has no endpoint of is refused"
Enter
Wait
Type `omniglass telemetry push --owner "{\"kind\":\"component\",\"ref\":\"$d\"}" --source tcp --properties '[{"name":"video-input","value":"hdmi3"}]' 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait

Type "# The webhook reports HDMI 3, naming itself as the source"
Enter
Wait
Type `omniglass telemetry push --owner "{\"kind\":\"component\",\"ref\":\"$d\"}" --source webhook --properties '[{"name":"video-input","value":"hdmi3"}]' | jq -c .accepted`
Enter
Wait
Hide
Type `demo_until 15 'omniglass component property list "$d" | jq -e ".properties[] | select(.property_type_name == \"video-input\") | .reconciliation.is == \"hdmi3\""'`
Enter
Wait@30s
Show
Type "# want and is disagree: drift, and is names the observer it came from"
Enter
Wait
Type `omniglass component property list "$d" | jq -c '.properties[] | select(.property_type_name == "video-input") | .reconciliation | {want, is, is_source, drift}'`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# The ssh port reports HDMI 1: one observer agrees, the webhook still does not, so drift holds"
Enter
Wait
Type `omniglass telemetry push --owner "{\"kind\":\"component\",\"ref\":\"$d\"}" --source ssh --properties '[{"name":"video-input","value":"hdmi1"}]' | jq -c .accepted`
Enter
Wait
Hide
Type `demo_until 15 '[ "$(omniglass component property sample list "$d" video-input | jq "[.samples[] | select(.source == \"ssh\")] | length")" -gt 0 ]'`
Enter
Wait@30s
Show
Type `omniglass component property list "$d" | jq -c '.properties[] | select(.property_type_name == "video-input") | .reconciliation | {want, is, is_source, drift}'`
Enter
Wait
Type "# The webhook reports HDMI 1 too: every observer agrees, and drift clears"
Enter
Wait
Type `omniglass telemetry push --owner "{\"kind\":\"component\",\"ref\":\"$d\"}" --source webhook --properties '[{"name":"video-input","value":"hdmi1"}]' | jq -c .accepted`
Enter
Wait
Hide
Type `demo_until 15 'omniglass component property list "$d" | jq -e ".properties[] | select(.property_type_name == \"video-input\") | .reconciliation.drift == false"'`
Enter
Wait@30s
Show
Type `omniglass component property list "$d" | jq -c '.properties[] | select(.property_type_name == "video-input") | .reconciliation | {want, is, is_source, drift}'`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# A property nothing declares is listed once it is observed: nothing wanted, so nothing drifts"
Enter
Wait
Type `omniglass telemetry push --owner "{\"kind\":\"component\",\"ref\":\"$d\"}" --source webhook --properties '[{"name":"serial-number","value":"SN-4471"}]' | jq -c .accepted`
Enter
Wait
Hide
Type `demo_until 15 'omniglass component property list "$d" | jq -e ".properties[] | select(.property_type_name == \"serial-number\") | .reconciliation.is == \"SN-4471\""'`
Enter
Wait@30s
Show
Type `omniglass component property list "$d" | jq -c '.properties[] | select(.property_type_name == "serial-number") | {property: .property_type_name, value, reconciliation}'`
Enter
Wait
