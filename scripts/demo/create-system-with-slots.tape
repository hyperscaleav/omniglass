# A system is created with the components of its slots
#
# POST /systems takes an optional product per slot of the standard the system
# is built to: each slot given a product gets a component of it, assigned, in
# the same transaction; a slot left out lands empty and the system shows a Warning
# on it until it is filled (#3289, ADR-3287).

Type "# A Meeting Room 55 on the tower's second floor: its pinned display and a video bar"
Enter
Wait
Type `omniglass system create --standard-id mr55 --system-type-id meeting --location hq.hq-tower.hq-tower-2 --name mr-55b --slots '{"main-display":{"product":"boreal-edge-55"},"video-bar":{"product":"kestrel-vroom"}}' | jq -c '{name, standard, components: [.components[] | "\(.slot): \(.product)"], empty_slots}'`
Enter
Wait

Type "# The two chosen slots are staffed; the two left out wait for a component"
Enter
Wait
Type `omniglass system slot list mr-55b | jq -r '.slots[] | "\(.name): quorum \(.quorum), understaffed \(.understaffed)"'`
Enter
Wait

Type "# A product the slot does not pin is refused, naming the slot, and nothing lands"
Enter
Wait
Type `omniglass system create --standard-id mr55 --system-type-id meeting --location hq.hq-tower.hq-tower-2 --slots '{"main-display":{"product":"boreal-edge-65"}}' 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r .detail || true`
Enter
Wait
