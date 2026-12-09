---
title: Capacity
description: "The capacity page: how busy each queue is, what the fleet's volumes forecast, what a plan would load, and how to set the forecast alarm and the plan limit."
sidebar:
  order: 502
---

**Capacity** answers how much load Omniglass carries and how much more it takes. Open it from the
**Capacity** button on [Platform health](/user-guide/platform/platform-health/), or at
`/platform/capacity`. It needs `platform:read`, fleet-wide, which the admin and owner roles hold. The
model behind it is in [Capacity](/concepts/platform/capacity/).

## Read the page

- **Ceiling**: the arrival rate that saturates the busiest queue. Under 10 percent utilization it reads
  *Not enough load to estimate* and shows the calibrated reference instead, labelled.
- **Evaluations per second**: the rule evaluations the server runs, not the samples, since a rule whose
  inputs did not change is skipped. The line under it says where the rate came from: *measured on this
  install*, *at the bench's rate per system* (no reading yet), or *upper bound, every sample counted*
  (no rate known at all).
- **Systems per server**: how many systems one server holds before a queue reaches its target: 50
  percent for rule evaluation, the calc tick and the sweep, which share one worker that falls behind at
  about 71 percent, and 70 percent for the rest. It takes no space when the model cannot say.
- **Queues**: a row per queue, with the **Actual** bar (the latest window) beside the **Forecast** bar
  (the fleet's configured volumes), the headroom left before the queue's target, and a scale action
  once the forecast reaches 80 percent (60 for rule evaluation, the calc tick and the sweep): add workers or replicas, or for the database a bigger host. The **Bottleneck** badge marks the
  queue that saturates first.
- **Sizing**: the deployment that brings every queue under its target, in one line (how many servers,
  the cores each needs, and the database's cores and pool), then the cores, memory and disk each role
  needs at the forecast load. A server's cores are each server's. When adding servers cannot bring a
  queue under its target, a warning says so and why: today rule evaluation runs on one worker on one
  server, so more servers do not split it. The database's disk is its size once every lane holds its full
  retention, so it reads *after 730 days* with the default settings; the note under the table names the
  lanes and how fast the disk grows at first. A figure the role never needs reads *Not used*. A line
  under it names the machines the costs were measured on, and says when one is not the kind this server
  runs on.
- **Not measured yet**, **Not forecast yet**, **Not yet calibrated**: what the page leaves out and why.
  An empty list takes no space. **Not yet calibrated** groups the missing figures in words (queue
  costs, server memory, database disk, idle footprint); **Exact keys** opens the names the API uses.

A forecast well above its actual means the configured volumes have grown past what has landed yet. An
actual above its forecast means load the configuration does not explain.

## Ask what if

**What if** opens a drawer. Enter systems by type, standards per system and drivers, then size. The
result is laid out as the live page is, without actuals, and nothing is changed.

**Load per system** chooses what each system brings:

- **This install's load** (the default): the systems you enter are sized at the load each system
  carries today, its evaluations a second included. The driver tasks your fleet runs now are scaled to
  the number of systems you ask for.
- **The bench's corporate load**: the systems you enter are sized at what a system of the evaluation
  bench's corporate fleet brings, its samples and evaluations a second. Use it to size a typical fleet
  from a lab, whose systems often poll and evaluate many times more than a typical one.

The result says which load it was sized at. A field you leave empty reads *Same as now*: the
standards, drivers and calc rules per system are the fleet's. With no systems in the fleet yet there is
nothing to scale at this install's load, so name the polls yourself or choose the bench's. From the CLI:

```sh
omniglass platform capacity get
omniglass platform capacity size --systems-by-type '{"meeting":1000}' --standards 3
omniglass platform capacity size --systems-by-type '{"meeting":1000}' --basis bench
```

## Set a plan limit

By default a write that would load a queue past 80 percent warns and lands. To refuse instead, set
`capacity.plan_limit`:

```sh
omniglass setting update capacity --body '{"plan_limit": {"max_utilization": {"database_pool": 0.9}, "max_systems": 500}}'
```

Clear it with `{"plan_limit": null}`. The full rules are under
[the plan limit](/admin-guide/values/settings/#the-plan-limit).

## Set the forecast thresholds

Two platform variables move the forecast alarms. Edit them under **Values > Variables**, or:

```sh
omniglass variable update capacity-forecast-threshold --value 0.7
omniglass variable update capacity-saturation-horizon-days --value 14
```

`capacity-forecast-threshold` is the forecast utilization that raises **Queue forecast high** (0.8
by default). It is one line for every queue. Rule evaluation, the calc tick and the sweep share one
worker that falls behind at about 71 percent, so the page warns on them from 60 percent; set the
variable to 0.6 to have the alarm do the same, for every queue. `capacity-saturation-horizon-days` is how near a projected saturation raises **Queue
saturating** (7 by default).
