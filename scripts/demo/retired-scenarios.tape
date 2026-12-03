# The hand-seeded dev fleet's scenario names are gone, and the refusal says what to use
#
# omniglass lab run and seed-dev once took --scenario dev, large, degraded and storm, the
# hand-written fleet and its copies. The one simulated world replaced them (ADR-2863), and
# the names were removed, not aliased (#2935): each is refused at once, before anything starts,
# naming the scenarios that exist. empty, a fresh install, and corporate, sized by --systems,
# are what is left.

Type "# The names the hand-seeded fleet carried are refused, naming what exists"
Enter
Wait
Type "omniglass lab run --scenario dev 2>&1 | head -3 || true"
Enter
Wait
Type "omniglass seed-dev --scenario storm 2>&1 | head -3 || true"
Enter
Wait

Type "# The scenarios that remain are in the command's own help"
Enter
Wait
Type "omniglass seed-dev --help | grep -B1 -A3 -- '--scenario picks'"
Enter
Wait
Type "# corporate is sized, not copied: a plan of 300 systems starts nothing"
Enter
Wait
Type "omniglass lab run --scenario corporate --systems 300 --plan 2>&1 | sed -n 1,12p"
Enter
Wait
