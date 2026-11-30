---
title: "A command names its instance through a declared param, and settles on it from any endpoint (#2890)"
date: 2026-11-29
refs: [2890, 2877]
---

The eighth slice of the table-instances epic, ADR-2877 point 9. **A command type that acts on one
value of many names the param that carries it.** `instance_param` sits on the command type beside
`power_outlet_param`, and it must be a param the type's params schema declares and requires, typed
a string or an integer; the create, the patch (checked on the merged row, so a schema edit that
drops the param is refused) and the seed refuse anything else, naming the param.

**The param is the one way to name the instance.** An issue of such a type records the command, its
caused event and its intended value at the instance the param names (relay 3 is instance `3`), and
one that also sends `instance` is refused with a 422 saying where the instance goes. The issue route
now answers with the settlement of the instance the command was recorded at, where before it read
the instance the body sent.

**It settles on that instance from whichever endpoint reads it.** A command switched over the
endpoint whose driver binds it is judged on the named instance's observed series from any source,
so a relay switched over http settles when a line-protocol endpoint reads that relay, through the
real bus, and a reading of another relay leaves it issued. The shipped `outlet-off` and `outlet-on`
declare `outlet`, so their switches are recorded at the outlet's instance, ready for the outlets to
collect as `outlet-state` instances (#2891).

**A missing instance's last reading is not evidence.** By the architect's ruling of 2026-11-29, a
command on a table row a complete read no longer sees is still issued and delivered, but only a
live instance counts toward settlement: the named instance is judged on its newest live reading,
so a fan that went missing reading 1400 rpm does not settle a command to set it to 1400. Past its
window, at once for a zero window, the command times out saying which instance is missing and
since when, or when it ended.

**Still ahead.** The PDU's outlets as instances (#2891) and the console's instance table (#2889).
