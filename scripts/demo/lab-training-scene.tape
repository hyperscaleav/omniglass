# The training scene layers the dev fleet's lessons onto the corporate world
#
# One simulated world (#2863): a scenario is the world, and a scene is content layered onto it. With
# --scene training a corporate lab seeds what the dev fleet carried beside its rooms, declared by room
# role, so the names are the world's own. The lab's people
# and their scoped grants, the planted credential faults to find, every collection method healthy in
# the conference room, the device faults and the worked telemetry come up at the learner's 20
# systems, and a kept lab re-runs cleanly, reconciling what it holds (#2932).

# demo-needs: docker-socket

Type "# Where each item of the scene lands at 20 systems, by role, and the storyline the size tells"
Enter
Wait
Type `omniglass lab run --scenario corporate --systems 20 --plan --health-history | grep -E '^(scenario|Health storyline)'`
Enter
Wait

Hide
Type `demo_hush 'omniglass lab run --scenario corporate --systems 20 --scene training --keep --port 0 --ready-file /tmp/scene.env >/tmp/scene.log 2>&1 & scene=$!'`
Enter
Wait
Type `demo_until 230 'test -s /tmp/scene.env' || demo_hush 'tail -30 /tmp/scene.log'`
Enter
Wait@240s
Type `demo_hush '. /tmp/scene.env; export OMNIGLASS_SERVER=$LAB_HOST_URL OMNIGLASS_TOKEN=$LAB_TOKEN'`
Enter
Wait
Type "clear"
Enter
Wait
Show

Type "# The seed says it layered the training scene onto the plan"
Enter
Wait
Type `grep -E '^\s+seed ' /tmp/scene.log`
Enter
Wait
Type "# The scene's people, each scoped by role: viewer-hq to the headquarters, tech-regional to a regional office"
Enter
Wait
Type `omniglass user list | jq -c '.users[] | select(.person.username // "" | test("^(operator|viewer|viewer-hq|tech-regional)$")) | {user: .person.username, grants: [.grants[]? | {role, scope_kind, scope_op}]}'`
Enter
Wait
Type "# The planted credential faults, on panels the world named"
Enter
Wait
Type `omniglass endpoint list | jq -c '.endpoints[] | select(.label // "" | test("^Panel (console|SSH|SNMP)$")) | {label, component, driver}'`
Enter
Wait

Hide
Type `demo_hush 'kill -INT "$scene"; wait "$scene"'`
Enter
Wait@90s
Type "clear"
Enter
Wait
Show
Type "# Run it again, kept: the seed reconciles what it holds and adds nothing"
Enter
Wait
Type "omniglass lab run --scenario corporate --systems 20 --scene training --keep --port 0"
Enter
Wait+Screen@240s /Your omniglass lab is ready/
Ctrl+C
Wait@90s

Hide
Type `demo_hush 'omniglass lab run --scenario corporate --systems 20 --fresh --port 0 >/tmp/fresh.log 2>&1 & fresh=$!'`
Enter
Wait
Type `demo_until 230 'grep -q "lab is ready" /tmp/fresh.log'`
Enter
Wait@240s
Type `demo_hush 'kill -INT "$fresh"; wait "$fresh"'`
Enter
Wait@90s
Show
