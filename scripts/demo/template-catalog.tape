# The template catalog reads from the binary
#
# The catalog ships inside the binary: example standards an operator can
# create a standard of their own from, none of them a row (#1323). The
# standard template is the one kind (ADR-3287). List it, read one whole, and an
# unknown name is a 404.

Type "# The catalog: the example standards this binary ships"
Enter
Wait
Type `omniglass template list | jq -r '.templates[] | "\(.name): \(.standard.slots | length) slots\(if .standard.parent then ", a variant of \(.standard.parent)" else "" end)"'`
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
