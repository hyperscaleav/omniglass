---
title: "A refused snmp or udp port reads port closed, not no answer (#2567)"
date: 2026-12-02
refs: [2567, 2402, 2296]
---

A udp or snmp endpoint whose port answered ICMP port-unreachable read "no answer" on the pill, the
collection badge and the rung hint, because the reason the outpost classified (`refused` or
`timeout`) rode the sample only as a label and was never stored. The datagram request rungs now land a
new text property, `endpoint-responsive-reason`, beside `endpoint-responsive` (outpost-only, seeded),
the reachability read serves it as `responsive.reason`, and the console reads `refused` as the
affirmative **port closed** and `timeout` as **no answer**. A reading stored before the outpost wrote a
reason still reads no answer. The unreachable streak and the verdict are unchanged.
