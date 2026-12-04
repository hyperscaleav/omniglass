---
title: Alarms
description: "Read, acknowledge, snooze and clear an alarm, work the fleet queue, and see what an alarm does to health."
sidebar:
  order: 201
---

An alarm says what is wrong with one component. Most are raised and cleared by an event rule, and say **by rule** with the rule's name.

## Work an alarm

A component's **Alarms** panel lists its active alarms, newest first, with **Recently cleared** beneath.

::screenshot{#alarm-troubleshoot}

- **Acknowledge** records that you have seen it and changes nothing else. A second acknowledge keeps the first; there is no undo.
- **Snooze** silences notifications about the alarm for 15 minutes, 1 hour, 4 hours or 24 hours. It holds if the alarm is raised again. If still raised when the snooze ends, people are told again.
- **Clear this alarm** moves it to history with a cleared time.
- The clock button opens the timeline: rule firings, who acted, and each notification with its delivery state and **Retry**.
- The bot button asks omnibot to troubleshoot the alarm ([agents](/developer/integration/agents/)).

Acknowledge, snooze and retry come with the Operator role. From the CLI, a snooze takes any duration from 1m to 7d:

```bash
omniglass component alarm snooze display-1 <alarm-id> --duration 1h
omniglass component alarm unsnooze display-1 <alarm-id>
```

## The fleet queue

**Alarms** in the sidebar lists active alarms across the fleet, worst severity first, then newest. Each row shows the component, its systems, location, when it was raised, how long it has lasted, and its state: new, acknowledged by whom, or snoozed. Filter by severity, location, acknowledgement or snooze; filters live in the URL, such as `/alarms?state=active&severity=disaster,high&ack=no`. **Load 100 more** fetches the next page.

::screenshot{#alarm-queue}

Switch **Open** to **Cleared** or **All** to see history, with how long each alarm lasted:

::walkthrough{#find-a-cleared-alarm}

```bash
omniglass alarm list --state cleared
```

When a component fails, alarms on the components that depend on it are its consequences. The root alarm shows **+ N consequences**, which expand in place, each reading "consequence of" the root. Consequences do not notify on their own; one that is still failing after its root clears becomes a normal alarm and notifies then.

## Alarms and health

An alarm's severity level sets its effect on the component: info none, warning and average degraded, high and disaster outage ([rules and severity](/admin-guide/automation/rules/)). A system takes the worst of its slots, and a location the worst of its systems; a component in no slot does not count. A system's **Why** strip lists each alarm pulling it down, and **History** shows past health changes. When every alarm is a consequence, the badge names the cause, such as `outage · impacted by switch-1`. More in [health](/concepts/health-and-alarms/health/).

```bash
omniglass system health get <name>
omniglass location health get <name>
```

## Limits today

- An alarm notifies through action rules but runs no remediation flow, and related alarms are not rolled up by location. [#1344](https://github.com/hyperscaleav/omniglass/issues/1344), [#1345](https://github.com/hyperscaleav/omniglass/issues/1345)
- You acknowledge or snooze alarms one at a time. [#3179](https://github.com/hyperscaleav/omniglass/issues/3179)
- The console polls every 5 seconds; nothing pushes alarm changes. [#2782](https://github.com/hyperscaleav/omniglass/issues/2782)
- A system rule that degrades a system on any member's open alarm is not built. [#1002](https://github.com/hyperscaleav/omniglass/issues/1002)
