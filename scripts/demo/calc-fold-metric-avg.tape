# A calc rule folds a PDU's voltage into its mean over the last 30 days
#
# A fold input on a metric key binds one number (#3170, epic #3103). avg, sum, count, min, max, first,
# last and rate combine across hours: an observed series reads its hourly trends for the span's whole
# compacted hours and its samples for the rest, so a month's mean is exact and outlives the 14 days
# samples are kept. p50, p95, p99 and time_above read the samples alone, and a window past their
# retention is refused at write, naming the fold and the limit.

Type "# The conference room's PDU reports its mains voltage"
Enter
Wait
Type `p=hq-divisible-conference-1-power-1`
Enter
Wait
Hide
Type `demo_until 150 'omniglass component metric sample list "$p" voltage | jq -e "[.samples[] | select(.provenance == \"observed\")] | length > 0"'`
Enter
Wait@180s
Show

Type "# The PDU's mean voltage over the last 30 days"
Enter
Wait
Type `omniglass metric-type create --name voltage-month-avg --data-type float | jq -c '{name}'`
Enter
Wait
Type `omniglass calc-rule create --name voltage-month-avg --inputs '[{"alias":"v","key":"voltage","window":"last_30d","fold":"avg"}]' --reduce '{"expr":"v"}' --output-key voltage-month-avg | jq -c '.inputs[] | {alias, key, window, fold}'`
Enter
Wait
Type "# It computes where it is bound"
Enter
Wait
Type `omniglass calc-rule binding create voltage-month-avg --component "$p" | jq -c '{rule, address}'`
Enter
Wait

Type "# A percentile reads the samples alone: past their 14 days it is refused, naming the limit"
Enter
Wait
Type `omniglass calc-rule create --name voltage-month-p95 --inputs '[{"alias":"v","key":"voltage","window":"last_30d","fold":"p95"}]' --reduce '{"expr":"v"}' --output-key voltage-month-avg 2>&1 >/dev/null | sed '/^error:/,$d' | jq -r '.errors[0] | "\(.location): \(.message)"' || true`
Enter
Wait

Hide
Type `demo_until 30 'omniglass calc-rule state list voltage-month-avg | jq -e ".owners[0].value != null"'`
Enter
Wait@40s
Type "clear"
Enter
Wait
Show
Type "# The mean, the window's span, and the part of it the PDU's samples cover"
Enter
Wait
Type `omniglass calc-rule state list voltage-month-avg | jq -c '.owners[] | {owner, value, window_start, window_end, covered_from, covered_through}'`
Enter
Wait
