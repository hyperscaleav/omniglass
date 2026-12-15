---
title: Health
description: "How health is built: alarms move a component's and a system's health, a location takes the worst beneath it, decided by a pure function and recorded as transitions at the write that moved it."
sidebar:
  order: 201
---

**Health** is what a system, a location or a component is right now: `healthy`, `incomplete`,
`degraded` or `outage`. It is the one thing an operator reads first, and it answers two questions:
"is this working?" and "since when?". An endpoint's up or down is its **reachability**, an input to
health rather than a health of its own. To work with health in the console, see
[Work with an entity](/user-guide/fleet-setup/entities/) and [alarms](/user-guide/daily-work/alarms/); the alarms that drive it are
on [alarms and actions](/concepts/health-and-alarms/alarms-actions/).

Health is a first-class model, not a by-product of the rule engine. It is a chain where every link is
something an operator already declares, decided by a pure function, and recorded on the ordinary
sample pipeline so its history is as queryable as any other signal.

## The chain

```text
an alarm on a component
  -> the component's own health moves by the effect its severity level declares
     (none, degraded or outage)

an alarm on a system, raised by a system event rule
  (the shipped slot-outage and slot-degraded check every slot)
  -> the system's health moves by the effect its severity level declares
    -> a location takes the worst of the systems and locations under it
```

- An [alarm](/concepts/health-and-alarms/alarms-actions/#the-alarm-a-stateful-entity) moves its
  owner's health **wholesale**, by the `health_effect` of its
  [severity level](/concepts/health-and-alarms/alarms-actions/#severity-a-catalog-of-named-levels): `none` leaves the
  owner healthy (the alarm is still listed), `degraded` degrades it, `outage` takes it out. An
  alarm existing implies nothing beyond what its level declares.
- A component **satisfies** each [system slot](/concepts/fleet/core-entities/#system-slots-what-a-system-needs-filled)
  it is assigned to unless it has an open outage-level alarm. A degraded component still counts: severity is
  how loudly to tell somebody, not a second staffing threshold. The typed-slot guard (the component
  types a slot accepts, optionally pinned products) is checked once, at assignment, and plays no part in
  health.
- A **child system** in a slot of its parent (one that holds systems) satisfies it the same way: unless
  it has an open outage-level alarm. The parent counts the child's alarms, never its health, so health
  never moves health. A child in no slot moves nothing above it.
- A slot reaches its system's health only through an alarm. Two shipped rules check every slot:
  when fewer members satisfy it than its **quorum** and one put in is failing, `slot-outage` raises a
  `high` alarm on the system for a slot whose **impact** is `outage`, and `slot-degraded` a `warning`
  alarm for one whose impact is `degraded`. The system takes the worst of its open alarms; a location
  takes the worst across its subtree.

A component's health and a system's are made the same way, from their alarms
([ADR-3331](/developer/architecture/decisions/adr-3331/), amending
[ADR-0050](/developer/architecture/decisions/adr-0050/)).
A component that fills no slot still records its own health, and moves nothing above it.

### A system's health comes from its alarms

A system's health is the worst of its open alarms, plus `incomplete` for a slot short of parts that
were never put in. Every alarm on a system is raised by a
[system event rule](/admin-guide/catalog/standards/#system-event-rules) bound to the system, its
standard or the platform. The shipped [slot rules](/admin-guide/catalog/standards/#the-slot-rules-that-ship)
run once per slot and are bound at the platform, so every system has them; a standard or a system turns
one off or changes it with a binding override, as for any shipped rule.

A rule can say what counting slots never could. Some faults are true of no single box: the control
processor routes `hdmi1` to the projection slot while the projector sits on `hdmi3`, or the projector is
on, on the input the room's standard expects, and shows no picture. A rule raises such a fault **on the
system**, naming the slots and the members it evaluated in them. A rule can also read a slot as a whole
(the average of six temperature sensors, how many microphones still work) and the system's own values,
such as a calc rule's output on it, so "the lecture hall is too hot" is a system alarm too. No rule
reads `health` itself, by any path: a system's health is made from its alarms, so a rule that read it
would loop, and it is refused at save. The system's health report lists its own open alarms beside its
slots, each member named only where the reader can read it.

A slot alarm opens at the time its member failed (the newest change its rule read), never before its
root opened and never before the system's last alarm change, so a system's history reads in order.

### A component nothing has observed

"No active alarms" is two different facts. A component something has **observed** and found clean is
`healthy`. A component that **nothing has ever observed** reads **`unknown`** on its own reads, because
`healthy` there would be a false green: a device created a moment ago, behind an endpoint no outpost has
probed yet, has had no chance to be wrong (#1454).

A component counts as observed once an alarm was ever raised on it (a cleared one counts) or one of its
endpoints has delivered a batch of anything (its `last_seen` stamp). Until then the component's health
read, its alarm list, the Explore outline and a system's member list all say `unknown`, so no two
surfaces disagree about the same device. A recorded health always wins, since recording one means the
component was observed.

This `unknown` is a reading of those reads alone. It never enters the rollup, so an unobserved member
neither raises nor hides its system's health.

## Impact lives on the slot

`impact` is a column on `system_slot`: `outage`, `degraded` or `none`, defaulting to `degraded`. It
belongs to the slot, not to the alarm or the component, because the same broken device matters
differently in different slots: a dead confidence monitor is not a dead main display. The shipped slot
rules read it to choose which of them fires.

| impact | a failing slot means | use it for |
|---|---|---|
| `outage` | `slot-outage` raises a `high` alarm: the system is not working | a slot the room cannot run without |
| `degraded` | `slot-degraded` raises a `warning` alarm: the system works, worse | a slot that costs quality, not the meeting |
| `none` | nothing | a slot you track but do not depend on |

The shipped meeting-room templates (`meeting-room` and its sized variants) declare their **main display**
`outage`: a meeting room whose display is dark, unreachable or on the wrong input does not work, so the
room reads down rather than worse. Their other slots keep the default (#2736).

**Quorum is the redundancy knob.** A quorum of 1 with two components assigned tolerates one failure; a
quorum of 2 with two assigned fails the moment either goes out. Redundancy is the gap between
assigned and needed, with no separate vocabulary.

**One system can differ.** A system can override a slot's impact and quorum for itself alone, beside
its `expected_input`: setting one room's confidence monitor slot to `none` drops it from that room's slot
rules and from `incomplete`, and no other room. A quorum override must be between 1 and the slot's
capacity ([standards](/admin-guide/catalog/standards/#slots-what-a-conforming-system-needs-filled)).

## The four values

```text
healthy  <  incomplete  <  degraded  <  outage
```

The order gives "worst" a meaning. `outage`, not `down`: a device is down, a room has an outage
([ADR-0003](/developer/architecture/decisions/adr-0003/)).

**`incomplete` is a commissioning gap, not a fault.** A slot can be short of its quorum two ways. Its
assigned hardware can be failing, which is what `impact` describes and what an alarm fires for. Or the
hardware was never assigned, which no alarm will ever report, because nothing exists yet to alarm on. A
slot short for that second reason reads `incomplete`. Much of a real fleet is mid-commissioning for
months, and folding an empty slot into `outage` would paint it red and teach operators to ignore the
color. Ranked between `healthy` and `degraded`, a gap shows above a finished room and hides beneath
anything actually broken.

- A slot both under-assigned and partly failing reads both: its slot rule's alarm and `incomplete`,
  and the worse of the two wins.
- A slot whose impact is `none` reads `healthy` when empty: an absence that does not matter is not
  outstanding work.
- A slot inside a **choice** whose alternate did not win is not checked by the slot rules and never
  reads `incomplete`.

Health is not severity. Severity is how urgent an alarm is; health is what an entity is. A `high` alarm on
a component that fills no slot moves nothing above it.

## The rollup is a pure function

The judgement lives in `internal/health`, a package with no database access: storage resolves the
inputs (a system's open alarms with their effects and roots, its slots, assignments and choices) and
records the answer, and the package decides. Every subtle case is a unit test there.

Two defaults are deliberate safety calls pointing in opposite directions:

- An **unrecognized impact counts toward `incomplete`**, never as `none`: a bad value must not make an
  empty slot silently harmless.
- An **unrecognized recorded value reads `healthy`**: one stray row must not paint a fleet broken.

The rule behind both: fail loud about a judgement, fail quiet about a record. A system with no open
alarm and no short slot is `healthy` (nothing is claimed about it), and a quorum below one reads as one.

## Health is recorded as a transition

Health history has to be accurate to the transition: exactly when a system went from healthy to broken,
readable weeks later. So health is computed at the **write** that changed it and recorded only when it
changes.

The carrier already exists. Each component, system and location owns a `health` series on the
[property lane](/concepts/telemetry/properties/), which is transition-only by construction, written with
`provenance='calculated'` and `source_rule='health-rollup'` and read back along the
[owner arc](/concepts/fleet/core-entities/#ownership-the-exclusive-arc). There is no `health_history`
table: it would be a second, worse copy. An owner's first value is always recorded, even `healthy`, so
"healthy since we started watching" differs from "never evaluated".

One instance writes health history it did not derive: a throwaway lab seeded with `--health-history`
lands 30 days of past transitions (and the alarms that explain them) so it reads like a fleet that had been
running. Those rows carry `source='devseed'`, go before each owner's own record (never after or
over it, so the newest row is still the platform's own), and exist on no other instance
([ADR-2726](/developer/architecture/decisions/adr-2726/)).

Computing health on read would keep no history at all. Computing on read and writing the result through
is worse: the history looks real but is sampled by whoever opens a page, so a room that broke on Friday
night and was opened on Monday reads as breaking on Monday.

### Health carries its cause

Health is severity plus a structured **cause** (#3102,
[ADR-2895](/developer/architecture/decisions/adr-2895/)).
Each recorded transition gains `cause` and `root_alarm_id`: `impacted` when everything holding the owner at
its health is a [consequence of an upstream outage](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms),
`own` otherwise, and the root alarm it sits under (its id, the component read through it). A healthy row carries neither. The worst-wins order is
unchanged: a cause never moves a value, so an outage is an outage whoever caused it.

- **A component** is impacted when every active alarm at the level of its health is a consequence.
- **A system** is impacted when every open alarm holding it at its health is a consequence of a
  root **outside** the system. Outside means not on the system, not on a member of it (in a slot or
  not, so a PDU in the room that fills no slot is inside), not on a system inside it, and not on a
  member of one of those. A system alarm's roots are its failing members' roots, checked before a
  rule it [explains](/admin-guide/catalog/standards/#system-event-rules); a slot alarm is outside only
  when every failing member's root is. So a display down because a PDU outside the room went down
  reads `impacted`, and a second display dead on its own beside it makes the room `own`. An
  `incomplete` system with no alarm is `own`. The row names the root of the earliest-opened alarm
  holding the system, `own` or `impacted` alike; an alarm that is itself a root names itself.
- **A location** is impacted when every child at its health is.
- **A dependent rooted after its own alarm opened** (an outage adopting it, the delivery tick
  catching a race) is marked and recomputed by the rule sweep, so its transition lands a sweep later.
- **A change of cause is a transition.** The row is written when the value, the cause or the root
  changes, so the series says when an outage stopped being the switch's and became the room's own.

The reads carry it: `cause` and `root_alarm` on the health explanation and on each transition, the root
named only when the reader's `component:read` admits its component. The console reads **Outage ·
impacted by switch-1**, linked.

The stored shape is what service levels read ([#2607](#where-health-goes-next)), with no second
record: **experienced availability** is the share of a window an owner read `healthy`; **attributable
availability** is the share it read `healthy` or was `impacted` (what the owner's own team answers for);
**minutes lost by root** groups the non-healthy stretches by `root_alarm_id`, so one switch's outage is
charged once across every room it took down. Rows recorded before causes existed read `own`.

A system's experienced availability is computed today by a calc rule: a [system rule folding the
system's own `health`](/concepts/rules/calculations/#system-rules) over a standard window,
`time_in_state("healthy")` over `month`, writes the share as a calculated key on the system, recomputed
as the window rolls over. A component's is not computed (a component rule may not fold `health`,
[ADR-3171](/developer/architecture/decisions/adr-3171/)), nor is a location's
([#2607](https://github.com/hyperscaleav/omniglass/issues/2607)). Attributable availability and minutes
lost by root are not folds yet.

### Recomputed at the write, in its transaction

Every mutation that can move health recomputes it inside the caller's transaction, so the cause and the
health commit together or not at all:

| the write | why it can move health |
|---|---|
| raise or clear an alarm; change a severity level's health effect | a component's or a system's own health can flip, and a member's change marks its systems for their slot rules |
| an upstream outage explains an open alarm, or a consequence is promoted | a component's cause, and its owners', can flip |
| assign or unassign a component | a slot reaches or falls below its quorum, or becomes `incomplete` |
| declare or withdraw a slot | a system gains or loses a slot it can be short of |
| change a slot's quorum or impact, or one system's override of them | the same staffing crosses a different line |
| create a system | its opening health starts its history |
| change the standard a system conforms to | its inherited slot set is swapped, its staffing carried onto the slots that remain |
| move a system to another location | the contribution moves, so both locations recompute |
| move a location under another parent | its subtree's contribution moves, so both ancestor chains recompute |
| delete a system | the location it sat in may have just improved |

The location a system or a location **left** is named explicitly, because a recovery is a transition as real
as a failure. A location holding anything cannot be deleted, so a deletable location is empty and needs
no recompute. A component's product edit does not move health: the typed-slot guard is checked only at
assignment.

A **composite write** (a planned system with its slots and components, in one transaction) recomputes
once, before commit, over the union of what it touched. Recomputing per piece would record `incomplete`
and then `healthy` milliseconds apart for a system born empty and filled slot by slot: a transition nobody
could observe, since the write is atomic.

A missing trigger is a hole in the history. That is the honest cost of this design, and why the list is
enumerated in code rather than inferred.

### Owners lock by id, in one order

A recompute takes a transaction-scoped advisory lock on every owner it visits and holds it to commit, so
a concurrent recompute of the same owner reads this one's committed result. Two recomputes with
overlapping chains therefore contend, and what keeps contention from becoming deadlock is that both
visit owners in one order: **components, then systems, then locations, each ascending by id**. The key
is the id because names are unique only within their parent: two rooms under different buildings may
both be `415a`, and an order that can tie is no order at all.

The order holds inside one recompute, so **a transaction recomputes once**. A transaction that ran two
would take the second one's system lock after the first one's location lock, the reverse of every
other writer, and Postgres would stop one of the two with a deadlock. An evaluation batch that raises
alarms on several systems, an unassign that clears its member's alarm, and a change to a severity
level's health effect each used to recompute more than once. Each now collects every owner its writes
move and recomputes them together at its end, as a composite write does.

### A location rolls up from its children

A location's recorded health is the worst of its **direct children's recorded health**: the systems in
it and the locations under it, one latest row each.
That equals the worst over its whole subtree, because the rollup is worst-wins and each child location
already holds the worst of its own. A write pays for the chain it touches, not for the fleet under each
location. It holds only while every child is current, so a recompute locks its whole chain first, then
rolls it up bottom-up. The health reads still fold the subtree live, and the tests hold the recorded tree
equal to that fold after every kind of write.

### A read never writes

Healing on read would stamp the transition at read time, the very inaccuracy this model avoids. A
system's and a location's health reads serve the last recorded health, with its cause and root, so
every surface agrees with the history. A component's read computes the health it serves from the same
alarms it displays.

### Switching an upgraded install

A fresh install counts health from alarms from its first start. An install upgraded from a release
that counted slots switches once, when it is safe to. The upgrade marks every system with a slot of
impact other than `none` due for its rules, and the boot seed records when it first bound the slot
rules (`system_health_switch`). Until every mark made at or before that time is drained, health keeps
counting slots, so no system reads healthy before its slot rules have run. Then the server flips the
row to `alarms` and recomputes every system and location once. A mark made after that time does not
hold the switch up. At the switch, no component's row changes; a system's or a location's changes only
where the new cause rules or the named root say it should
([ADR-3331](/developer/architecture/decisions/adr-3331/)).

## Reading health

Health is read in two shapes, and which one a surface takes is a rule: **a list never pays for an
explanation it does not render**.

- **The explanation**, one owner at a time: `GET /systems/{name}/health`, `GET /locations/{name}/health`
  and `GET /components/{name}/health` (`omniglass component health get <name>` from the CLI). It is
  what a panel opens into, and it is expensive by design, because explaining is the job.
- **The bulk health**: `GET /systems:health` (`omniglass system health list` from the CLI) returns one `{system, health}` entry per system in the
  caller's read scope, in one statement whatever the fleet size, and is what a list paints its health
  column from (#653). A system with nothing recorded reads `healthy`, which is not a guess: health is
  written only on a transition, and a system that has never been recomputed has no open alarm. The
  console's `HealthBadge` takes a health from its caller and fetches only when nobody has one.

Every read is scope-injected, and an owner outside the caller's scope is a non-disclosing 404
([API](/developer/architecture/api/)).

**A system's explanation** carries its recorded health and a `reason` line naming the alarm holding
it and its slots ("alarm on slot room-mic: A slot has fewer working members than it needs"), or the
slots short of parts never put in ("slot room-mic is short 1 (never installed)"). It lists the system's
own open alarms, and every slot it needs filled as information: for each, who fills it, who is down and
on which alarm ("`mic-pod-2` went out on a `high` alarm raised at 14:02" tells the operator where to
walk), and whether it counts.
Each causing alarm carries `acknowledged`, `acknowledged_at` and `acknowledged_by`, so the system page's
Alarms box shows who has seen it and offers **Acknowledge** on the rest (#990); acknowledgement annotates
an alarm and never moves health
([acknowledgement](/concepts/health-and-alarms/alarms-actions/#acknowledgement-a-fact-about-a-person)).

It also lists `members`: every component bound into the system, with its own health, its open alarms and
the slot it fills, or `outside_slot`, and every child system filling one of its slots, with `kind`
`system` and its health by its own open alarms (what its slot counts). A child is listed only where the
reader's system read scope admits it. A member outside every slot is **shown, not rolled up**
([ADR-2459](/developer/architecture/decisions/adr-2459/)):
its alarms appear on the system so nothing is hidden, and they move nothing above the component.

The explanation names only what its reader may open. Every component it names, among the members and in
a slot's assigned components, the ones down and their alarms, is one the caller's component read scope
admits. A child system in a slot is named by the caller's system read scope the same way. The health, the reason and each slot's counts are the system's own, counted over every one
assigned, so they are the same for everyone who may read the system. A reader who cannot open the
component at fault sees its slot impaired with no name in `down`, and its `hidden` count says how many of those assigned the
reader may not open: a number, never a name or an id, so the console draws those occupants as "N not
visible to you" rather than as empty (#3021, #3033; the rule a
location's explanation follows for the systems beneath it).

**A location's explanation** is its health plus every system beneath it with its own health: a map, not
a duplicated explanation. The map follows the caller's system read scope, so it names exactly the
systems the caller can list and open, while the health is the same for everyone who may read the
location, folded over every system beneath it. **A component's** is the same envelope with no slots and no systems.

All three carry the **recorded transitions**, oldest first, one entry per change: the availability
strip's data and the answer to "since when". The range is `since` and `until` (RFC 3339), defaulting to
the last 30 days; `since` after `until` is a 400. `carried_in` is the health in force as the range
opened, on an explicit `since` and on the default window alike (#2735); only a whole-history read, which
has no start, carries none. `first_recorded_at` says when the owner was first recorded.

The console renders health as **HealthBadge**, **HealthHistory** and **AlarmsPanel** on the component,
system and location detail views. Healthy reads green, and a muted green in the outline, so it never
reads as the grey of an unknown health
([ADR-0154](/developer/architecture/decisions/adr-0154/)).

## Limits today

- **Stale and unmeasured members.** A stale or never-measured member does not show in its system's health: `unknown` is a reading on the component's own reads and never enters the rollup. Tracked in [#2608](https://github.com/hyperscaleav/omniglass/issues/2608).
- **No alarm belongs to a location.** An alarm is owned by a component or a system; a location's health comes only from the systems under it. Tracked in [#3659](https://github.com/hyperscaleav/omniglass/issues/3659).
- **No fleet top, service levels or KPIs.** The rollup ends at a top location. There is no `global` owner, no service level target (SLO, SLA) and no KPI set; availability over a window is a system rule's fold of experienced availability, with no attributable availability or minutes lost by root. Tracked in [#2607](https://github.com/hyperscaleav/omniglass/issues/2607).

Related: [core entities](/concepts/fleet/core-entities/#system-slots-what-a-system-needs-filled) for
slots, quorum and the typed-slot guard; [alarms and actions](/concepts/health-and-alarms/alarms-actions/) for what
raises an alarm; [metrics and properties](/concepts/telemetry/properties/) for the property lane;
[standards](/admin-guide/catalog/standards/) for the slots a standard declares.
