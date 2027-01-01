---
title: Commands
description: "Sending an instruction to a component, following it from queued to its outcome, and reading the evidence it settled on."
sidebar:
  order: 202
---

A **command** is an instruction sent to a component: power on, select an input, set a volume. Its
**command type** says what it sets, the driver on one of the component's endpoints says how, and the
outcome is recorded with its evidence.

## Reading a component's commands

A component's **Timeline** tab carries its **Commands** as a lane under its events and logs, on the same
time axis: what the component was told and where each command stands. A mark on the lane is one command
(or a count of several close together); open it and each command is one quiet line, newest first. Each
line says what was asked: a command that sets one
value reads "to" it (`set-volume to 0.4`), and one whose type carries its value in a param reads
that param as given, with the row it names by its table's noun (`set-outlet reboot, outlet 1`), so a
power cycle reads as one and not as the "on" it settles on; its opened detail repeats it as **Asked**. A command in flight wears its phase, **queued** (waiting
for its outpost to take it), **delivered** (its outpost has it; once the outpost reports running it, a reading taken after settles a command that sets a value, and the report alone ends a fire-and-forget one),
**awaiting reply** or **awaiting observation**, with its settle window counting down beside it; a
terminal one reads **settled**, **failed**, **timed out** or **sent, not confirmed**, with why. Hover the phase for what it
means for that command: one awaiting its observation says the value it waits to read, and one whose
value runs a cycle says the cycle (an outlet's reboot waits "to see outlet 1 off, then on after 10 s").
A fire-and-forget command such as the `reboot` command has nothing to observe, so its
outpost's report ends it: it reads **sent, not confirmed** once the component accepted it,
**failed** when the component refused it or it could not be sent, and **timed out** when no report
arrives within its ten minute delivery window (the countdown beside it reads "delivery window closes
in", and its arc's third step reads **Carried out** where another command's reads **Answered**). A
command in flight refreshes every second.

A command that sets a value reads **settled** only when its outpost says it ran the command and a
reading taken after that shows the value. If the value was already what you asked for, that alone does
not settle it. There is one exception: a value that changes to what you asked for after the command
went out, and reaches the server before the outpost's report, can
[count too](/concepts/telemetry/commands/#settlement-the-settlement-is-computed-the-outcome-is-recorded).

A command that could not be run, such as one the component refused, reads **failed** with the error,
even if the value is already what you asked for. If the command went out and no answer came back,
it may have run. A reading that shows the value settles it. Otherwise it reads **sent, not
confirmed**, as it does at once when there is nothing to read. If its outpost never reports back, it
reads **timed out**, even when the component shows another value, and the reason says what was read.

The arrow at a line's start opens the command in place, with a link to it: its **arc**, the issue's time and each later
step (delivered to its outpost, answered or, for a fire-and-forget command, carried out, then settled) as how long after the issue it came; **why** it
settled, failed, timed out or was not confirmed; how it **settles** (from the component's reply, an observation of
what it sets, or for a fire-and-forget command its outpost's report), its window (a fire-and-forget command's delivery window, from its issue to its deadline), the **endpoint**, **outpost** and **driver** that carried it, and who
**issued** it; and the **evidence**: the component's **reply** (the endpoint's login and anything it labels a
credential masked before it was stored, or withheld when that login could not be read), or the **observed** sample that matched. **Observed** shows the value and a time: an `on` sent to an outlet that was already on shows the time of the read that found it still on, not the time it was first seen on. A timed-out command says where it stopped:
queued for an outpost that never took it, delivered with no answer, or answered with nothing observed
after.

## Issuing a command

**Issue a command** (with `command:issue`, which the **Operator** role carries) sits in the lane's
header wherever a driver attached to one of the component's endpoints binds a command, and offers
only those commands, since only those reach it. Pick the command, then fill in what it takes. The
form is generated from the command's own schema, so it never asks you to know a value:

- a command that sets a **state with named values** (set-power: on, off, standby; set-input: the
  inputs a display lists) is a **list** to choose from;
- a **number** shows its range and unit beside the field (a volume is 0 to 1 ratio) and refuses what
  falls outside it, with the range in the message, before anything is sent;
- a **true or false** value (set-mute) is a **switch**;
- **free text** appears only where the type declares no values at all;
- a command that takes **params** (an outlet number on a PDU) shows each as its own field, with its
  range. A param that names a port or an outlet lists only the ones the command can set: a switch
  port that gives no power is not listed.

A fire-and-forget command such as the `reboot` command takes no value. Then **Issue**. A **toast** follows the
new command live, from queued to its outcome, and its **Open** brings you to its line here, opened.

### Sent through another component

Some components can be commanded through another one. A UCC platform can reboot a codec it lists. When
a [manages relationship](/concepts/fleet/relationships/#sending-through-a-managing-component)
says so and the codec cannot take the command itself, the platform sends it. You issue it on the codec
as usual, from the API or the CLI. You need `command:issue` on the codec only, and nothing on the
platform. If the platform cannot pass it on, the answer says why and nothing is sent. The opened
command names the platform under **Sent via**, as plain text when you may not open it.

### Power cycle

A component fed by a PDU outlet or a PoE switch port has a **Power** card on its page. It names the
PDU or switch and the outlet or port, with its state, and an outlet's current in amperes. If you may
not open the PDU or switch, the card shows its name only.

Choose **Power cycle** (an outlet) or **PoE cycle** (a switch port), and confirm. The outlet or port
turns off, then on again. The command appears in the component's history and settles once both were
seen.

If other devices get their network through the component, such as through a switch, the confirm box
says how many lose it while it restarts.

You need `command:issue` on the component only, not on the PDU or switch. When a cycle would not be
safe or would not work, the button is disabled and the card says why: for example, the outlet also
feeds something else, or it is already off.

### When none can reach the component

A component no driver can command says why in its empty Commands lane: which drivers its endpoints
use that bind no command (an SNMP driver reads, it does not set), which drivers do offer commands
(its product's own driver first, each with the commands it binds), and **Add an endpoint**, which
opens the form to attach one.

### From an alarm

Click an alarm, wherever it is listed (the component's Overview, the Alarms page or a system's alarms), and
its side panel has **Send command** beside **Acknowledge** and **Snooze**. It opens the same form with
the component already filled in, so a display that went dark is told to turn on from the alarm that
says so, without leaving it. The button is drawn only for a person with `command:issue`, and only
where a driver on one of the component's endpoints binds a command. The alarm clears when the
component's next reading satisfies its rule, as it does for any other cause; the command is not tied
to the alarm it answered, and the alarm's history does not yet list it.

Reading a component's commands takes `command:read`, which every viewer holds; a viewer reads the
history and the evidence and gets no Issue button.

From the CLI: `omniglass component command issue <name> --command-type <type> [--value <v>] [--wait]`,
`omniglass component command list <name> [--status <s>]`, and `omniglass component command get <name> <id>`
([commands](/admin-guide/catalog/commands/#read-a-command-back)).

