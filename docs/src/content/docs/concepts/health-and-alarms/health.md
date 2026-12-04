---
title: Health
description: "How Omniglass decides whether a component, system or location is healthy, incomplete, degraded or in outage."
sidebar:
  order: 201
---

A professor teaching a class does not care that the switcher, the DSP and the control system are all fine if the projector has gone dark: for them, the lecture hall's AV system is broken. A backup microphone can fail and nobody using the system notices. Health tells you which of these you are looking at. Omniglass works it out in layers: from each component's open alarms, to the systems those components serve, to the locations those systems are in.

## Four values

From best to worst:

- **Healthy**: nothing is wrong.
- **Incomplete**: part of the system was never installed. It is not finished, which is not the same as broken.
- **Degraded**: something is wrong, but the system still does its job.
- **Outage**: the system cannot do its job.

Wherever several things feed one health, the worst wins.

## Components

A component's health comes from its open [alarms](/concepts/health-and-alarms/alarms-actions/). Each alarm has a severity, and each severity level says what it does to health. With the levels Omniglass ships, an Info alarm has no effect, a Warning or Average alarm makes the component degraded, and a High or Disaster alarm puts it in outage. With no open alarms, the component is healthy.

## Systems

A system's [standard](/concepts/fleet/core-entities/) divides it into slots. Each slot says how many working components it needs (its quorum) and what a shortfall does to the system (its impact): outage, degraded or nothing. A system's health comes from its slots:

- A component in outage no longer counts toward its slot. A degraded component still counts: it is struggling, but working.
- When a slot has fewer working components than its quorum, the system takes that slot's impact.
- When a slot never had enough components assigned, the system is incomplete, unless the slot's impact is nothing.
- The system takes the worst of its slots.

Quorum is how you describe redundancy. Put two microphones in a slot with a quorum of one and the system stays healthy when one fails, though the failed microphone still shows its own outage. Impact is how you say what matters: a failed confidence monitor in a slot with no impact leaves the system healthy, while a failed main display in a slot with outage impact takes it down.

## Locations

A location takes the worst health of the systems in it and the locations below it, so a problem anywhere below a location shows on it.

## History and cause

Health is recorded each time it changes, so you can see when a system went into outage and how long it stayed there. When a component is down only because something it depends on failed, such as a camera behind a dead switch, its health says so: the console shows the outage as impacted by the failed upstream device. To see why a component is in its current state:

```bash
omniglass component health get display-1
```

`omniglass system health get` and `omniglass location health get` explain a system or a location the same way, naming the slots behind it.

## Limits today

- A component nothing has observed yet reads unknown on its own page, but stale or unmeasured components do not show in a system's health. [#2608](https://github.com/hyperscaleav/omniglass/issues/2608)
- Alarms belong to components, so a rule cannot raise an alarm for a problem only a system or location has. [#1002](https://github.com/hyperscaleav/omniglass/issues/1002)
- Health stops at the top of your location tree, with no fleet-wide figure and no recorded availability targets. [#2607](https://github.com/hyperscaleav/omniglass/issues/2607)
