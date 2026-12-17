# Omniglass receives webhooks and maps them to any lane
#
# A meeting platform's account-wide service, new to the fleet, posts to a URL omniglass does not
# know: the listener answers 404 and keeps the sender in the unclaimed-source inbox. The inbox keys
# a sender by its address, which is its outpost's, so the service joins a branch's outpost: the
# world's own webhook sender posts from headquarters' and its signed posts would let that row go.
# Claiming it is creating its webhook endpoint through the shipped ucc-webhook driver, which mints
# the URL, and relating each room it names to the system it is; given the URL and its signing key,
# the service's signed post lands as call-started on that system's timeline, its call-state property
# and a log line, and the inbox lets the sender go. A post signed with the wrong key answers 401,
# is counted on the endpoint, and lands nothing (#1024).

Type "# A meeting platform's account-wide service, added to the simulated fleet at a branch"
Enter
Wait
Type `ucc='branch-01.$comp.meetings-cloud'; huddle='hq-huddle-room-1'`
Enter
Wait
Type `omniglass simulation add-component edge-branch-01 --name meetings-cloud --location branch-01 --product ucc-platform | jq -c '{outpost, endpoints}'`
Enter
Wait
Hide
Type `demo_until 90 'omniglass component simulation fire "$ucc" --surface http-api --path /api/rooms >/dev/null 2>&1'`
Enter
Wait@100s
Type "clear"
Enter
Wait
Show

Type "# It already posts its meetings to a URL nobody gave it: omniglass answers 404"
Enter
Wait
Type `omniglass component simulation fire "$ucc" --surface http-api --method POST --path /api/webhooks --body "{\"url\":\"$OMNIGLASS_SERVER/api/v1/webhooks/AAAAAAAAAAAAAAAAAAAAAA\"}" | jq -c .status`
Enter
Wait
Type `omniglass component simulation fire "$ucc" --surface http-api --method POST --path /api/rooms/meetings/start --body '{"id":"m-1001","room":"zr-huddle-north"}' | jq -c .status`
Enter
Wait
Hide
Type `demo_until 20 'omniglass component simulation fire "$ucc" --surface http-api --method POST --path /api/rooms/meetings/start --body "{\"id\":\"m-1001\",\"room\":\"zr-huddle-north\"}" >/dev/null 2>&1; omniglass unclaimed-source list | jq -e "[.sources[] | select(.last_message | contains(\"m-1001\"))] | length > 0"'`
Enter
Wait@30s
Show
Type "# The listener kept the sender in the inbox: how often, when, its last message (never the token it tried)"
Enter
Wait
Type `omniglass unclaimed-source list | jq -c '.sources[0] | {host, transport, count, last_message}'`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# Claim it: its signing key, then a webhook endpoint through the shipped driver, which mints the URL"
Enter
Wait
Type `omniglass secret create --name meetings-cloud-signing --owner-kind component --owner "$ucc" --secret-type hmac-key --fields '{"key":"demo-1024-signing-key"}' | jq -c '{name, secret_type}'`
Enter
Wait
Type `omniglass endpoint create --component "$ucc" --driver ucc-webhook --inputs '{"signing-key":"meetings-cloud-signing"}' | jq -c '{name, webhook: (.webhook | {path, scheme, signed})}'`
Enter
Wait
Type "# It names each post's room: relate the huddle's room to the huddle system, where its calls land"
Enter
Wait
Type `omniglass relationship create --type observation --upstream "$ucc" --key ucc-room-id --value zr-huddle-north --downstream-kind system --downstream "$huddle" | jq -c '{upstream_verb, downstream, key, value}'`
Enter
Wait
Hide
Type `demo_hush 'url="$OMNIGLASS_SERVER/api/v1/webhooks/$(omniglass secret reveal "$ucc/webhook-token" | jq -r .fields.token)"'`
Enter
Wait
Show
Type "# Give the service its URL (the token stays off screen) and its key, then start a meeting"
Enter
Wait
Type `omniglass component simulation fire "$ucc" --surface http-api --method POST --path /api/webhooks --body "{\"url\":\"$url\",\"scheme\":\"hmac\",\"secret\":\"demo-1024-signing-key\"}" | jq -c .status`
Enter
Wait
Type `omniglass component simulation fire "$ucc" --surface http-api --method POST --path /api/rooms/meetings/start --body '{"id":"m-1002","room":"zr-huddle-north"}' | jq -c .status`
Enter
Wait
Hide
Type `demo_until 20 'omniglass system event list "$huddle" | jq -e "[.events[] | select(.key == \"call-started\" and .attributes.meeting == \"m-1002\")] | length > 0"'`
Enter
Wait@30s
Show
Type "# Signed, checked and landed: call-started on the huddle's timeline, call-state, and the post in the platform's logs"
Enter
Wait
Type `omniglass system event list "$huddle" | jq -c '[.events[] | select(.key == "call-started" and .attributes.meeting == "m-1002")][0] | {key, message, attributes}'`
Enter
Wait
Type `omniglass system property sample list "$huddle" call-state --limit 1 | jq -c '.samples[0] | {instance, value}'`
Enter
Wait
Type `omniglass component log list "$ucc" | jq -c '.logs[0] | {via: .instance, message}'`
Enter
Wait
Type "# The inbox let the sender go: its posts land on an endpoint now"
Enter
Wait
Type `omniglass unclaimed-source list | jq -c '.sources | length'`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# A post signed with the wrong key: answered 401, counted on the endpoint, nothing lands"
Enter
Wait
Type `omniglass component simulation fire "$ucc" --surface http-api --method POST --path /api/webhooks --body "{\"url\":\"$url\",\"scheme\":\"hmac\",\"secret\":\"demo-1024-signing-key\",\"fault\":\"bad-signature\"}" | jq -c .status`
Enter
Wait
Type `omniglass component simulation fire "$ucc" --surface http-api --method POST --path /api/rooms/meetings/start --body '{"id":"m-1003","room":"zr-huddle-north"}' | jq -c .status`
Enter
Wait
Hide
Type `demo_until 20 'omniglass endpoint get "$ucc/webhook" | jq -e ".webhook.refused.count >= 1"'`
Enter
Wait@30s
Show
Type `omniglass endpoint get "$ucc/webhook" | jq -c '.webhook | {scheme, signed, refused: (.refused | {count, reason})}'`
Enter
Wait
Type `omniglass system event list "$huddle" | jq -c '[.events[] | select(.attributes.meeting == "m-1003")] | length'`
Enter
Wait
