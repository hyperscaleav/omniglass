# The power conditioner is simulated and collected
#
# The lab's rack power conditioner (one in the headquarters conference room) is a Ferrite PDU 4C with a simulator profile and a driver of its own:
# the mains voltage, the total current and each outlet's state over SNMP (#1368), the outlets a walk of its
# outlet table, each one an outlet-state instance named by its number (#2891). SNMP and the document
# stay read only; its http control face is what switches an outlet (#1653).

Type "# The rack's power conditioner, collected by its own driver"
Enter
Wait
Type `pdu='hq-divisible-conference-1-power-1'`
Enter
Wait
Hide
Type `demo_until 120 'omniglass component metric list "$pdu" | jq -e "[.metrics[] | select(.metric_type_name == \"voltage\" or .metric_type_name == \"current\")] | length == 2"'`
Enter
Wait@130s
Type `demo_until 120 'omniglass component instance list "$pdu" --key outlet-state | jq -e "[.keys[].instances[]] | length == 4"'`
Enter
Wait@130s
Type "clear"
Enter
Wait
Show
Type "# The mains it is fed (volts) and what the rack draws (amps), over SNMP"
Enter
Wait
Type `omniglass component metric list "$pdu" | jq -c '.metrics[] | select(.metric_type_name | test("^(voltage|current)$")) | {metric: .metric_type_name, value}'`
Enter
Wait
Type "# Which outlets are on"
Enter
Wait
Type `omniglass component instance list "$pdu" --key outlet-state | jq -c '.keys[].instances[] | {outlet: .instance, is: .value}'`
Enter
Wait
