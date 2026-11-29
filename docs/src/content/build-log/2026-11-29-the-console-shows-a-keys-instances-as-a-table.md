---
title: "The console shows a key's instances as a table, missing rows dimmed (#2889)"
date: 2026-11-29
refs: [2889, 2877]
---

The tenth slice of the table-instances epic, ADR-2877's Consequences for the API reads and the console.

**The instance read.** `GET /components/{name}/instances` lists each key of a component read from a
table or declared with static instances (`name[x]`), on both lanes, `?key=` naming any one. A probe
key's per-endpoint instances and the platform's per-route figures stay in Vitals, by the architect's
ruling of 2026-11-29. Each live and missing instance
carries its latest value, who observed it (`source`, and every live observer in `sources`), and for a
table's row when a complete read last saw it, since when it is missing, its table's expiry and
`ends_at`; each key names its tables with their expiry, latest complete read and `stale_since`. Ended
instances are left out. It is gated by `component:read` and scoped as the property reads, and it
classifies each observed perspective through the owner-level reads' own walk and liveness test, so a
row it lists as live is one they reduce over. Until now only the metric read named an instance's
presence; a property's instances (the PDU's `outlet-state`) had no read but the samples history.

**The table.** A component's Overview draws each such key as an instance table: instance, value, last
observed and a sparkline (a state's last day as steps, a number's last hour), live rows first in
natural order, then the missing ones dimmed with the inboxes' sentence (*Missing since 02:02 PM. Ends Dec
6, 02:01 PM (7 days after last observed) unless it returns.*). A table whose reads are failing says so.
An operator with `component:update` ends a missing row from it behind a confirm; a viewer sees no
action. The key leaves the identity and vitals cards and the Metrics charts, so it is read only
there.

**The rule editor** offers a watched component's instances of the key it reads and stores a named one
as `instance == "N" && (...)`, the spelling the outlet migration wrote, opening such a rule back into
the instance and its comparison.

**Found on the way.** A run sample dropped its instance on the wire, so a poll preview of the PDU's
outlet walk showed four `outlet-state` samples with nothing to tell them apart; it now carries the
instance and the preview names each `outlet-state[3]`.

**Still ahead.** The simulated PoE switch's ports as instances (#2892).
