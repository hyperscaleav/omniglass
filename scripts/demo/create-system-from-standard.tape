# A system is created from a standard, a product chosen per slot
#
# Creating a system from a standard walks its slots: each slot given a
# product gets a component of it, assigned, in one transaction; a slot left
# out lands empty and the system reads short on it until it is filled
# (#3289, ADR-3287).

Type "# A Meeting Room 55 on the tower's second floor: its pinned display and a video bar"
Enter
Wait
Type `omniglass system createFromStandard --standard mr55 --system-type meeting --location hq.hq-tower.hq-tower-2 --name mr-55b --slots '{"main-display":{"product":"boreal-edge-55"},"video-bar":{"product":"kestrel-vroom"}}' | jq -c '{system, standard, components: [.components[] | "\(.slot): \(.product)"], empty_slots}'`
Enter
Wait

Type "# The two chosen slots are staffed; the two left out wait for a component"
Enter
Wait
Type `omniglass system slot list mr-55b | jq -r '.slots[] | "\(.name): quorum \(.quorum), understaffed \(.understaffed)"'`
Enter
Wait

Type "# A product the slot does not pin is refused, naming the slot"
Enter
Wait
Type `omniglass system createFromStandard --standard mr55 --system-type meeting --location hq.hq-tower.hq-tower-2 --slots '{"main-display":{"product":"boreal-edge-65"}}' 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
