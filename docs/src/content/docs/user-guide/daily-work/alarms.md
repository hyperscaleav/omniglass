---
title: Alarms
description: "An alarm's life on a component (raise, acknowledge, snooze, clear), how health rolls up from it to a system and a location, and the loop end to end."
sidebar:
  order: 201
---

An **alarm** says what is wrong with one component. **Health** is what that means for the systems the
component serves and the locations above them. This page follows an alarm from raise to clear, then
follows its effect up the fleet.

## Alarms on a component

An **alarm** says what is wrong with **one component**. The component's **Alarms** panel lists the
active ones newest first, with a **Recently cleared** group beneath them: what is wrong now on top,
what was wrong underneath.

Raising one takes two things:

- a **severity**: one of the severity levels, listed with their rank, color and effect under **Catalog,
  under Actions: Severity** (the [rules guide](/admin-guide/automation/rules/#severity-levels) renders the shipped
  set, and an admin can add more between them on that page). Every alarm wears its level's label in its color. This is how loudly to treat it, and it sets the
  **component's own** health: an alarm at a level marked degraded (Average) degrades it, one marked outage
  (High, Disaster) takes it out, and an Info or Warning alarm shows without changing its health. A
  component with an alarm that means outage stops counting as working in the slot it fills, and one with an
  alarm that means outage or degraded stops counting as healthy, so a quiet issue does not short-staff
  a system on its own;
- a **message**, for whoever reads it later. Write it for the person who finds this at 8am, not for you.

**Not every alarm is raised by hand.** An [event rule](/admin-guide/automation/rules/) raises and clears its
own as telemetry lands: its side panel says **Raised by rule** and names it, and the rule clears it
when the rule clears (the official reachability rule does this for every endpoint that stops
answering). You acknowledge it like any other. Clearing it by hand works too, and **a hand clear of a
rule's alarm holds until the rule clears and fires again**, whatever the input: a rule acts on
transitions, not on each sample, so a metric still reading over its threshold on every poll does
not reopen it. The rule still counts itself as firing there (the firing and the events it wrote
are untouched); once the value recovers the rule clears, and if it fires again later it raises
a new alarm. Fix the fault rather than clearing its alarm.

**Clearing keeps the row.** The alarm moves to the history with the time it was cleared, so what was wrong
and when survives the fix. Clearing one twice is a plain miss rather than a silent success.

Both writes take effect immediately and completely: the system's health, the location above it, and the
recorded history all move in the same transaction as the alarm. There is no wait and no refresh cycle.

### Acknowledging: saying you have seen it

**Acknowledging an alarm records that a human has looked at it, and changes nothing else.** The alarm
stays exactly as raised as it was, the component stays exactly as broken, and no health moves.
Acknowledging is not fixing; clearing is.

That is why the two are independent, and the panel shows both facts at once:

- an alarm nobody has looked at carries an **unacknowledged** chip, and the panel header counts them,
  so the queue you actually work (raised, and nobody on it) is visible without opening each one;
- an acknowledged alarm names **who** looked and **when**, and stays in the active list, because it
  is still broken;
- a cleared alarm that was **never acknowledged** says so in the history: it came and went with
  nobody looking, which is worth spotting later.

Wherever alarms are listed (the **Alarms** box on a component's or a system's page, and the Alarms page),
each one is a single line: its severity, what is wrong, what it is on, how long ago it was raised, and
**Acknowledge** (the eye) and **Snooze** (the moon). Click the line to open the alarm in a side panel. The
panel has the message in full, every button by name, the rule that raised it, what caused it, and its
timeline. On a phone an alarm takes two lines and has no buttons of its own: tap it, and they are in the
panel. A button you may not use is not there.

On the Alarms page, the name of what an alarm is on has a small icon before it. A single box (in amber)
means a **component**. Three boxes stacked together (in blue) means a **system**, a group of components. The shapes differ, so
you can tell them apart without the color. A screen reader says "System" or "Component".

The **Acknowledge** button beside an active alarm acknowledges it. Unlike raising and clearing, it is
available **without entering edit mode**: edit mode guards this component's own data, and an
acknowledgement writes none of it. It needs the `alarm:acknowledge` permission, which the
**Operator** role carries; a viewer sees the indicator and gets no button.

Acknowledging twice is harmless. The first person and the first time are what the alarm keeps, so a
second click (or a colleague reaching it a moment after you) changes nothing and is not an error.
There is no un-acknowledge.

### Snoozing: silencing a noisy alarm for a while

**Snoozing stops the people an alarm notifies from being told about it, for a bounded time.** It is
for the alarm that flaps or that you are already working on: **Snooze** beside the alarm (in the
**Alarms** box of a component or a system, in the system blade, and the alarms panel, active or recently cleared) offers 15 minutes, 1 hour, 4 hours
or 24 hours. While it holds, every notification about that alarm, a raise or a clear, on a
webhook, by email or in an inbox, is recorded instead of sent, and each one stays on the alarm's
timeline reading **snoozed**, with the reason. The alarm wears a **snoozed until** chip naming the time, and its tooltip
names who snoozed it.

A snooze belongs to the alarm's **identity** (its component and dedup key), not to one alarm row: when
the alarm clears and is raised again, the new alarm is snoozed too, until the deadline. Another alarm on
the same component is not affected. When the snooze ends, by its deadline or by **Unsnooze**, and the
alarm is still raised, the people its rules reach are told again; an alarm that cleared meanwhile gets nothing.

It is not acknowledging (nobody is recorded as having looked), not [opting out](/admin-guide/automation/notifications/)
(that silences only you), and not pausing an action rule (that silences a rule for every alarm). It
changes nothing about the alarm itself: the component stays exactly as broken, and an unacknowledged
alarm stays in the queue. It needs the `alarm:snooze` permission, which the **Operator** role carries;
a viewer sees the chip and gets no button.

```bash
omniglass component alarm snooze display-1 <alarm-id> --duration 1h
omniglass component alarm unsnooze display-1 <alarm-id>
```

Over the CLI or the API a snooze takes any duration from `1m` to `7d`, run from now; longer is refused
(a 422), since that is a maintenance window or a paused rule. It may be set from any row of the alarm,
a cleared one included (silencing one that has just cleared is the usual case for a flapping alarm), and
is not ended by a clear. Snoozing again replaces the deadline; unsnoozing an alarm that is not snoozed
changes nothing and is not an error.

### Reading an alarm's timeline

Click an alarm to open it, and its **Timeline** is at the bottom of the side panel: everything recorded
about it, oldest first. An **event** line is what a rule saw (its
`rule-fired` when it fired and raised the alarm, its `rule-cleared`
when it cleared and resolved it), named by the rule and the endpoint, and it is also how a rule's own raise and clear read; an **audit** line is what a person
did to the alarm (raised by hand, acknowledged, cleared, snoozed, unsnoozed, or an alarm opened or cleared by a rule edit) and who did it by
name, or what the platform did on its own (a hold or resume of an instance that went missing). A **notify** line is a notification the alarm's raise or clear queued, read as a
status row: its target, how its delivery stands (**on its way**, **sent**, **failed** with the
receiver's answer and a **Retry**, or **snoozed** with the snooze's reason), and the **action rule**
that queued it. A hand-raised alarm's timeline shows the raise and the
clear as audit lines. The component's own Timeline shows them as events.

The alarms panel on a component's **Configure** tab, and each open alarm in a rule's blade on the Event
rules page, have a **clock** button instead. It opens the same timeline under the alarm. Click it again
to fold the timeline away; any number can be open at once.

From the CLI: `omniglass component alarm list <name> [--include-cleared] [--unacknowledged]`,
`omniglass component alarm create <name> --severity <level> --message <text>`,
`omniglass component alarm acknowledge <name> <id>`, `omniglass component alarm timeline <name> <id>`, and
`omniglass component alarm delete <name> <id>`.

### Troubleshooting an alarm with omnibot

Open an alarm and click **Ask omnibot** in its side panel (in the alarms panel on the **Configure** tab it
is the **bot** button). It asks
[omnibot](/developer/integration/agents/#omnibot-in-the-console) to troubleshoot it: the panel opens and runs the
triage-alarm skill the server ships on that alarm, in a new conversation of its own: an earlier
conversation stays stored and the triage does not run on top of it. Omnibot is handed the alarm **by reference**, its
component and the rule that raised it (or, for a hand-raised alarm, when it was raised), never the
message or anything else on the screen, and it reads the component, its alarms and its reachability
itself, under your grants. It says whether the alarm is still true, the likely cause with its
evidence, and one next step, and changes nothing until you agree: any write it proposes waits on your
[agent policy](/developer/integration/agents/#what-an-agent-may-do) like every other. It needs the
`assistant:use` permission; without it there is no button. A system's own alarm has none, since it is on
no component.

::screenshot{#alarm-troubleshoot}

## The alarm queue

**Alarms** in the sidebar is the fleet's alarm queue: every active alarm on the components you can read, one
line each, the worst severity first and the newest first within a severity. Each line says what is wrong,
the **component** it is on, the **system** that component is in (or its **location**, with the locations
above it, when it is in none), and how long ago it was **raised** (hover for the exact time). The eye turns into a mark once
somebody has acknowledged the alarm (hover for who and when), and a snoozed one wears a **snoozed** chip
(hover for until when). It is the page to triage from, so an operator does not open a component at a time. Click a line to
open the alarm in the side panel, the same one a component's and a system's page open. Opened from here, the
panel's **Location** names every location above the alarm, up to the top. One you may not open is plain text. A
component inside another, with no location of its own, is where the outer one is.

::screenshot{#alarm-queue}

**Filter it** with the chips above the list: **severity** (one level or several), **location** (the named
location and everything below it), **ack** (yes or no) and **snoozed** (yes or no). The filter is the
address: `/alarms?state=active&severity=disaster,high&ack=no` is the unacknowledged Disaster and High
alarms, and a link to it opens the same queue (it is also how the page is handed to omnibot, as its route and
filter, never a uuid). A bare word filters the loaded rows by component, system or message.

**Work it from the line.** **Acknowledge** and **Snooze** (or **Unsnooze**) are on the line; **Ask omnibot**
and **Send command** are in the side panel. Each needs its permission (`alarm:acknowledge`,
`alarm:snooze`, `assistant:use`, `command:issue`); a viewer sees the state of every alarm and no buttons. The queue reads
again the moment you act, and otherwise every few seconds, so another operator's acknowledgement shows
without a reload. It is a poll, not a stream: nothing pushes alarm transitions yet.

The queue loads 100 alarms and offers **Load 100 more** below them, so a storm of a thousand pages instead
of cutting off. The same read is `GET /alarms` (`omniglass alarm list`, with `--severity`, `--location`,
`--acknowledged`, `--snoozed` and `--page-token`), and is scoped the same way: an alarm on a component
you cannot read is never named. Acknowledging many at once is not built yet.

### One outage, not a storm

When a network switch or a PDU fails, everything that depends on it stops answering too, and a display fed
by a dead video server has no signal. One failure can fill the page. So what an alarm **caused** is folded under it: the switch's line says
**caused 20 alarms**, and you see one line, not twenty-one.
The count under the list still holds every one of them, so it says how many are folded away:
**21 active, 20 folded under a cause**.

Click **caused 20 alarms** to open the group. It opens as a card, with a line from the cause down to each
alarm it caused. When one of them is more severe than the cause, its severity shows beside the count, so a
fold never hides something worse. Nothing is lost: each caused alarm keeps its own timeline,
acknowledgement and snooze. Acknowledging or snoozing the cause does not touch the others.

What changes is who is told. If you can open the cause, you are not told about what it caused: the switch
pages once, and the caused alarm's timeline shows your notification as **held back**: written down, never
sent. If you cannot open the cause, you still hear about your own component or system, and the message ends
with **Caused by** and the cause's name
([who is told](/concepts/health-and-alarms/alarms-actions/#who-is-told-about-a-caused-alarm)). Its side panel
says what **caused** it, with a link to the component and the
[correlation rule](/admin-guide/automation/rules/#correlation-rules) it went through. If you may not open that component, it names it
as plain text, by its label (its name when it has none), with no link: you see what is hurting your system without seeing
the rest of that component. An alarm whose cause is not on the page (filtered out, or past
the lines loaded) is listed after the rest.

Deal with the cause first. When the switch's alarm clears, a caused alarm whose component came back with it
closes quietly. One still failing once its rule's own sustain has run since the switch came back is
**promoted**: it becomes an alarm of its own, notifies then, and its timeline shows the notification it sends. A switch port works
the same way: pull the cable under a codec and the switch raises one **Port link down** alarm about that
port (a shipped rule, only for ports something is connected to), and that alarm caused the codec's.
The console, the API and the docs all call such an alarm a **caused alarm**.

**What counts as a cause.** Omniglass says one alarm caused another only when it knows how. Each
way is a [correlation rule](/admin-guide/automation/rules/#correlation-rules) an admin can switch off or add to (a change is for new alarms, unless they include the open ones), and each
follows what the components are [connected to](/user-guide/basics/fleet/) or run on. For example:

- A component stops answering, so what depends on it for its network, its power or its host stops answering.
- A switch port goes dark, so what is plugged into that port stops answering.
- A component stops answering because of something else, such as a power strip that lost power, so the switch
  port it is plugged into goes dark.
- A component stops answering, so what it sends a picture or sound to has no signal. A control link does not count.

To learn why an open alarm was not grouped, open it and then **Not grouped**. Each rule about its event
says the first thing that did not fit.

Some events belong together without one causing the other. An alarm that a **Related to** rule linked lists
them under **Related events**, apart from **Caused by**. Nothing is grouped or held back, and both alarms still notify. Where you cannot open the other
end, you see the name of its component or system and nothing else.

Every other alarm keeps its own line and is sent as usual. A worn lamp on a display behind a dead switch is
still a worn lamp, and you are told. So is an alarm that opened more than five minutes before the outage: it was
already wrong. So is one that opened more than ten minutes after it: something else happened. The full list, with the values each rule reads, is in
[alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms).

### A system's own alarm

A [system event rule](/admin-guide/catalog/standards/#system-event-rules) evaluates a system as a whole,
and the alarm it opens is **the system's**, not a component's. Its line in the queue names the system, with
**system** where a component's alarm names the system it is in. Its side panel names the faults behind it
with their slots, for example **projection (Main Projector)** and **control-system (Room Controller)**, each a link where you may
open it. A component you may not read is left out and its slot still named; a service, such as a meeting platform, is always named. It names only the faults that raise it, so a dead spare in another slot is not named. The rule that raised it is named and linked to **Event rules**, which lists both
tiers: a component event rule, or a system event rule (**Raised by system rule** in the side panel), its
blade open where its bindings and a preview sit. **Acknowledge** and **Snooze** act on the system's
alarm; there is no omnibot or command button on it, since it has no component, and its panel shows the
system and the slots in place of a component timeline.

On the system's page the same alarm is in the **Alarms** box, on **This system**. The line ends with what the alarm is
about: **A service this system needs no longer lists it on UCC Platform**. The message people are sent names the service too. When something in the
system caused it, or a service it needs did, it is folded under its cause like any other: a routing mismatch and the no-picture alarm
it explains read as **Routing mismatch**, **caused 1 alarm**.

### Cleared alarms and how long each lasted

The queue shows what is wrong now. To read what was wrong, switch the **Open / Cleared / All** control
above the list to **Cleared**: every alarm that has cleared, with how long ago it **Cleared** and how long
it **Lasted**, so "that display went dark yesterday, for how long?" is a line, not a hunt through components.
**All** shows both, with **Raised** as well, and an alarm that is still open says **open** under Cleared.
Click **Lasted** to sort the long ones to the top. The state is in the address
(`/alarms?state=cleared`), alongside the filters, so a link to it opens the same history. A cleared alarm opens
the same side panel, with its timeline, when it was raised and cleared, and how long it lasted; it has nothing left to acknowledge,
but a snooze still applies.

A component's own **Recently cleared** list and a system's Timeline say the same, "lasted 12m", in the same
words. It is one formatter everywhere, the coarsest two units (45s, 12m, 3h 12m, 2d 2h).

Over the API it is `GET /alarms?state=cleared` (`omniglass alarm list --state cleared`), with the state parameter one of
`active` (the default), `cleared` or `all`, and `since` and `until` (RFC 3339) bounding the **overlap** of an
alarm's raised-to-cleared interval with the range: an alarm raised before `since` and still open in the range
is included, one cleared before `since` or raised after `until` is not, and `since` after `until` is a 400. Permission and scope are unchanged: you only read the
history of components you can read. The history is kept; nothing prunes it.

::walkthrough{#find-a-cleared-alarm}

## Health on a system or location

A **system** and a **location** each carry a **health**, shown as a badge on its detail view and in
the outline:

| health | means |
|---|---|
| **healthy** | no open alarm on it affects health |
| **degraded** | it is working, worse |
| **outage** | it is not working |

**Impacted, not its own.** The health reads **outage** in a header, and each alarm in **Alarms** says
**caused by switch-1** when that upstream's outage caused it, and for a system that upstream is outside
it: the system is out, and the fix is the switch, not the system. A cause you may not open shows as its
name, with no link. A system
with a fault of its own besides, or whose switch or PDU is a member of the system, reads its health
without it, as its own. Each alarm's side panel names its cause the same way: **Caused by: Reachability
lost on switch-1**.

**A slot with nothing in it is not a fault.** A slot short because nobody has put the hardware in yet
raises a **Warning** on the system, and a Warning changes no health. A system mid-installation shows the
Warning and reads healthy, because during a rollout most of your fleet is in that state and you need to
see past it to the systems that are broken. Older history can still show **incomplete**, from before
the Warning replaced it.

A location's health is the **worst** of every system placed anywhere beneath it, so a top-level location reads red
when one system anywhere beneath it is out. It lists only the systems you can open, so when your access
reaches the location but not the system at fault, the location reads worse than every system it lists. A system's health is the worst of its **own open alarms**.
The **Alarms** card on its page lists them, each with its slot and under the alarm that caused it. [Shipped rules](/admin-guide/catalog/standards/#the-rules-that-ship) raise those alarms. A fault in a slot matters only when
the slot has fewer working components than its quorum, so a spare covers for a failure: a High or Disaster
alarm on a component then raises a High alarm on the system (**outage**), and an Average alarm raises an
Average one (**degraded**). A service the system needs, such as a meeting platform, raises an Average one
(**degraded**) when it is down or no longer lists the system. A component in the system that fills **no slot** always counts, since nothing
covers for it. A slot with fewer components in it than its quorum raises a Warning, which changes no
health. A system-level rule such as "more than one microphone has failed" or "the lecture hall
is too hot" is a [system event rule](/admin-guide/catalog/standards/#system-event-rules) somebody writes
over the system's members or its own values; its alarm sits on the system and names the
members behind it.

**The system's view is the answer to "why".** A bare "degraded" gives you nothing to do, so the
view names the chain instead: under its Uptime, **Alarms** opens its Overview, each alarm naming its slot and the down
component behind it, and the component rows beneath carry the arithmetic. Read together they are this
chain:

```text
alarm on mic-pod-2 (high, "no audio on channel 1")
  -> mic-pod-2 is down (its own health, from the alarm)
    -> slot room-mic needs 2, and only 1 assigned component still works
      -> component-outage raises a high alarm on hq-r1, naming room-mic and mic-pod-2
        -> hq-r1 is in outage
```

Read it bottom-up when you want the health and top-down when you want the fix. A slot can also be
short with **no down component named**, which means it holds too few components rather than a broken
one: nobody is assigned. Those are two different jobs, and the view keeps them apart: an empty seat
raises a Warning, and a down occupant raises an alarm that moves health once its slot is below its quorum.

**The History strip is the answer to "since when".** It is the same shape as the reachability
availability strip: one segment per stretch the entity held a health, drawn from the **recorded transitions**
over the page's time range (the last 24 hours unless you pick another). It is not a sample and not a redraw of what somebody happened to look at; each transition
was written at the moment the fleet changed, by the write that changed it. That is what makes "it broke
Friday at 18:40 and came back Monday at 09:15" answerable on Tuesday.

From the CLI: `omniglass system health get <name>` and `omniglass location health get <name>`.

## The whole loop, end to end

Once, in order, on a real system:

1. **Declare the slots with their quorum.** On the system's
   [standard](/admin-guide/catalog/standards/#slots-what-a-conforming-system-needs-filled), give **Main Display**
   quorum 1 and **Room Microphone** quorum 1, accepting `video-bar`. Every conforming system inherits
   both immediately.
2. **Staff the system.** Assign a component to **Main Display** and two to **Room Microphone** from the
   system's **Slots** panel. A component of the wrong type is refused by name (`Lobby Display can't
   fill Room Microphone, which takes a Video Bar`), so a wrong assignment never becomes a wrong health.
3. **Raise an alarm.** On one of the mic pods, raise a `high` alarm. The system stays **healthy**: the
   other pod still meets the quorum, so the spare covers the fault. The pod's alarm shows on the system's page.
4. **Watch the system move.** Raise a `high` alarm on the second pod. Within a second `component-outage`
   raises an alarm on the system (`room-mic` has no working member left against a quorum of 1), the
   system goes in **outage**, and the location above it follows. Had the alarms been **Average**,
   `component-degraded` would fire and the system would read **degraded**.
5. **Read the system's Overview** to find the cause: the active alarm, the component it took down and
   the slot that component fills, with the message and the time it was raised. Walk to the pod.
6. **Clear the alarms** once they are fixed. The system's alarm clears on the next evaluation and the
   system returns to **healthy**; both alarm rows stay in the history.
7. **Read the history afterwards.** The transition strip now shows the exact stretch the system was
   in outage, with the transition at the moment the alarm went up rather than the moment you opened this page.
   That is the whole point: come back in three weeks and the answer is still exact.

An alarm storm behind one dead switch already pages once: the alarms of everything that stopped answering
with the switch are alarms it caused, grouped under it and held back from anyone who can open the switch
([a parent's outage explains its dependents' alarms](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms)).

## Limits today

- **A second way up is not weighed.** A display with two power supplies is grouped under a PDU that failed in the last ten minutes even when the other still feeds it. Tracked in [#3638](https://github.com/hyperscaleav/omniglass/issues/3638).
- **A half-built system reads healthy.** A system with empty slots reads healthy while its Warning is open, and the Warning can notify anyone who asked to hear about Warnings. A "not in service" state will stop that. Tracked in [#3648](https://github.com/hyperscaleav/omniglass/issues/3648).
- **No remediation flow or rollup.** An alarm notifies through its action rules but does not run a flow (remediate, wait, check again, escalate), and alarms sharing an owner, a tag or a correlation are not rolled up by location into one dispatch (an alarm an upstream outage caused has its notification held back, not merged). Tracked in [#1344](https://github.com/hyperscaleav/omniglass/issues/1344) and [#1345](https://github.com/hyperscaleav/omniglass/issues/1345).
