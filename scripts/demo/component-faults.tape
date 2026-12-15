# A fault planted inside a simulated component, and lifted
#
# A simulated component's family declares the faults that go wrong inside it, the ones an AV team
# chases on a device that still answers (#3175, ADR-3175). The Hall's projector offers three: its
# lamp near the end of its rated life, its filter due a clean, and no picture on an input. Planted by
# name through the impairment, the simulator holds the projector's state, its own SNMP face reports
# it, the shipped boreal-beam-snmp driver reads it, and the official light-source-worn rule raises
# the alarm; lifted, the projector reads healthy and the alarm clears. A fault its family does not
# declare is refused, naming what it offers.

Hide
Type `pj='hq-auditorium-1-projection-1'`
Enter
Wait
Type `life() { omniglass component metric list "$pj" | jq -c '[.metrics[] | select(.metric_type_name == "light-source-life" or .metric_type_name == "light-source-rated-hours") | {(.metric_type_name): .value}] | add'; }`
Enter
Wait
Type `worn() { omniglass component alarm list "$pj" | jq -c '[.alarms[] | select(.raised_by_rule == "light-source-worn") | {severity, message}]'; }`
Enter
Wait
Type "clear"
Enter
Wait
Show
Type "# The Hall's projector: what faults its family declares inside it"
Enter
Wait
Type `omniglass component simulation get "$pj" | jq -c '.activity.fault_choices[] | {name, inputs}'`
Enter
Wait
Type "# Its light source, as the driver reads it: rated life and the share left"
Enter
Wait
Type `life`
Enter
Wait
Type "# Plant the lamp near the end of its life"
Enter
Wait
Type `omniglass component impairment set "$pj" --faults '[{"name":"lamp-near-end"}]' | jq -c .faults`
Enter
Wait
Hide
Type `demo_until 120 'omniglass component alarm list "$pj" | jq -e "[.alarms[] | select(.raised_by_rule == \"light-source-worn\")] | length == 1"'`
Enter
Wait@150s
Show
Type "# The driver reads 3% of its life left, and the official rule raised the alarm"
Enter
Wait
Type `life; worn`
Enter
Wait
Type "# A fault the projector's family does not declare is refused"
Enter
Wait
Type `omniglass component impairment set "$pj" --faults '[{"name":"fan-stuck"}]' 2>&1 | tail -1 || true`
Enter
Wait
Type "# Lift it: the projector reads healthy, and the alarm clears"
Enter
Wait
Type `omniglass component impairment set "$pj" | jq -c '{faults}'`
Enter
Wait
Hide
Type `demo_until 120 'omniglass component alarm list "$pj" | jq -e "[.alarms[] | select(.raised_by_rule == \"light-source-worn\")] | length == 0"'`
Enter
Wait@150s
Show
Type `life; worn`
Enter
Wait
