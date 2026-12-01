# One command brings up a working omniglass to learn on
#
# On a machine with only Docker, omniglass lab run brings up a working omniglass as one Docker
# project: Postgres, the server, and an edge outpost per site (edge-hq at headquarters), each running
# the simulator in its own process, serving the corporate world at 20 systems with the training scene.
# It says what it is doing while it comes up, waits until every site's simulated components run,
# then prints the console's address, the login, how to stop it and where to go next.
# Ctrl-C removes the containers and the network and keeps the data for the next run (#1193).

# demo-needs: docker-socket

Type "# A working omniglass, its database and an outpost collecting from a simulated fleet: one command"
Enter
Wait
Type "omniglass lab run"
Enter
Wait+Screen@150s /Your omniglass lab is ready/
Ctrl+C
Wait@60s
