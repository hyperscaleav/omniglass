---
title: "A planned disruption holds the reachability fire, not the probe"
date: 2026-12-02
status: "Folded into [Alarms and actions](/concepts/health-and-alarms/alarms-actions/)"
summary: "While an endpoint's published gate holds a planned disruption (a disrupted reason naming a command, no refusal beside it), a rule on its endpoint-reachable does not fire: its streak waits and fires the moment the hold ends with the endpoint still down. The probe's downs still land. The server bounds the hold by its own record, the command's last delivery plus its type's hold_seconds. Other keys, other endpoints and a refusal are never held."
refs: [2927, 1651, 1648, 2915, 2895]
---

- **Date:** 2026-12-02 | **Status:** Folded into [Alarms and actions](/concepts/health-and-alarms/alarms-actions/) | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/#judged-as-samples-land), [commands](/concepts/telemetry/commands/#the-hold-set-follows-connections-and-hosts), [outposts](/concepts/collection/outposts/#implicit-reachability)
- **Decision:** (#2927) of the two fixes the ticket offered, the second: a held endpoint's
  reachability rule does not fire while the hold stands.
  1. **The hold is the gate the outpost publishes.** An endpoint is held while its latest
     observed `endpoint-rejection` carries a `disrupted` reason whose source names a command
     (`command-<id>`) and no refusal. That is the reason ADR-1651 added: it already lasts until the
     endpoint's own first up reading after the quiet, bounded by the hold backstop, so the first
     fix the ticket offered (make the hold last until the first up) was already built. The alarm
     came from the probe's downs after the quiet, which the gate rightly reads; the rule judged
     them with no knowledge of the hold.
  2. **What is held back: one fire.** A rule whose key is `endpoint-reachable`, on the instance
     naming the held endpoint, does not fire while held. Its streak is kept (continued, or begun
     at the receipt that made it due) and the sweep leaves it unclaimed, so once the hold ends with
     the endpoint still down it fires on the next reading or sweep, its sustain already served. A
     fire already in force stays; a clear is never held.
  3. **What is never held back.** A refusal beside the disruption (the device answered and
     refused: no boot explains it, so the alarm is not delayed to the backstop). **Amended (#4062):** a refused snmp or udp
     endpoint is sent nothing, so its down is a lost ping, which a boot does explain: the hold covers it
     ([ADR-4062](/developer/architecture/decisions/adr-4062/)). Every other key,
     the reachability probe's rung keys included (`tcp-open`, `endpoint-responsive`): an operator's
     rule on one judges as always. Every endpoint whose own gate holds no disruption, the PDU's
     among them. The downs themselves: they land, so the series and history say the device was
     dark.
  4. **The server bounds it.** A gate is the outpost's word and could outlive it (an outpost gone
     silent mid-hold leaves `disrupted` as its latest). The hold therefore also ends at the
     command's last delivery (`dispatched_at`, the server's clock) plus its type's
     `hold_seconds`: a device that never came back alarms by the backstop whatever the outpost
     last said. A command that is gone, or a type no longer disruptive, holds nothing.
- **Context:** found live in #2915: rebooting a PDU outlet held its fed endpoints, but the codec
  (40 s boot) and the video bar (30 s) each raised Reachability lost for 8 to 9 s, since
  set-outlet's 15 s quiet plus the rule's 15 s sustain ended before they were back.
- **Rejected:** suppressing the probe (or its down samples) for the whole hold: the gate needs the
  probe to see the device come back, and history would lose the outage; publishing a third
  reachability value (`held`) beside up and down: every reader of the key would learn it;
  raising the alarm and marking it consequential (#2895's correlation): that epic is for
  unplanned outages, and a planned one should page nobody, not page quietly.
- **Amended (#4175):** the `outlet-off` fire of the outlet a cycle names is held too, while the cycle's hold lasts
  ([ADR-4175](/developer/architecture/decisions/adr-4175/)).
