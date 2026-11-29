---
title: "set-outlet replaces the outlet commands, settling on the PDU's walk (#2891)"
date: 2026-11-29
refs: [2891, 2877]
---

Part of the table-instances epic's PDU slice, by the architect's rulings of 2026-11-29. **A command
type says where its intended value comes from.** A `value_param` names the param that carries it and
an `intended_value` is one value every issue opens; the two are exclusive, each needs a target, and
each is held to the target's schema on the create, the seed and a patch's merged row, so an issue
can never intend a value its target refuses. A body value beside either is a 422, and the console's
issue form offers no value control for such a type.

**A disruptive type can hold only for some values.** `disruptive_when` (`{param, in}`) names a
required param and the values of it that hold: a delivery whose param is another value carries no
hold, and a disruptive type without one holds on every issue as before.

**BREAKING CHANGE: `set-outlet` replaces `outlet-off` and `outlet-on`.** `{"outlet": N, "state":
"on" | "off"}` intends the state at `outlet-state[N]`, is switched over the PDU's http API and
settles when its snmp walk reads the outlet in that state; `off` holds what the outlet feeds and
`on` holds nothing, and on an outlet the walk no longer finds it times out naming it. A one-time
migration (`20261129164424`) rewrote every issued `outlet-off` and `outlet-on` to `set-outlet` with
the state it switched to, keeping its id and history and auditing the rewrite, then deleted the two
types, except where an operator's own driver still binds one, which keeps it and its commands; the
boot seed no longer ships them.

**A reboot cycles an outlet and settles only on the cycle.** A command type's `settle_after_seconds`
counts an observation only once a complete table read confirms the instance at or after issue plus
the delay, since a property is stored only when it changes; it is refused on a target no driver reads
as a table. A `value_map` maps a value param's value to the value it intends, one it must be seen
passing through since issue, and its own delay: `set-outlet`'s `reboot` intends `on` through `off`
after 10 s and holds like `off`. The simulated PDU cuts a rebooted outlet and brings it back on after
its declared 5 s delay. A reboot never settles on the outlet's reading from before it; one whose off
the walk missed (a walk slower than the cycle) times out saying so.
