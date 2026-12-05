# A system is created from a standard, with its pinned components
#
# A standard already says what each slot accepts and can pin the products
# that fill it, so creating a system from one creates a component for every
# slot pinning exactly one product, assigned, in one transaction; the rest
# land empty and understaffed (#3289, ADR-3287).

Type "# A Meeting Room 55 on the headquarters tower's second floor"
Enter
Wait
Type `omniglass system createFromStandard --standard mr55 --system-type meeting --location hq.hq-tower.hq-tower-2 --name mr-55b --label 'Meeting room 55B' | jq -c '{system, standard, components: [.components[] | "\(.slot): \(.product)"], empty_slots}'`
Enter
Wait

Type "# The pinned main display is staffed; the unpinned slots wait for a component"
Enter
Wait
Type `omniglass system slot list mr-55b | jq -r '.slots[] | "\(.name): quorum \(.quorum), understaffed \(.understaffed)"'`
Enter
Wait

Type "# An address on a slot the standard leaves empty is refused, naming it"
Enter
Wait
Type `omniglass system createFromStandard --standard mr55 --system-type meeting --location hq.hq-tower.hq-tower-2 --outpost edge-hq --attach '{"video-bar":[{"host":"127.0.0.9"}]}' 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
