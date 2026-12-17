# One cloud service, many owners: the fan-out
#
# The meeting platform's account-wide service reports every room's call state in one answer. Each
# room is named by its ucc-room-id, and the service's observation relationships say which system each
# room is: the outpost's poll of its room list and the service's webhook report both land each room's
# value on its own system, observed, its source naming the service. A room with no relationship lands
# on no system and stays an unmatched record; making its relationship makes its next value land on its
# system (#1282, #3633, ADR-1282).

Type "# The meeting platform's account-wide service at headquarters"
Enter
Wait
Type `c='hq-meeting-1'; huddle='hq-huddle-room-1'; board_a='hq-divisible-conference-1'; board_b='hq-mr86-1'`
Enter
Wait

Hide
Type `demo_until 120 'omniglass component relationship list "$c" | jq -e --arg v "$board_b" "[.relationships[] | select(.key == \"ucc-room-id\" and .value == \$v)] | length > 0"'`
Enter
Wait@130s
Type `demo_hush 'omniglass relationship delete "$(omniglass component relationship list "$c" | jq -r --arg v "$board_b" ".relationships[] | select(.key == \"ucc-room-id\" and .value == \$v) | .id")"'`
Enter
Wait
Show
Type "# What it observes: which system each of its room ids is (the Hubble room has no relationship)"
Enter
Wait
Type `omniglass component relationship list "$c" | jq -c '[.relationships[] | select(.key == "ucc-room-id")][:4][] | {upstream_verb, downstream, key, value}'`
Enter
Wait

Hide
Type `demo_until 120 'omniglass system property list "$huddle" | jq -e "[.properties[] | select(.property_type_name == \"call-state\" and .reconciliation.is != null)] | length > 0"'`
Enter
Wait@130s
Type `demo_until 120 'omniglass component unmatched list "$c" | jq -e ".records | length > 0"'`
Enter
Wait@130s
Type "clear"
Enter
Wait
Show
Type "# The outpost polled the room list once: each room's call state landed on its own system"
Enter
Wait
Type `for s in "$board_a" "$huddle"; do omniglass system property sample list "$s" call-state --limit 1 | jq -c --arg s "$s" '.samples[0] | {system: $s, value, instance, source}'; done`
Enter
Wait
Type "# Nothing about a room landed on the service itself"
Enter
Wait
Type `omniglass component property list "$c" | jq -c '[.properties[] | select(.property_type_name == "call-state")] | length'`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# A room the platform knows and no relationship names: kept as an unmatched record"
Enter
Wait
Type `omniglass component unmatched list "$c" | jq -c '.records[] | {key, value, count, keys_carried}'`
Enter
Wait
Type "# Relate it to its system: this takes update on the service and on the system"
Enter
Wait
Type `omniglass relationship create --type observation --upstream "$c" --key ucc-room-id --value "$board_b" --downstream-kind system --downstream "$board_b" | jq -c '{upstream_verb, downstream, key, value}'`
Enter
Wait
Type `omniglass component unmatched list "$c" | jq -c '.records | length'`
Enter
Wait

Hide
Type `demo_hush 'url="$OMNIGLASS_SERVER/api/v1/webhooks/$(omniglass secret reveal "$c/webhook-token" | jq -r .fields.token)"; key=$(omniglass secret reveal "$c-signing" | jq -r .fields.key)'`
Enter
Wait
Show
Type "# The same service's webhook: subscribe it (the token stays off screen) and post one report naming every room"
Enter
Wait
Type `omniglass component simulation fire "$c" --surface http-api --method POST --path /api/webhooks --body "{\"url\":\"$url\",\"scheme\":\"hmac\",\"secret\":\"$key\"}" | jq -c .status`
Enter
Wait
Type `omniglass component simulation fire "$c" --surface http-api --method POST --path /api/rooms/report --body '{}' | jq -c .status`
Enter
Wait
Hide
Type `demo_until 30 'omniglass system property sample list "$board_b" call-state --limit 1 | jq -e ".samples | length > 0"'`
Enter
Wait@40s
Show
Type "# The room's value landed on its system, the same way as the rest"
Enter
Wait
Type `omniglass system property sample list "$board_b" call-state --limit 1 | jq -c '.samples[0] | {value, instance, source}'`
Enter
Wait
