---
title: Settings
description: "The install-wide settings on Admin > Settings: how long each kind of data is kept, how often an endpoint reports on itself, and where the other namespaces are taught."
sidebar:
  order: 205
---

**Admin > Settings** holds the install-wide settings, grouped in **namespaces** (`retention`,
`collection`, `notification`, `agent`, and the rest). Reading them takes `settings:read`; changing one
takes `settings:update`, plus `platform:update` from a grant over the whole install, since a platform
setting moves every location at once. Without that grant the page is read-only and says what is missing.
Each value shows which level it comes from (the declared default, the server's settings file, an
**environment variable**, or an override set here), and restoring one drops the override. The
model underneath, including how a setting is declared once in Go and validated from that one
definition, is [settings](/concepts/values/settings/).

A single setting may also be fed from the server's environment. Set
`OMNIGLASS_SETTING__<NAMESPACE>__<KEY>` to override one key, double-underscore between the parts
(`OMNIGLASS_SETTING__RETENTION__METRIC_DAYS=30`). The level sits between the settings file and the
console binding, so the console still wins. A per-user namespace (the `profile` domain, `ui` and
`keybindings`) is refused at boot, naming the variable: those levels are per-user, not per-process.
The generated [server variables reference](/deployment/container-image/#configuration) lists every
key a variable can set, one `OMNIGLASS_SETTING__*` row per key. A scalar or a comma-separated list
can come from a variable; a keyed map (`agent.roles`, `agent.tools`) cannot, and is set in the
settings file or the console.

You can also keep settings in a YAML or JSON file, named by `OMNIGLASS_SETTINGS_FILE`, with a
section for each namespace:

```yaml
retention:
  metric_days: 30
ui:
  theme: omniglass-light
```

The server checks the file and the variables when it starts. If anything is wrong it stops, and
lists every problem:

```text
error: server: load settings file:
/etc/omniglass/settings.yaml: retention.metric_days: expected number >= 1
/etc/omniglass/settings.yaml: ui.theme: expected value to be one of "omniglass-dark, omniglass-light"
```

For a name it does not know, the message gives the line number instead, and the real name when one
is close: `ui: line 4 is not a setting here, did you mean theme?`

Fix each line, or remove it to use the default, and start the server again.

Under `agent`, a role or tool name in the file must also exist: a role this install has, and a tool
from the [MCP tools reference](/reference/mcp/) or another API operation ID. These messages do show
the name:

```text
error: server: load settings file:
/etc/omniglass/settings.yaml: agent.roles: line 4: unknown role operater
/etc/omniglass/settings.yaml: agent.tools: line 6: unknown tool delete-componet
```

A file with a wrong name that an older release accepted now stops the server. The name never did
anything, so correct it or remove the line. A tool that a later release renames or removes stops the
server the same way. The server checks values first and names second, so you may see these only after
you fix any wrong values.

In the console, **Settings** shows every namespace; **Edit** opens each key for change, its save
button writes that one key, and a notice in the corner (`ui.theme saved`) confirms the save landed. A
refused value stays on its row, beside the field.

From the CLI, `omniglass setting list` reads every namespace, and `omniglass setting update` applies a
merge patch to one, where a `null` restores a key:

```sh
omniglass setting update retention --body '{"metric_days": 30}'
omniglass setting update retention --body '{"metric_days": null}'
```

This page teaches the two namespaces that shape what your fleet keeps. The others are taught where
they act: `notification` (the mail relay and `egress_allow`) on
[notifications](/admin-guide/automation/notifications/), `agent` (what an AI agent may do unasked) on
[agents](/developer/integration/agents/), and `sso` (the identity provider people sign in through) on
[single sign-on](/deployment/production/#single-sign-on).

## How long data is kept

The server keeps each sample lane for a window of days and removes what is older, a little at a
time, every hour (every minute while it is catching up). The windows are the `retention` namespace,
each from 1 to 36,500 days:

- `metric_days`, 14 by default: how long a metric sample (a reading such as a round-trip time) is
  kept, at least. Samples are stored by UTC day and usually removed a whole day at a time, so a
  sample can stay up to a day past the window, until its day goes.
- `property_days`, 90 by default: how long a property transition (a change such as a power state
  going from on to off) is kept.
- `trend_days`, 730 by default: how long the hourly trends of each metric (count, minimum, maximum,
  sum, first and last value of every hour) are kept, counted from the hour, like `metric_days`. It is
  a window of its own: set it below `metric_days` and an hour's trend goes before its samples do. It also
  bounds how far back a calc rule's `avg`, `sum`, `count`, `min`, `max`, `first`, `last` or `rate` fold
  over a window may reach, as those read the hourly trends. It also keeps the hourly time in state of
  each property (the seconds it held each value in an hour), so it bounds how far back a
  `time_in_state` fold can reach, unless a property's transitions are kept longer.
- Log lines, from your components and from your outposts, by severity:
  - `log_debug_days`, 3 by default;
  - `log_info_days`, 14 by default, which also covers notice and a line with no severity;
  - `log_warning_days`, 30 by default;
  - `log_error_days`, 90 by default, which also covers critical, alert and emergency.
- Your outposts' own logs, if you want them kept for a different window than your components' lines:
  `outpost_log_debug_days`, `outpost_log_info_days`, `outpost_log_warning_days` and
  `outpost_log_error_days`. Each reads **not set** until you set it, and while it is not set an
  outpost's lines of that severity follow the shared window above; restore one to go back to it. Drop
  an outpost's debug chatter after a day while keeping a component's for three, say, or keep an
  outpost's for a month while chasing an outpost problem.

Three things are never removed, however old:

- a declared value (an operator's assertion is the truth, not a sample);
- the latest property value of every series, so a value that has not changed in months still shows
  (a metric is measured every check, so a metric series still collected always has a recent
  reading; one past its window shows no reading within retention);
- the value a command set out to write, which its history reads back.

The second has one exception. A cloud service can report on things nobody linked to a component or a system.
Once it has not reported one of them for the longer of the metric and property windows, everything it said of
that thing goes: values, events and log lines
([unmatched records](/concepts/fleet/relationships/#who-reported-a-value-and-what-it-is-about)).

The service's list of those things has a shorter window of its own, `unmatched_record_days`, 7 by default and
at least 2. A thing not heard for that long leaves the list. Its history stays for the windows above. A thing
with nothing stored is removed entirely.

A change to a window takes effect at the next pass.

A metric or property type can keep its own window, overriding its lane's: keep a busy probe metric
for three days, say, or a property that matters for a year. Shipped types included, though they are
otherwise read-only, since this is your install's choice and an upgrade never resets it:

```sh
omniglass metric-type setRetention tcp-connect-time --days 3
omniglass property-type setRetention endpoint-reachable --days 365
omniglass metric-type setRetention tcp-connect-time --days null    # back to metric_days
```

Setting one takes the type's own update permission (`metric_type:update` or `property_type:update`) and
`platform:update`, both from a grant over the whole install, since the window applies to every location.

The type's window shows as `retention_days` on `omniglass metric-type get`. A property type keeps the
floor above (its latest value per series is never removed); a metric type keeps every reading inside
its window and none past it, so a series no longer measured shows no reading within retention. See
[storage](/developer/architecture/storage/#retention-what-is-kept-and-for-how-long) for how it works.

Events, closed alarms, and the audit log are kept indefinitely, but for the events of a thing nobody linked,
above: none has a retention window of its own.

## How often an endpoint reports on itself

Every endpoint reports on its own collection once a **report window**. This is built-in data: every
endpoint gets it, whatever its driver, with nothing to set up
([built-in and collected data](/admin-guide/catalog/drivers/#built-in-and-collected-data)):

- how long its polls took, how much CPU they cost the outpost, and how many failed;
- how many pushed messages its listeners claimed, and how many they did not;
- for a webhook endpoint, how many posts the server accepted and refused.

These show beside the device's own values on the component's page (`poll-duration`,
`push-message-count`, `webhook-post-count` and the rest), so a device that pushes and is never polled
still has telemetry. The window is `report_seconds` in the `collection` namespace: 60 by default,
from 10 to 3,600. A shorter window shows a stall sooner and costs more rows; each endpoint lands a few
rows per window, however fast its driver polls. A change nudges every outpost to pull its worklist at
once, so it is in force within a second. See
[collection telemetry](/concepts/collection/#collection-telemetry-every-endpoints-account-of-itself)
for what each count means.

## The plan limit

A write that adds load (creating a system, binding a standard to one, attaching a driver) is checked
against the [capacity model](/user-guide/platform/platform-health/) first. By default it is never
refused: a write that takes a queue to its scale threshold or past it (its measured target, or with none 80 percent
of its forecast utilization) lands, and its response carries `capacity_warnings` naming each queue with
its utilization before and after. Today only the ingest queue has a forecast a write is checked against
(see below), so it is the only queue that warns or refuses. Setting
`capacity.plan_limit` makes the limit a refusal. It holds either or both of:

- `max_utilization`: the highest forecast utilization a write may push a queue to, by queue name
  (`ingest`, `evaluation`, `calc_tick`, `database_pool`); `1` is every worker
  busy. Only `ingest` refuses today: the others are accepted and refuse nothing, for the reasons below.
  `outbox` has no forecast to hold a ceiling against, and `server_cpu` is not a measured queue, so naming
  either is refused.
- `max_systems`: the most systems the install may hold.

```sh
omniglass setting update capacity --body '{"plan_limit": {"max_utilization": {"ingest": 0.9}, "max_systems": 500}}'
omniglass setting update capacity --body '{"plan_limit": null}'    # back to no limit
```

A plan limit can also come from the settings file, where the server checks it when it starts. An environment
variable cannot hold a plan limit: the server does not start with a variable that tries, whatever it says.

A write over the limit is a `409` problem of type `plan-limit-exceeded` that names the limit, the queue
and what the write would have brought it to, and nothing is written. A write that does not raise a queue
is never held against it, however loaded it already is. Why the other queues refuse nothing: the calc tick keeps
its forecast on the capacity page, but a write is checked against the rule evaluation pipeline it is part
of, not against the calc tick alone; a write is not checked against the evaluation forecast, even when
its range is shown; and the database pool forecast is hidden until it is proven
([#3612](https://github.com/hyperscaleav/omniglass/issues/3612)). So a `max_utilization` set for
`calc_tick`, `evaluation` or `database_pool` refuses nothing for now.

Every write that adds load is checked the same way: creating a system (one, a batch, or a simulated
one), binding a standard to a system, attaching a driver to a component, and setting a driver on a
product, which gives every component of the product its polls. The calc tick is forecast from the calc
rules actually bound, the server counting each enabled system and component rule once per system or
component it reaches. A driver whose poll reads a table of rows is counted at the samples a poll of the same driver
was last seen to return; until one has run it is counted at the emits its spec declares, and the
warning carries `lower_bound: true`, meaning the real load is at least what it says.

The numbers in a warning or a refusal describe the whole install, so only someone who holds
`platform:read` across the install sees them. Anyone else, such as a field tech who may build at one
site, gets a warning that names the queue alone and a refusal that says the deployment is at its plan
limit, naming the limit and the queue but no number. And a write that person may not make at all is
refused for that first, before any capacity check, so the plan limit never answers in place of their
access. The setting is empty by default. It is a platform setting, changed like any other on this page.

## Limits today

- **The plan limit checks only the queues the unit-cost table prices.** The outbox queue has no
  forecast yet, so it neither warns nor counts against `max_utilization`, and a ceiling on it cannot be saved; the capacity page lists it as
  not yet calibrated ([#3411](https://github.com/hyperscaleav/omniglass/issues/3411)). `max_systems`
  needs no calibration.
- **The plan limit does not check the evaluation queue, the database pool or the server CPU.** A write
  is not priced against your catalog, so the evaluation queue neither warns nor counts against
  `max_utilization`, even when the capacity page shows its range
  ([#4222](https://github.com/hyperscaleav/omniglass/issues/4222)). The database pool's and the server
  CPU's forecasts are hidden until they pass their accuracy check, so they do not count either
  ([#3612](https://github.com/hyperscaleav/omniglass/issues/3612)). `max_systems` is unchanged.
- **Events, closed alarms and the audit log have no retention window.** Each is kept indefinitely, but for the events of a thing nobody linked, which go with it, as above. Tracked in [#1159](https://github.com/hyperscaleav/omniglass/issues/1159), [#1339](https://github.com/hyperscaleav/omniglass/issues/1339), and [#1340](https://github.com/hyperscaleav/omniglass/issues/1340).
