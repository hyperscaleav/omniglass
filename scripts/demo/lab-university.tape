# A university lab: a main campus, its colleges, and a tech who sees only theirs
#
# The university scenario (#3052) is a main campus of college buildings and shared facilities, with
# satellite campuses and research stations as the size grows, teaching spaces the majority at every
# size. --plan resolves the same plan every run, every room in a refresh wave. The campus scene signs
# in a college tech scoped to the engineering building, who sees its rooms and nothing of the next
# college's; a lecture hall's projector is unreachable, so its alarm is raised and its system in outage;
# its teaching spaces book by a class timetable, 50-minute periods Monday and 75-minute Tuesday.

# demo-needs: docker-socket

Type "# The university at 1,000 systems: a main campus, satellite campuses and research stations"
Enter
Wait
Type `omniglass lab run --scenario university --systems 1000 --plan | sed -n '1,7p'`
Enter
Wait
Type "# Every room sits in the fleet's refresh wave, and the plan is the same every run"
Enter
Wait
Type `omniglass lab run --scenario university --systems 1000 --plan | grep -A3 '^REFRESH WAVE'`
Enter
Wait
Type `diff <(omniglass lab run --scenario university --systems 1000 --plan) <(omniglass lab run --scenario university --systems 1000 --plan) && echo same plan`
Enter
Wait

Hide
Type `demo_hush 'omniglass lab run --scenario university --systems 20 --scene campus --port 0 --ready-file /tmp/uni.env >/tmp/uni.log 2>&1 & uni=$!'`
Enter
Wait
Type `demo_until 230 'test -s /tmp/uni.env' || demo_hush 'tail -30 /tmp/uni.log'`
Enter
Wait@240s
Type `demo_hush '. /tmp/uni.env; export OMNIGLASS_SERVER=$LAB_HOST_URL OMNIGLASS_TOKEN=$LAB_TOKEN'`
Enter
Wait
Type `demo_until 200 'omniglass component alarm list main-lecture-hall-1-projection-1 | jq -e ".alarms | length > 0"'`
Enter
Wait@210s
Type "clear"
Enter
Wait
Show

Type "# The engineering college's tech sees the engineering building's systems, and no other"
Enter
Wait
Type `tech=$(omniglass user impersonate tech-engineering --mode act_as | jq -r .token)`
Enter
Wait
Type `OMNIGLASS_TOKEN=$tech omniglass system list | jq -c '[.systems[].name]'`
Enter
Wait
Type "# The arts and sciences building next door is as absent as a name that does not exist"
Enter
Wait
Type `OMNIGLASS_TOKEN=$tech omniglass location get main-arts-and-sciences || true`
Enter
Wait
Type "# The lecture hall's projector stopped answering: its alarm is raised and the hall reads outage"
Enter
Wait
Type `omniglass component alarm list main-lecture-hall-1-projection-1 | jq -c '.alarms[] | {rule: .raised_by_rule, message}'`
Enter
Wait
Type `omniglass system health get main-lecture-hall-1 | jq -c '{health, reason}'`
Enter
Wait
Type "# And it is past its end of life in the refresh wave"
Enter
Wait
Type `omniglass component property list main-lecture-hall-1-projection-1 | jq -c '[.properties[] | select(.property_type_name | test("^(install-date|warranty-end|end-of-life)$")) | {(.property_type_name): .value}] | add'`
Enter
Wait
Type "# The hall books by the class timetable: 75-minute periods on a Tuesday, most of them recorded"
Enter
Wait
Type `omniglass lab calendar list --system main-lecture-hall-1 --start 2026-12-08T00:00:00Z --end 2026-12-09T00:00:00Z | jq -c '.entries[] | {slot: .payload.slot_start[11:16], ran: (.start[11:16] + "-" + .end[11:16]), recorded: .payload.recorded}'`
Enter
Wait

Hide
Type `demo_hush 'kill -INT "$uni"; wait "$uni"'`
Enter
Wait@90s
Show
