---
title: Alarms
description: "Work an alarm on a component, find the alarms that matter across the fleet, and see what each one does to health."
sidebar:
  order: 201
---

An alarm tells you that something on one component needs attention, and what it is: a DSP that stopped answering, a display running hot. It stays open until the problem clears, so everyone sees what is still wrong.

## Work an alarm

Every component's page has an **Alarms** panel: open alarms newest first, **Recently cleared** below, and a count of those still unacknowledged. An alarm a rule raised shows **by rule** and the rule's name. Each alarm has these controls:

- **Acknowledge** tells others you have seen it. It changes nothing else, needs no edit mode and cannot be undone.
- **Snooze** silences its notifications for 15 minutes, 1 hour, 4 hours or 24 hours. The alarm stays open and still affects health. If it is still raised when the snooze ends, people are told again. **Unsnooze** ends it early.
- The clock button opens its timeline: what the rule saw, what people did, and each notification sent. **Retry** resends a failed one.
- The bot button asks omnibot where the fault is.
- In edit mode, the check button (**Clear this alarm**) clears it. A cleared alarm is kept, with the time it cleared.

::screenshot{#alarm-troubleshoot}

## The fleet queue

**Alarms** in the sidebar lists every open alarm you can see, worst severity first. Each row shows the component, its systems and location, when it was raised, and its state: **new**, **acked by** someone, or snoozed. Click a row for its details and timeline.

::screenshot{#alarm-queue}

Filter by severity, location, acknowledgement or snooze. The filters live in the address, so you can bookmark a view:

```text
/alarms?state=active&severity=disaster,high&ack=no
```

Switch from **Open** to **Cleared** to see the history, with when each alarm cleared and how long it lasted.

::walkthrough{#find-a-cleared-alarm}

When a component fails, the components that [depend on it](/concepts/fleet/core-entities/#dependencies) often raise alarms too. They are grouped under its alarm as **+ 3 consequences**, each reading **consequence of** the failed component, and they send no notifications of their own. One still failing after the cause clears becomes a normal alarm.

## How alarms affect health

An open alarm's severity sets its component's health:

| Severity | Component health |
|---|---|
| Info | no effect |
| Warning, Average | degraded |
| High, Disaster | outage |

A component in outage no longer counts toward its [slot](/concepts/fleet/core-entities/#standards-and-slots). When a slot has fewer than it needs, the system takes the slot's impact. A system's **Why** strip names each alarm behind its health. When all of them are consequences, its health reads **impacted by** the failed component. Admins set up severity levels and rules in [rules and severity](/admin-guide/automation/rules/).

## Limits today

- An action rule runs no multi-step flow, and related alarms are not rolled up into fewer notifications. [#1344](https://github.com/hyperscaleav/omniglass/issues/1344), [#1345](https://github.com/hyperscaleav/omniglass/issues/1345)
- You acknowledge or snooze one alarm at a time. [#3179](https://github.com/hyperscaleav/omniglass/issues/3179)
- The console checks for alarm changes every 5 seconds instead of updating live. [#2782](https://github.com/hyperscaleav/omniglass/issues/2782)
- A rule cannot set a system's health from its members' alarms. [#1002](https://github.com/hyperscaleav/omniglass/issues/1002)
