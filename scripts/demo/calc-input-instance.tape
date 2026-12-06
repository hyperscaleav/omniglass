# A calc rule reads one outlet of a PDU
#
# A PDU's outlets are one key, outlet-state, the outlet its instance (outlet 3 is outlet-state[3], #2891).
# A calc rule input now names an instance (#2905): the rule reads that one outlet's value alone, one key may
# be read at two outlets as two inputs, and an input with no instance reads every outlet as before. The
# migration that ships with it carried each calc rule written on the old per-outlet types onto
# outlet-state at its outlet, so those rules compute what they did.

Type "# The conference room's PDU reads each outlet's state over SNMP, one instance per outlet"
Enter
Wait
Type `p=hq-divisible-conference-1-power-1`
Enter
Wait
Hide
Type `demo_until 150 'omniglass component property sample list "$p" outlet-state | jq -e "[.samples[] | select(.instance == \"3\" and .provenance == \"observed\")] | length > 0"'`
Enter
Wait@180s
Show
Type `omniglass component property sample list "$p" outlet-state | jq -c '[.samples[] | select(.provenance == "observed")] | group_by(.instance) | map(max_by(.ts) | {instance, value})'`
Enter
Wait

Type "# A rule on outlet 3 alone, the amplifier's, and one on every outlet"
Enter
Wait
Type `omniglass property-type create --name amp-outlet --data-type string | jq -c '{name}'`
Enter
Wait
Type `omniglass metric-type create --name outlets-read --data-type float | jq -c '{name}'`
Enter
Wait
Type `omniglass calc-rule create --name amp-outlet --inputs '[{"alias":"amp","key":"outlet-state","instance":"3"}]' --reduce '{"expr":"amp[0]"}' --output-key amp-outlet | jq -c '{name, inputs: [.inputs[] | {alias, key, instance} | with_entries(select(.value != null))]}'`
Enter
Wait
Type "# Each computes where it is bound: the PDU"
Enter
Wait
Type `omniglass calc-rule binding create amp-outlet --component "$p" | jq -c '{rule, address}'`
Enter
Wait
Type `omniglass calc-rule create --name outlets-read --inputs '[{"alias":"outlets","key":"outlet-state"}]' --reduce '{"expr":"len(outlets) * 1.0"}' --output-key outlets-read | jq -c '{name, inputs: [.inputs[] | {alias, key, instance} | with_entries(select(.value != null))]}'`
Enter
Wait
Type `omniglass calc-rule binding create outlets-read --component "$p" | jq -c '{rule, address}'`
Enter
Wait

Type "# One key at one outlet twice is a key read twice"
Enter
Wait
Type `omniglass calc-rule create --name twice --inputs '[{"alias":"a","key":"outlet-state","instance":"3"},{"alias":"b","key":"outlet-state","instance":"3"}]' --reduce '{"expr":"a[0] + b[0]"}' --output-key amp-outlet 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r '.errors[0] | "\(.location): \(.message)"' || true`
Enter
Wait

Hide
Type `demo_until 30 'omniglass calc-rule state list amp-outlet | jq -e ".owners[0].value != null"' && demo_until 30 'omniglass calc-rule state list outlets-read | jq -e ".owners[0].value != null"'`
Enter
Wait@70s
Type "clear"
Enter
Wait
Show
Type "# amp-outlet is outlet 3's state, and outlets-read counts every outlet"
Enter
Wait
Type `omniglass calc-rule state list amp-outlet | jq -c '.owners[] | {owner, value, rule_version, missing}'`
Enter
Wait
Type `omniglass calc-rule state list outlets-read | jq -c '.owners[] | {owner, value, rule_version, missing}'`
Enter
Wait
