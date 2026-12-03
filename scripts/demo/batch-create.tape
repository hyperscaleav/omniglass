# Locations, systems and components each take a batch create
#
# omniglass location batchCreate (POST /locations:batchCreate) takes a list of
# the single create's own bodies and lands them in one transaction, in order,
# every row the ordinary create in the caller's scope. --validate-only rolls it
# back and reports what it would make; a write returns the batch id every audit
# row it wrote carries, and a systems batch then lands at those locations by
# name. A refused row refuses the whole batch, named by its position (#2368).

Type "# A floor under the headquarters tower, and a room on it named by the same batch"
Enter
Wait
Type `LOCS='[{"name":"hq-tower-31","location_type":"floor","parent":"hq.hq-tower"},{"name":"hq-tower-31-01","location_type":"room","parent":"hq.hq-tower.hq-tower-31"}]'`
Enter
Wait
Type "# A dry run: what the write would make, and nothing written"
Enter
Wait
Type `omniglass location batchCreate --validate-only --requests "$LOCS" | jq -c '{validate_only, locations: [.locations[] | {name, parent}]}'`
Enter
Wait
Type `omniglass location get hq.hq-tower.hq-tower-31 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# The write lands both, under one batch id"
Enter
Wait
Type `omniglass location batchCreate --requests "$LOCS" | jq -c '{has_batch: (.batch_id | length > 0), locations: [.locations[] | {name, parent}]}'`
Enter
Wait
Type "# Then a systems batch at those locations, by name"
Enter
Wait
Type `omniglass system batchCreate --requests '[{"system_type_id":"meeting","location":"hq.hq-tower.hq-tower-31.hq-tower-31-01"},{"system_type_id":"meeting","location":"hq.hq-tower.hq-tower-31"}]' | jq -c '{has_batch: (.batch_id | length > 0), systems: [.systems[] | {name, location}]}'`
Enter
Wait
Type "# A bad row refuses the whole batch, named by its position"
Enter
Wait
Type `omniglass location batchCreate --requests '[{"name":"hq-tower-32","location_type":"floor","parent":"hq.hq-tower"},{"name":"oops","location_type":"no-such-type","parent":"hq.hq-tower"}]' 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
Type `omniglass location get hq.hq-tower.hq-tower-32 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
