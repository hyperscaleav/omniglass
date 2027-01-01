---
title: Health
description: "How health is built: alarms move a component's and a system's health, a location takes the worst beneath it, decided by a pure function and recorded as transitions at the write that moved it."
sidebar:
  order: 201
---

**Health** is what a system, a location or a component is right now: `healthy`, `degraded` or
`outage`. It is the one thing an operator reads first, and it answers two questions:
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
  (the shipped rules pass the alarms of components and services up)
  -> the system's health moves by the effect its severity level declares
    -> a location takes the worst of the systems and locations under it
```

- An [alarm](/concepts/health-and-alarms/alarms-actions/#the-alarm-a-stateful-entity) moves its
  owner's health **wholesale**, by the `health_effect` of its
  [severity level](/concepts/health-and-alarms/alarms-actions/#severity-a-catalog-of-named-levels): `none` leaves the
  owner healthy (the alarm is still listed), `degraded` degrades it, `outage` takes it out. A Warning
  has the effect `none`, so a Warning changes no health, on a component or a system. An alarm existing
  implies nothing beyond what its level declares.
- A component in a [system slot](/concepts/fleet/core-entities/#system-slots-what-a-system-needs-filled)
  is **working** unless it has an open alarm that means outage, and **healthy** unless it has one that
  means outage or degraded. The typed-slot guard (the component types a slot accepts, optionally pinned
  products) is checked once, at assignment, and plays no part in health.
- A **system that fills a slot** (one that holds systems) is working and healthy the same
  way, by its own alarms. The parent counts the child's alarms, never its health, so health never moves
  health. A system in no slot moves nothing above it.
- A **service that fills a slot**, such as a meeting platform, fills it
  [through its link](/concepts/fleet/relationships/#how-a-service-fills-a-slot) and is no member of the system. It is
  working unless it has an open alarm that means outage, or it
  [no longer lists the system](/concepts/fleet/relationships/#when-a-service-stops-listing-something). One that never
  reported the system does not count as in the slot yet.
- A fault reaches its system's health only through an alarm on the system. The shipped rules pass
  component and service alarms up. The system takes the worst of its open alarms; a location takes the worst across
  its subtree.

A component's health and a system's are made the same way, from their alarms
([ADR-3331](/developer/architecture/decisions/adr-3331/), amending
[ADR-0050](/developer/architecture/decisions/adr-0050/)).

### A system's health comes from its alarms

A system's health is its worst open alarm, and `healthy` when no alarm on it affects health. Every alarm
on a system is raised by a [system event rule](/admin-guide/catalog/standards/#system-event-rules) bound
to the system, its standard or the platform. [Shipped rules](/admin-guide/catalog/standards/#the-rules-that-ship) are bound at the
platform, so every system has them. They raise an alarm for a fault in a component or a service the system needs, and a
Warning, which changes no health, for a slot with fewer components in it than its quorum.

A rule runs once for the system, not once for each slot, and opens at most one alarm. The alarm names
only the faults that raise it, so a dead spare in another slot is not named. A standard or a system turns
a shipped rule off or changes it, as for any shipped rule.

**A service has rules of its own.** Losing the meeting platform rarely stops an auditorium: people in it can
still show slides and be heard. So it degrades the system, where a dead projector takes it out. If a
system is no use without its platform, raise `service-outage` to High on its standard, and the displays' rules stay as
they were. A platform that is down reaches every system it serves, and each reads as impacted by it, under the one
alarm. A platform that works but drops one system degrades that system alone, and the trouble reads as the system's own.
The system's **Alarms** card says which: an outage is
under the platform's own alarm, and a drop names the platform on its line and in the message people get.
An outage never opens the second alarm: nobody can say whom a platform that is down still lists. For the same
reason, a drop that is already open waits. If the platform drops a system and then goes down, the system has both alarms,
and both are true. The drop clears once the platform is back and lists the system, or leaves the slot, or
another platform covers the slot. A service
that is only degraded moves no system
([ADR-3756](/developer/architecture/decisions/adr-3756/)).

A rule you write can say what counting components never could. Some faults are true of no single box:
the control processor routes `hdmi1` to the projection slot while the projector sits on `hdmi3`, or the
projector is on, on the input the system's standard expects, and shows no picture. A rule raises such a
fault **on the system**, naming the components it evaluated. A rule can also read a slot as a whole
(the average of six temperature sensors, how many microphones still work) and the system's own values,
such as a calc rule's output on it, so "the lecture hall is too hot" is a system alarm too. No rule
reads `health` itself, by any path: a system's health is made from its alarms, so a rule that read it
would loop, and it is refused at save. The system's health report lists its own open alarms beside its
slots. An alarm names a component it is about only where the reader can read it (the report's slots and
members still give its name and label, see [reading health](#reading-health)).

A system alarm opens at the time the newest change its rule read happened, never before its root opened
and never before the system's last alarm change, so a system's history reads in order. When someone's change
causes the alarm, it opens at the time of that change. If a spare covers a failed microphone for a week and
someone then takes the spare away, the system's alarm opens when the spare left, not a week ago.

### A component nothing has observed

"No active alarms" is two different facts. A component something has **observed** and found clean is
`healthy`. A component that **nothing has ever observed** reads **`unknown`** on its own reads, because
`healthy` there would be a false green: a device created a moment ago, behind an endpoint no outpost has
probed yet, has had no chance to be wrong (#1454).

A component counts as observed once an alarm was ever raised on it (a cleared one counts), one of its
endpoints has delivered a batch of anything (its `last_seen` stamp), or it has pushed its own data, as a
booking service does. Until then the component's health
read, its alarm list, the Explore outline and a system's member list all say `unknown`, so no two
surfaces disagree about the same device. A recorded health always wins, since recording one means the
component was observed.

This `unknown` is a reading of those reads alone. It never enters the rollup, so an unobserved member
neither raises nor hides its system's health.

## Quorum decides when a fault matters

A slot's **quorum** is how many working components it needs. It belongs to the slot, not to the alarm or
the component, because the same broken component matters differently in different slots: a dead second
microphone matters less than the only one. While a slot has its quorum, a fault in it shows on the
system's page and raises no alarm on the system, so a spare covers for it. Redundancy is the gap between
assigned and needed, with no separate vocabulary. This table is two microphones in one slot:

| A slot with two microphones | Quorum 1 | Quorum 2 |
|---|---|---|
| One High | No change | Outage |
| One Average | No change | Degraded |
| One High, one Average | Degraded | Outage |
| Both High | Outage | Outage |

- A **component in no slot always counts**, since nothing covers for it.
- **Quorum 0 makes a slot optional.** The system does not need it, so neither an empty slot nor a fault
  in it raises an alarm on the system. A quorum cannot be below 0 or above the slot's capacity.
- **One system can differ.** A system can override a slot's quorum for itself alone, beside its
  `expected_input` ([standards](/admin-guide/catalog/standards/#slots-what-a-conforming-system-needs-filled)).
- **"Dead, but only degraded."** The shipped rules read each component's alarm. To make one dead part only
  degrade its system, lower that component's alarm to Average, or make the slot optional and write a
  rule on the standard that raises Average.
- **A choice** holds slots in groups, called setups, and a system uses one of them. What is installed
  decides which: the setup with the most slots filled, working or not, then the one with the most working
  slots, then the one declared first. A fault never hands the choice to another setup, so a dead video bar
  is still how the system was built. A component in the setup not in use does not count, and its slots are
  not checked.

## The three values

```text
healthy  <  degraded  <  outage
```

The order gives "worst" a meaning. `outage`, not `down`: a component is down, a system has an outage
([ADR-0003](/developer/architecture/decisions/adr-0003/)).

**An unfilled slot is not a fault.** Much of a real fleet is mid-commissioning for months, and nothing
exists yet to alarm on in an empty slot. The `system-incomplete` rule raises a Warning for a slot with
fewer components in it than its quorum, and a Warning changes no health. It counts the components put in
a slot, working or not, so one broken component never raises both an incomplete alarm and an outage
alarm. A slot both under-assigned and partly failing shows both alarms, and health follows the fault.
Old health history can still show `incomplete`: systems recorded it before this rule existed, and those
rows read as they did.

Health is not severity. Severity is how urgent an alarm is; health is what an entity is. A `high` alarm
on a component in no slot takes its system down, because nothing covers for it.

## The rollup is a pure function

The decision lives in `internal/health`, a package with no database access: storage resolves the
inputs (a system's open alarms with their effects and roots, its slots, assignments and choices) and
records the answer, and the package decides. Every subtle case is a unit test there.

One default is a deliberate safety call: an **unrecognized recorded value reads `healthy`**, because one
stray row must not paint a fleet broken. A system with no open alarm that affects health is `healthy`
(nothing is claimed about it).

## Health is recorded as a transition

Health history has to be accurate to the transition: exactly when a system went from healthy to broken,
readable weeks later. So health is computed at the **write** that changed it and recorded only when it
changes.

Each change is one row: the time, the new health, and its [cause](#health-carries-its-cause). An owner's first
health is recorded too, even `healthy`, so "healthy since we started watching" differs from "never evaluated".

**Health history is kept for as long as its owner exists.** How a system did last year is a fair question, so no
retention window applies. The rows live in a table of their own, `health_transition`
([ADR-4170](/developer/architecture/decisions/adr-4170/)):

- **Who has rows.** Components and systems. A location has only the changes from before that table
  existed: nothing new is written for it.
- **The order never depends on a clock.** The database numbers the rows as they happen.
- **A stored time is never changed.** It is what the server's clock said, even if the clock was wrong. When the history
  is read, a row's time is the earliest one stored on it or on any later row of the same owner, so no stretch of time
  comes out negative. A change stored with a time in the future reads as happening when the next change did. A
  change stored too early pulls the ones before it back to its own time, until its time is corrected.
- **Deleting an owner deletes its history.**

The same write puts the same row on the [property lane](/concepts/telemetry/properties/), as a `health` series with
`provenance='calculated'` and `source_rule='health-rollup'`, in one transaction. A location's changes go only there.
The console, the API and the rules read that copy.

One instance writes health history it did not derive: a throwaway lab seeded with `--health-history`
lands 30 days of past transitions (and the alarms that explain them) so it reads like a fleet that had been
running. On the property lane those rows carry `source='devseed'`. In both places they go before each owner's own record (never after or
over it, so the newest row is still the platform's own), and exist on no other instance
([ADR-2726](/developer/architecture/decisions/adr-2726/)).

Computing health on read would keep no history at all. Computing on read and writing the result through
is worse: the history looks real but is sampled by whoever opens a page, so a system that broke on Friday
night and was opened on Monday reads as breaking on Monday.

### Health carries its cause

Health is severity plus a structured **cause** (#3102,
[ADR-2895](/developer/architecture/decisions/adr-2895/)).
Each recorded transition gains `cause` and `root_alarm_id`: `impacted` when everything holding the owner at
its health is [caused by an upstream outage](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms),
`own` otherwise, and the root alarm it sits under (its id, the component read through it). A healthy row carries neither. The worst-wins order is
unchanged: a cause never moves a value, so an outage is an outage whoever caused it.

- **A component** is impacted when every active alarm at the level of its health is a caused alarm. A
  display that stopped answering behind a dead switch reads `impacted`; give it a second alarm as severe that
  the switch did not cause, and it reads `own`.
- **A system** is impacted when every open alarm holding it at its health is caused by a
  root **outside** the system. For an alarm's cause, **inside** a system are its members (in a slot or not, so a PDU in the system
  that fills no slot is inside), the systems that fill its slots, the systems it is the parent of, and
  theirs, at any depth, with the members of all of them. So a failed amplifier in an audio system that fills
  a slot is the outer system's own trouble. A service that fills a slot is not a member, so its outage is
  from outside. This changes only the word, never whether a system is healthy: a child system that fills no slot
  moves nothing in the outer one's health. Health already recorded keeps its cause (`own`
  or `impacted`), and an open outage gets the right cause the next time its health is worked out.
  A system alarm is caused by an outside root only when every
  component alarm behind it has an outside root; otherwise it names the earliest inside root. So a display
  down because a PDU outside the system went down reads `impacted`, and a second display dead on its own
  beside it makes the system `own`, whichever failed first. The row names the root of the earliest-opened
  alarm holding the system, `own` or `impacted` alike; an alarm that is itself a root names itself.
- **A location** is impacted when every child at its health is.
- **A dependent rooted after its own alarm opened** (an outage adopting it, the delivery tick
  catching a race) is marked and recomputed by the rule sweep, so its transition lands a sweep later.
- **A change of cause is a transition.** The row is written when the value, the cause or the root
  changes, so the series says when an outage stopped being the switch's and became the system's own.

The reads carry it: `cause` and `root_alarm` on the health explanation and on each transition. A reader
whose `component:read` admits the root's component gets it in full; any other reader gets the
component's name and label alone, with no id
([ADR-3869](/developer/architecture/decisions/adr-3869/)). The console's header states the health only. **Alarms** names the root on each alarm's row, **caused
by switch-1**, as plain text, and the alarm's side panel links switch-1 when the reader can open it.

The stored shape is what service levels read ([#2607](#where-health-goes-next)): **experienced availability** is the share of a window an owner read `healthy`; **attributable
availability** is the share it read `healthy` or was `impacted` (what the owner's own team answers for);
**minutes lost by root** groups the non-healthy stretches by `root_alarm_id`, so one switch's outage is
charged once across every system it took down. Rows recorded before causes existed read `own`.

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
| raise or clear an alarm; change a severity level's health effect | a component's or a system's own health can flip, and a member's change marks its systems for the shipped rules |
| an upstream outage explains an open alarm, or a caused alarm is promoted | a component's cause, and its owners', can flip |
| assign or unassign a component | a slot reaches or falls below its quorum |
| make or end a service's link to a system | the slot it fills reaches or falls below its quorum |
| declare or withdraw a slot | a system gains or loses a slot it can be short of |
| change a slot's quorum, or one system's override of it | the same staffing crosses a different line |
| create a system | its opening health starts its history |
| change the standard a system conforms to | its inherited slot set is swapped, its staffing carried onto the slots that remain |
| move a system to another location, or inside another system or out of it | what each location counts can change, so the place it left and the place it is at recompute |
| add a system to another with no slot, or take it out | a location may start or stop counting the inner one |
| move a location under another parent | its subtree's contribution moves, so both ancestor chains recompute |
| delete a system | the location it sat in may have just improved |

The location a system or a location **left** is named explicitly, because a recovery is a transition as real
as a failure. A location holding anything cannot be deleted, so a deletable location is empty and needs
no recompute. A component's product edit does not move health: the typed-slot guard is checked only at
assignment.

A **composite write** (a planned system with its slots and components, in one transaction) recomputes
once, before commit, over the union of what it touched. Recomputing per piece would record a health
for a system born empty and then another milliseconds later as it fills slot by slot: a transition nobody
could observe, since the write is atomic.

A missing trigger is a hole in the history. That is the honest cost of this design, and why the list is
enumerated in code rather than inferred.

### Owners lock by id, in one order

A recompute takes a transaction-scoped advisory lock on every owner it visits and holds it to commit, so
a concurrent recompute of the same owner reads this one's committed result. Two recomputes with
overlapping chains therefore contend, and what keeps contention from becoming deadlock is that both
visit owners in one order: **components, then systems, then locations, each ascending by id**. The key
is the id because names are unique only within their parent: two locations under different parents may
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
already holds the worst of its own.

**A system inside another counts once.** A location counts a system placed there, unless a system around
it is at that same location: its parent, or a system it is in, in a slot or not. Then only the outer one
counts, so a fault the outer system rides through does not mark the location. An inner system the outer
one has no slot for then counts toward no location's health, though the location still lists it. An inner system at a
different location counts there. An outer system with no location of its own is where its parent is
([ADR-4061](/developer/architecture/decisions/adr-4061/)).

A write pays for the chain it touches, not for the fleet under each
location. It holds only while every child is current, so a recompute locks its whole chain first, then
rolls it up bottom-up. The health reads still fold the subtree live, and the tests hold the recorded tree
equal to that fold after every kind of write.

### A read never writes

Healing on read would stamp the transition at read time, the very inaccuracy this model avoids. A
system's and a location's health reads serve the last recorded health, with its cause and root, so
every surface agrees with the history. A component's read computes the health it serves from the same
alarms it displays.

### Switching an upgraded install

A fresh install gets its health from alarms from its first start. An upgraded install switches once, when
it is safe to. Until every system has been evaluated against the shipped rules, each system keeps the
health it last recorded (its health report says so in `reason`), so no system reads healthy by mistake
in between. Then the server recomputes every component, system and location once, in sets. The switch
waits at most 15 minutes after the rules are in place. A system that could not be evaluated by then keeps
its old health a little longer: the server names it in its log, and its health updates the first time its
rules run. The rest of the fleet does not wait for it.

A component's, system's or location's health changes only where the new rules say it should, for example
a Warning no longer degrades it, and a component in no slot now moves its system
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
- **The health of a few components**: `GET /components:health` (`omniglass component health list` from the CLI) returns
  one `{component, health}` entry for each `component` you name, up to 200 at once. One you may not read is left out. A
  component's Relationships tab reads it for the ones that are in no system, such as a platform.

Every read is scope-injected, and an owner outside the caller's scope is a non-disclosing 404
([API](/developer/architecture/api/)).

**A system's explanation** carries its recorded health and a `reason` line naming the alarm holding
it and the slots behind it ("alarm on slot room-mic: A component this system needs is down"). It lists the
system's own open alarms, the Warnings among them, and every slot it needs filled as information: for
each, who fills it, who is down and on which alarm ("`mic-pod-2` went out on a `high` alarm raised at
14:02" tells the operator where to walk), and its quorum (0 for an optional slot). A slot is information
only: a fault in a slot that still has its quorum shows there and raises no alarm on the system.
Each causing alarm carries `acknowledged`, `acknowledged_at` and `acknowledged_by`, so the system page's
Alarms box shows who has seen it and offers **Acknowledge** on the rest (#990); acknowledgement annotates
an alarm and never moves health
([acknowledgement](/concepts/health-and-alarms/alarms-actions/#acknowledgement-a-fact-about-a-person)).

It also lists `members`: every component bound into the system, with its own health, its open alarms and
the slot it fills, or `outside_slot`, and every system filling one of its slots, with `kind`
`system` and its health by its own open alarms (what its slot counts). A child is in this list only where the
reader's system read scope admits it; one it does not is named under its slot's `unopened_occupants`. A member outside every slot **counts**: nothing covers for it, so
an alarm on it that means outage or degraded raises an alarm on the system
([ADR-2459](/developer/architecture/decisions/adr-2459/)).

The explanation gives ids, health and alarms only for what its reader may open, by the caller's
component read scope for components and system read scope for systems. The health, the reason and each
slot's counts are the system's own, counted over every one assigned, so they are the same for everyone
who may read the system. A service in a slot is the exception: it is
listed apart, under the slot's `services`, by its name and label for every reader, with its id and its
own health only for one who may read it. A reader who cannot open a
component at fault sees the slot short with no name in `down`. Who fills the slot, and which loose
members there are, is still listed: each one the reader cannot open is its name and label alone, in the
slot's `unopened_occupants` or the report's `unopened_members`
([ADR-4472](/developer/architecture/decisions/adr-4472/)). The root that caused
the system's health is named to every reader too: `root_alarm` names that component by name and label alone, with no id, so the
reader sees what is hurting the system
([ADR-3869](/developer/architecture/decisions/adr-3869/)).

**A location's explanation** is its health plus every system beneath it with its own health: a map, not
a duplicated explanation. The map follows the caller's system read scope, so it names exactly the
systems the caller can list and open, while the health is the same for everyone who may read the
location, folded over every system it counts beneath it. A system inside another is still listed with its
own health. **A component's** is the same envelope with no slots and no systems.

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

- **A saved `own` or `impacted` can be old for an outer system.** Changing what is inside a system further down does not work out the outer systems' health again, so their saved cause stays until something else does. Tracked in [#4552](https://github.com/hyperscaleav/omniglass/issues/4552).
- **Pages and the API show 90 days of history.** They read the copy on the property lane, which keeps changes for `retention.property_days`, 90 days by default. The older changes are kept, but nothing shows them. Tracked in [#4171](https://github.com/hyperscaleav/omniglass/issues/4171).
- **A half-built system reads healthy.** A system with empty slots reads `healthy` while the Warning from `system-incomplete` is open, and the Warning can notify anyone who asked to hear about Warnings. A "not in service" state will stop that. Tracked in [#3648](https://github.com/hyperscaleav/omniglass/issues/3648).
- **Stale and unmeasured members.** A stale or never-measured member does not show in its system's health: `unknown` is a reading on the component's own reads and never enters the rollup. Tracked in [#2608](https://github.com/hyperscaleav/omniglass/issues/2608).
- **No alarm belongs to a location.** An alarm is owned by a component or a system; a location's health comes only from the systems under it. Tracked in [#3659](https://github.com/hyperscaleav/omniglass/issues/3659).
- **No fleet top, service levels or KPIs.** The rollup ends at a top location. There is no `global` owner, no service level target (SLO, SLA) and no KPI set; availability over a window is a system rule's fold of experienced availability, with no attributable availability or minutes lost by root. Tracked in [#2607](https://github.com/hyperscaleav/omniglass/issues/2607).

Related: [core entities](/concepts/fleet/core-entities/#system-slots-what-a-system-needs-filled) for
slots, quorum and the typed-slot guard; [alarms and actions](/concepts/health-and-alarms/alarms-actions/) for what
raises an alarm; [metrics and properties](/concepts/telemetry/properties/) for the property lane;
[standards](/admin-guide/catalog/standards/) for the slots a standard declares.
