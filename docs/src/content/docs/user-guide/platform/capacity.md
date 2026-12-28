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
- **Falling behind**: a red line at the top when a queue's backlog grew over the last five minutes. It
  is not keeping up now, past 100 percent on this machine, whatever the forecast says. Its row is marked
  *Falling behind* and it is the bottleneck.
- **Systems per server**: how many systems one server holds before one of its queues reaches its target,
  where its work starts to land late. It never claims more than the largest fleet the bench has
  measured: past it, it reads *At least* that many. It takes no space when the model cannot say. A
  fleet larger than the bench measured carries a note that its figures are extrapolated.
- **Queues**: a row per queue, with the **Actual** bar (the latest window) beside the **Forecast** bar
  (the fleet's configured volumes). 100 percent is the most the queue can keep up with. Under the bars, one
  short line says how many systems the queue keeps up to, how many it stays on time to and what runs late
  after that, then its target (a fallback target reads *(fallback)*). A figure ending in **+** is the
  largest fleet the bench has measured. The row's tip explains each figure: whether the target was
  measured or is a fallback, and whether 100 percent was measured flat out on the bench. Then the headroom
  left before the target,
  and a scale action once the forecast reaches it: add workers or replicas, or for the database a
  bigger host. The calc tick and the sweep run on rule evaluation's one worker, so their rows say *Part
  of evaluation* and are read through it. A row marked *Estimated* is not yet priced from a clean unit.
  The **Bottleneck** badge marks the queue nearest its target.
- **Hardware**: the deployment that brings every queue under its target, in one line (how many servers,
  the cores each needs, and the database's cores and pool), then the cores, memory and disk each role
  needs at the forecast load. A server's cores are each server's. When adding servers cannot bring a
  queue under its target, a warning says so and why: today rule evaluation runs on one worker on one
  server, so more servers do not split it. The database's disk is its size once every lane holds its full
  retention, so it reads *after 730 days* with the default settings; the note under the table names the
  lanes and how fast the disk grows at first. A figure the role never needs reads *Not used*. A line
  under it names the machines the costs were measured on, and says when one is not the kind this server
  runs on.
- **Estimated**: the figures that still lean on an estimate (a fallback target, a queue not yet priced
  from a clean unit, this host's speed not read), shown so nothing estimated hides. A line under it
  names the cores the figures are read against and how fast one core of this host is against the
  bench's.
- **Not measured yet**, **Not forecast yet**, **Not yet calibrated**: what the page leaves out and why.
  An empty list takes no space. **Not yet calibrated** groups the missing figures in words (queue
  costs, server memory, database disk, idle footprint); **Exact keys** opens the names the API uses.

The rule evaluation queue's forecast is a range. How hard a rule works depends on how often your
devices' values change and fault, and the install has not measured that yet. So Omniglass prices your
own standards, rules and products twice: at the quietest rates the bench saw, and at the busiest. The
bar, the headroom and where the queue fills read the busy end, so the page never promises more room
than the bench showed. The range shows only when its costs passed their check on standards they were
not fitted on, and were measured on this version's evaluation code. Otherwise the row gives the reason
instead of the forecast: *not current*, *not proven* or *not priced*. *Not priced* means there is no
cost model, your catalog could not be read or priced, or a system is built to no standard.

The database pool and the server CPU show their actual bar and *not proven* instead of the forecast,
and the sizing table reads *Not proven* for the server's and the database's cores. See [Limits
today](#limits-today).

A forecast well above its actual means the configured volumes have grown past what has landed yet. An
actual above its forecast means load the configuration does not explain.

## Sizing

**Sizing** opens a drawer. Enter systems by type, standards per system and drivers, then size. The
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

By default a write that would load a queue to its scale threshold (its measured target, or with none 80
percent) warns and lands. To refuse instead, set
`capacity.plan_limit`:

```sh
omniglass setting update capacity --body '{"plan_limit": {"max_utilization": {"ingest": 0.9}, "max_systems": 500}}'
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
by default). It is one line for every queue, while the page warns each queue at its own target; lower
the variable to have the alarm warn earlier, for every queue. `capacity-saturation-horizon-days` is how near a projected saturation raises **Queue
saturating** (7 by default).

## Limits today

- **The rule evaluation forecast is not current.** The costs in this release were measured on older
  evaluation code, so the evaluation queue reads *not current: measured on older evaluation code* instead
  of its range until the bench is run again. Its actual bar and backlog still show. Tracked in
  [#4220](https://github.com/hyperscaleav/omniglass/issues/4220).
- **The range is broad.** It is priced at the bench's quietest and busiest rates, because the install
  does not yet measure its own rates for each standard. Tracked in
  [#3954](https://github.com/hyperscaleav/omniglass/issues/3954).
- **A rule switched for one component is priced as its product's.** The forecast prices rules by
  product and transport, so a rule turned on or off for a single component counts as its product's
  binding says. A system rule bound to one system is not priced at all. Tracked in
  [#4221](https://github.com/hyperscaleav/omniglass/issues/4221).
- **A system built to no standard is not priced.** Such a system has its own slots and rules, and the
  forecast prices standards. While any system has no standard, the evaluation row reads *not priced*
  instead of its range. Tracked in [#4227](https://github.com/hyperscaleav/omniglass/issues/4227).
- **Sizing shows no evaluation range.** A sizing has no catalog of yours to price, so its evaluation
  row gives a reason instead of the range, and reads *not priced* once the costs are current. Tracked in [#4217](https://github.com/hyperscaleav/omniglass/issues/4217).
- **Two forecasts are hidden until they are proven.** The database pool and the server CPU lean on
  older costs that have not passed an accuracy check. Their rows show their measured load and backlog,
  and *not proven: the forecast has not passed its accuracy check* where the forecast would be. The
  systems one server holds, the server's and the database's cores, and the calibrated reference under
  the ceiling are left out. Tracked in [#3612](https://github.com/hyperscaleav/omniglass/issues/3612).
- **No forecast alarm or write check on rule evaluation.** No **Queue forecast high** alarm opens for
  the evaluation queue, the database pool or the server CPU, and a write is not warned or refused on them, even when the evaluation range shows. The ingest queue,
  the calc tick and the sweep keep their forecasts. The alarm job prices no catalog yet, so it closes an
  open evaluation forecast alarm with the page's reason while the forecast is hidden, and as *not
  priced* once the page shows the range. Tracked in
  [#4222](https://github.com/hyperscaleav/omniglass/issues/4222).
