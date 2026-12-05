# The template catalog reads from the binary
#
# The catalog ships inside the binary: two kinds of example an operator can
# start from, standards and subtrees of locations, none of them a row (#1323,
# ADR-3287). List it by kind, read one whole, and an unknown name is a 404.

Type "# The catalog, by kind: what this binary ships"
Enter
Wait
Type `omniglass template list | jq -r '.templates | group_by(.kind)[] | "\(.[0].kind): \(map(.name) | join(" "))"'`
Enter
Wait

Type "# One kind at a time: the location templates and the standards their systems are built to"
Enter
Wait
Type `omniglass template list --kind location_template | jq -c '.templates[] | {name, type: .location.type, rooms: [.location.locations[]?.name], systems: [.. | .systems? // empty | .[].standard]}'`
Enter
Wait

Hide
Type "clear"
Enter
Wait
Show
Type "# A variant reads whole: its parent, and the slot its size pins"
Enter
Wait
Type `omniglass template get mr55 | jq -c '{name, parent: .standard.parent, pinned: [.standard.slots[] | select(.pinned_products) | {name, pinned_products}], metrics: [.standard.metrics[].name]}'`
Enter
Wait
Type "# An unknown name is not in the catalog"
Enter
Wait
Type `omniglass template get boardroom 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
