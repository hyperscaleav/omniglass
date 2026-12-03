# A group is told in the console inbox, each member only what they can read
#
# The on-call group becomes a notification target on the inbox channel, and an action rule pages it
# on anything high or worse. Two alarms open: one on the Leakey room's video bar, one on the Hubble touch panel.
# dana reads the whole fleet and is told about both; eli reads the Hubble touch panel alone and is never
# told about the video bar. The recipient's name is withheld from anyone but them and an admin, a
# lost grant empties the inbox entry at once, and the group cannot be deleted while a target names
# it (#1341, #1352).

Hide
Type `demo_hush 'omniglass user create --username dana --email dana@example.com'`
Enter
Wait
Type `demo_hush 'omniglass user grant create dana --role viewer --scope-kind all'`
Enter
Wait
Type `demo_hush 'omniglass user create --username eli --email eli@example.com'`
Enter
Wait
Type `demo_hush 'omniglass user grant create eli --role viewer --scope-kind component --scope-id hq-mr86-1-touch-control-1'`
Enter
Wait
Type `demo_hush 'omniglass user-group create --name on-call'`
Enter
Wait
Type `demo_hush 'omniglass user-group member create on-call --user-id dana'`
Enter
Wait
Type `demo_hush 'omniglass user-group member create on-call --user-id eli'`
Enter
Wait
Type "clear"
Enter
Wait
Show

Type "# The on-call group: dana reads the whole fleet, eli reads the Hubble touch panel alone"
Enter
Wait
Type `for u in dana eli; do omniglass user get "$u" | jq -c '{user: .person.username, grants: [.grants[] | {role, scope_kind}]}'; done`
Enter
Wait
Type "# The group becomes a notification target in the console inbox, paged on any alarm raised by hand, high or worse"
Enter
Wait
Type `omniglass notification-target create --name on-call-page --kind user_group --user-group on-call --channels '["inbox"]' | jq -c '{name, kind, user_group, channels}'`
Enter
Wait
Type `omniglass action-rule create --name page-on-call --on '["raised"]' --when 'severity_rank >= 40 && rule == ""' --targets '["on-call-page"]' | jq -c '{name, on, when, targets}'`
Enter
Wait
Type "# Two alarms open: the Leakey room's video bar, and the Hubble touch panel"
Enter
Wait
Type `bar=hq-mr75-2-video-bar-1`
Enter
Wait
Type `omniglass component alarm create "$bar" --severity high --message 'no video on HDMI 1' | jq -c '{component, severity, message}'`
Enter
Wait
Type `omniglass component alarm create hq-mr86-1-touch-control-1 --severity high --message 'touch unresponsive' | jq -c '{component, severity, message}'`
Enter
Wait

Hide
Type `demo_hush 'dana=$(omniglass user impersonate dana --mode act_as | jq -r .token)'`
Enter
Wait
Type `demo_hush 'eli=$(omniglass user impersonate eli --mode act_as | jq -r .token)'`
Enter
Wait
Type "clear"
Enter
Wait
Show
Type "# dana reads both components, so both alarms reached her inbox"
Enter
Wait
Type `OMNIGLASS_TOKEN=$dana omniglass auth me notification list | jq -c '{unread, entries: [.notifications[] | {component, subject}]}'`
Enter
Wait
Type "# eli reads the Hubble touch panel alone: the video bar's alarm never reached him, on any channel"
Enter
Wait
Type `OMNIGLASS_TOKEN=$eli omniglass auth me notification list | jq -c '{unread, entries: [.notifications[] | {component, subject}]}'`
Enter
Wait
Type "# Who an entry was for is shown to that person and to admins, withheld from everyone else"
Enter
Wait
Type `OMNIGLASS_TOKEN=$eli omniglass notification list --target on-call-page | jq -c '.notifications[] | {component, recipient, recipient_withheld}'`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Type `demo_hush 'grant=$(omniglass user get eli | jq -r ".grants[0].id")'`
Enter
Wait
Show
Type "# eli is moved from the Hubble touch panel to the video bar: the entry about the panel is gone at once"
Enter
Wait
Type `omniglass user grant create eli --role viewer --scope-kind component --scope-id "$bar" | jq -c '{role, scope_kind}'`
Enter
Wait
Type `omniglass user grant delete eli "$grant"`
Enter
Wait
Type `OMNIGLASS_TOKEN=$eli omniglass auth me notification list | jq -c '{unread, entries: [.notifications[] | {component}]}'`
Enter
Wait
Type "# The group cannot be deleted while a target notifies it; the refusal names the target"
Enter
Wait
Type `omniglass user-group delete on-call 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
