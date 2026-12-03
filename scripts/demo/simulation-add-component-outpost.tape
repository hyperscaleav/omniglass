# simulation add-component says its argument is the outpost
#
# The one positional of simulation add-component is the outpost whose simulator
# serves the new device, not the device's name. Help now names it <outpost>, so
# the name that goes in --name is no longer typed there by mistake (#2267).

Type "# Help names the positional: it is the outpost, the new component's name is --name"
Enter
Wait
Type `omniglass simulation add-component --help | grep -A1 '^Usage'`
Enter
Wait

Type "# The same for the plan that previews it"
Enter
Wait
Type `omniglass simulation plan-component --help | grep -A1 '^Usage'`
Enter
Wait
