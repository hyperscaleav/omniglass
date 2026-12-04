---
title: Platform health
description: "Platform health: whether Omniglass itself is well, from the build it runs and how long it has been up to where work is lost hop by hop, each server's request timing, ingest lag, queue depths and retention, and whether each outpost is checking in, keeping its schedule and draining its command queue."
sidebar:
  label: Platform health
  order: 9
screenshots:
  # The docs lab runs no outpost process: its one outpost, edge-hq, is enrolled and
  # silent (a lab with --no-outpost holds it), so it reads never and
  # its only figure is the check-in age the server writes for it. That age, the
  # build and the uptime change with every capture, so they are masked: the
  # header cards whole (a build id and an age, whose width moves with them) and
  # the check-in cell. The server's panels fill at its first report window, a
  # minute after the lab boots, so each shot waits for the Requests panel's
  # ranked routes; their figures, and how many routes the window saw, move with
  # every capture, so the panel grid is masked whole in the baseline.
  - id: platform-health
    path: /web/platform
    alt: "Platform health with every section folded to one line: the platform system's health linking to its system, the build the server runs and how long it has been up, then Where work is lost with its end to end loss, the server with its health and open alarms, and the outposts with how many are up, each its health and the one number that matters; a simulator section joins them while a simulator is connected."
    steps:
      - action: wait
        selector: "[data-testid=section-server-server] [data-testid=section-summary]"
    mask:
      - "[data-testid=platform-version] >> xpath=ancestor::div[3]"
      - "[data-testid=platform-uptime] >> xpath=ancestor::div[3]"
      # The end to end loss reads the server's own delivery windows, which land
      # once a report window passes, so its figure moves with when the capture
      # reaches the page.
      - "[data-testid=section-pipeline] [data-testid=section-summary]"
  - id: platform-health-server
    path: /web/platform?open=server-server
    alt: "Platform health with the server's section open on its Requests, Ingest, Queues and Retention panels, each row a key's last hour as a sparkline beside its current figure, the Requests panel ranking the slowest routes of the newest window."
    steps:
      - action: wait
        selector: "[data-testid=server-panel-requests] tr[data-testid=panel-row-http-request-duration-max][aria-expanded]"
        timeout: 150000
    mask:
      - "[data-testid=platform-version] >> xpath=ancestor::div[3]"
      - "[data-testid=platform-uptime] >> xpath=ancestor::div[3]"
      - "[data-testid=section-pipeline] [data-testid=section-summary]"
      - "[data-testid=server-panels-server] .grid"
  # The Requests panel's database rows sit below its ranked routes, past the
  # viewport, so this shot hovers the last row's figure: the hover scrolls the
  # rows into view and, the figure not being a tooltip trigger, covers none of
  # them. The figures move with every capture, so the panel grid is masked.
  - id: platform-health-connections
    path: /web/platform?open=server-server
    alt: "The Requests panel scrolled to its database rows: Pool In Use against the pool's size, Pool Waits against Pool Acquires with Pool Wait Time beside them, then Database Connections Held against the database's limit, Idle In Transaction against those held, and the Oldest Transaction age under them."
    steps:
      - action: wait
        selector: "[data-testid=server-panel-requests] tr[data-testid=panel-row-http-request-duration-max][aria-expanded]"
        timeout: 150000
      - action: hover
        selector: "[data-testid=panel-row-db-transaction-oldest-age] td:last-child"
    mask:
      - "[data-testid=platform-version] >> xpath=ancestor::div[3]"
      - "[data-testid=platform-uptime] >> xpath=ancestor::div[3]"
      - "[data-testid=section-pipeline] [data-testid=section-summary]"
      - "[data-testid=server-panels-server] .grid"
  # The outposts section opens under the folded ones, so the table sits at a
  # fixed position under the header.
  - id: platform-health-outposts
    path: /web/platform?open=outposts
    alt: "Platform health with the outposts section open under the folded ones: one row per outpost, its liveness pill and health, and every group of platform keys (Checkin, Schedule, Commands, Worklist and Loss) in view, headed in two or three lines so the table fits the page."
    steps:
      # The lab's outpost never checks in, and the outpost-silent alarm raises
      # partway through a capture: the liveness pill reads healthy before and
      # outage after, so the shot holds until the alarm has landed (#2168).
      - action: wait
        selector: "table >> text=outage"
        timeout: 60000
        message: "the outpost-silent alarm never raised, so the liveness pill never read outage"
    mask:
      - "[data-testid=platform-version] >> xpath=ancestor::div[3]"
      - "[data-testid=platform-uptime] >> xpath=ancestor::div[3]"
      - "[data-figure=checkin-age]"
      - "[data-testid=section-pipeline] [data-testid=section-summary]"
  # This shot hovers the Worklist Pull Loss header and opens the key's
  # description. The lab's outpost never checks in, so its figures read not
  # reported.
  - id: platform-health-outpost-worklist
    path: /web/platform?open=outposts
    alt: "The outpost table with the Worklist Pull Loss header hovered: its tooltip says the figure is the share of the outpost's worklist pulls the bus refused or the outpost could not read, 0 healthy and 1 an outpost running a stale worklist. The lab's outpost has never checked in, so its figure reads not reported."
    steps:
      # Same table as platform-health-outposts: hold until the outpost-silent
      # alarm has raised, so the row's tone and pill read the same every run (#2291).
      - action: wait
        selector: "table >> text=outage"
        timeout: 60000
        message: "the outpost-silent alarm never raised, so the liveness pill never read outage"
      - action: hover
        selector: "[data-testid=platform-outposts] button[aria-label='Worklist Pull Loss']"
      - action: wait
        selector: "[role=tooltip]"
    mask:
      - "[data-testid=platform-version] >> xpath=ancestor::div[3]"
      - "[data-testid=platform-uptime] >> xpath=ancestor::div[3]"
      - "[data-figure=checkin-age]"
      - "[data-testid=section-pipeline] [data-testid=section-summary]"
  # The ingest hop's explainer: what it does, what counts as lost there and
  # the keys it is read from are the hop's own text; its components column
  # holds the server's figures once a window lands, so it is masked with the
  # rows above. It waits for the server's panels, as the shots above do, so the
  # panel set under the explainer is filled and masked the same way.
  - id: platform-health-hop
    path: /web/platform?open=pipeline,server-server
    steps:
      - action: wait
        selector: "[data-testid=server-panel-requests] tr[data-testid=panel-row-http-request-duration-max][aria-expanded]"
        timeout: 150000
      - action: click
        selector: "[data-testid=pipeline-hop-ingest]"
    alt: "Where work is lost on Platform health with the Ingest hop open: what the server's ingest takes in and hands on, what counts as lost there, the three delivery keys it is read from with their descriptions, and its components with their share."
    mask:
      - "[data-testid=platform-version] >> xpath=ancestor::div[3]"
      - "[data-testid=platform-uptime] >> xpath=ancestor::div[3]"
      - "[data-testid=pipeline] [role=group] >> xpath=.."
      - "[data-testid=pipeline] ol >> xpath=.."
      - "[data-testid=pipeline-hop-detail] > div:nth-child(2)"
      - "[data-testid=section-pipeline] [data-testid=section-summary]"
      - "[data-testid=server-panels-server] .grid"
walkthroughs:
  - id: read-platform-health
  - id: find-where-work-is-lost
  - id: watch-an-impaired-device
---

Omniglass monitors a fleet, and it is a fleet of its own: a server, a database and the outposts that
collect. **Platform health** is Omniglass watching itself. It answers one question, whether the
platform is well, and it answers it the way you would answer it about any system: from the samples
on the platform's own components.

Open it from **Platform health** under Admin in the sidebar, or from the **Platform** tile on Home, which
carries the platform's health and how many outposts are not up. You need `outpost:read` to open it; the
tile and the sidebar entry are hidden without it, and Admin shows it to an `outpost:read` holder who has
none of its other tabs.

::screenshot{#platform-health}

## The sections

Under the header the page is four sections, each folded to one line: its name, a reading and the one
number that matters. The first screen therefore answers whether the platform is well and, if not,
where, with nothing opened:

- **Where work is lost**: the end to end loss over the last hour, and the hop it is worst at when
  there is any, or `0% lost end to end`.
- **Server**: the server's health, and its open alarms with the panels they flag (`1 open alarm,
  Ingest flagged`), or `no open alarms`. Each server has its own section.
- **Outposts**: how many are up (`3 of 4 up, 1 not up`).
- **With a simulator**: the worst gap nothing explains (`losing at published, not landed (8.3%)`), or
  `no loss` and how many devices the simulator serves. It appears only with a simulator connected.

Every line is derived from the figures the page already reads; the page adds no threshold. Click a
section's line, or tab to it and press Enter or Space, to open it. A closed section reads nothing it
does not need: the server's sparklines load only when you open it. What is open is held in the
address (`?open=pipeline,server-server,outposts,simulation`), so a reload, the back button and a
shared link keep the sections you were reading. The Lab instance banner under the top bar says when the
page is on a lab; the page does not say it a second time.

The server panels in this screenshot draw an hour of made-up history, seeded for the capture so its
sparklines run the full hour; your own lab's draw what its server has measured since it started. The
capture's lab has no outpost, so the ingest, push, bus request, telemetry ack and slow query rows still
read **not reported**: a
windowed figure no one writes goes unreported after two report windows, however much history it has.

## The header

- **Platform** is the health of the platform system, the system every outpost and every server is
  a component of. It links to that system's own view, which explains the health the way every
  system's view does, so the reasons are written once.
- **Version** is the build the server runs, written by the server on its own platform component
  each time it boots.
- **Up for** is how long the server has been running: the page's read time minus the start time
  its boot wrote. A restart moves the start time forward.

## Where work is lost

Open **Where work is lost** to see it draw the path a collected item takes from the run that
produced it to the store, one hop at a time, in the order an item crosses them:

- **Outpost**: the outpost's spool, from a run's output to the stream. An item is out when the stream
  acks its batch, and lost when the spool drops it at a cap, the bus refuses it, it never encodes,
  or (one of the outpost's own log lines) its bounded log buffer drops it.
- **Ingest**: the server's ingest, from the stream to the store. An item is out when it is stored,
  coalesced or had already landed (a replay is not a loss), and lost when it is refused, orphaned,
  or its batch is terminated whole.

Every hop is read from the same three keys, written by the component that runs the hop:
`delivery-in-count`, `delivery-out-count` and `delivery-loss-ratio`, one series per item kind
(metric, property, event, log) as the instance
([how each hop counts](/architecture/messaging/#measuring-the-pipeline)). So one rule reads every
hop: its **loss** is the share of what it took in that it did not hand on, `(in - out) / in`, over
the last hour's summed counts across every component on the hop. It is never an average of the
components' ratios: an outpost that lost 1 of 2 and one that lost none of 98 are a hop that lost 1 of
100, 1%. **0% is healthy**, and a hop above 0 is tinted so it stands out.

- **End to end** is the share lost anywhere on the path: one minus the product of each hop's
  survival, `1 - (1 - a)(1 - b)`, so two hops losing 1% each lose 1.99% end to end, not 2%.
- **All, Metric, Property, Event, Log** read the figures for every kind summed or one kind alone.
  A kind shows only once a hop has carried it.
- A hop that has written nothing yet reads **not reported**, never 0: a 0 would claim it measured
  no loss. A hop with series but nothing in over the hour shows its zero counts and **nothing in**,
  no ratio.

Select a hop for its explainer: what it does, what counts as out and as lost there, the keys it is
read from with their descriptions from the [metrics catalog](/admin/metrics/), the class of
platform component that records it, and each component's own share. Each component links to its
platform component, where its delivery series live with their history.

::screenshot{#platform-health-hop}

A device that does not answer is not lost work. It is a fact the outpost collects and hands on, and it
lands on that device's component: its probe reads it down, its due polls are held and counted as held
polls (a poll caught in flight as it went dark counts as a poll failure), so the outpost hop still
reads 0 while a broken device answers nothing. A hop's loss is work the platform itself dropped.

The path starts at the outpost's spool. The outpost hop's loss by cause (a spool cap, a bus refusal,
a dropped self-log line, an encode failure) is not drawn here: each batch's ledger carries it, and a
lab run reads it per kind ([reading the delivery table](/developer/lab-measuring/#reading-the-delivery-table)).

Outposts write the figures of the **schedule** hop, whether each run the worklist asks for is run, at the instance `schedule/{kind}` on their own component, where its series read. The page does not draw it as a hop.

## The server panels

Each server has a section: its line carries the server's name, its health and how many alarms are
open on it, and opening it shows the panel set; a link inside leads to the server's platform
component. The
four panels are **Requests**, **Ingest**, **Queues** and **Retention**, and the keys in each are the
groups the platform view returns for a server, so the page holds no key list of its own. The page is
the summary, not the whole record: every figure a server or an outpost writes of itself is either on it
or kept off it on purpose, with a reason a test holds, so a new gauge cannot go missing quietly. What
stays off (each process's runtime figures, the bus's pull counts, the retention pass's
own bookkeeping) reads on the component page the server's name, or an outpost's row, opens.

A panel row is one key: its last hour as a sparkline beside its current figure. Click a row, or tab
to it and press Enter or Space, to open the full chart beneath it, and again to close it. Hover a key's name, or tab to it, for what
it measures, the description from the [metrics catalog](/admin/metrics/); the tooltip links
onto the key's series on the server's platform component, the same component view any device has.
A key the server has not reported reads **not reported**, never 0, and has no sparkline. A key the
server writes only for a window that saw something (a request, a landed batch, a slow query) is
that window's figure, so it reads **not reported** again once two report windows pass with nothing
new, instance by instance: an ingest lag from before the fleet went quiet is not shown as
today's. The gauges the server samples every window, and the retention facts its hourly pass
writes, read their latest however old. A pair
that only reads against its bound (a pool's connections in use against its size, the oldest
partition's age against the retention window, the ack floor against the stream head) reads `a / b`, and byte sizes read in KB, MB or GB.

A panel turns amber, and names the alarm, only while an alarm is open on one of its keys. The seeded
rules on the server's keys raise those alarms; the page adds no threshold of its own, so an amber
panel is the same open alarm the console shows everywhere else.

Each open panel's sparklines are one [view binding](/architecture/views/#bindings-the-scoped-read-of-the-sample-store):
the panel reads its keys' last hour once, then follows the server's new samples live over the page's one
stream, so a line moves as the server records instead of on a poll. A closed section reads no series:
its figures are already on the page, and its sparklines load when you open it.

### Requests

How the API is answering, measured inside the server for every request by its method, route
template and status class. The slowest routes and the busiest are each ranked, highest first, as
the server cut them from its newest report window: a window is a minute by default, so a ranking
is the last minute's, and a route that went quiet drops off it. Below them sits the database's side
of a request: the queries that ran past the slow-query threshold, then the server's pool and the
database's own connections, each read as a ratio so a figure means the same at any traffic.

::screenshot{#platform-health-connections}

The pool, from the server's side. **Pool In Use** reads the connections checked out against the
pool's size, `a / b`. **Pool Waits** reads the acquires that found the pool exhausted and had to
wait against **Pool Acquires**, all the connections the pool handed out in the window: `a / b`, the
share of requests for a connection that queued. 40 waits of 50 acquires is a starved pool and 40 of
50,000 is a blip, which a bare count could not say. **Pool Wait Time** is the time those waits
cost in all, in milliseconds. Healthy is `0 / n` and 0 ms. A nonzero ratio means requests queued on
the pool's cap; if In Use sits at its size, the cap is the ceiling.

The database, from its own side. A pool sees only the connections it opened, so Postgres can run out
while every pool shows headroom: a `migrate`, a lab measure, a `psql` session or a second server each
hold connections the pool never counted. **Database Connections Held** reads every client backend
Postgres lists against its limit, `a / b`, where the limit is `max_connections` less
`superuser_reserved_connections`, the share an ordinary role may take. Near the limit, the next
client, the pool included, is refused. **Idle In Transaction** reads the connections sitting inside
an open transaction against those held, `a / b`, and 0 is healthy: each such connection holds its
slot and its locks and keeps vacuum from reclaiming rows, a leak that shows nowhere until something
fails. **Oldest Transaction** is the age in seconds of the oldest open transaction in any state, the
context for the count: a figure that only climbs is a transaction nothing is finishing. The server
reads these from `pg_stat_activity` each window; a role that is not a member of `pg_monitor` sees
every connection counted but not the state of another role's, so its idle-in-transaction count and
oldest transaction cover only its own sessions. A window the database cannot answer writes no
figure rather than a 0.

Last, what the outposts asked of the server over the bus. **Bus Request Failures** reads as a
share of **Bus Requests**, `a / b`, one row per path (an outpost's heartbeat, its command pull, its
command report): the requests the server failed beside those it handled, in the window. A path that
answered everything reads `0 / n`, healthy, not **not reported**: the server writes the 0 beside
every window of requests, so a missing figure means no requests, never no failures.

### Ingest

How far behind the pipeline that lands telemetry runs. **Ingest Lag** is the time from a sample's
timestamp to the commit that landed it, averaged over the window's batches, so it reads how stale
the figures on every other page can be; **Ingest Lag (max)** beside it is the oldest sample's. The
sample's time is the outpost's clock, so an outpost whose clock is skewed reads as lag. Then the batches
and samples landed in the window. The server hop's delivery (the items of each kind it took in,
handed on and lost, as a loss ratio where 0 is healthy) lands on its platform component every window
and is read as the Ingest hop under [where work is lost](#where-work-is-lost). An oldest sample more than 30 seconds behind for two minutes raises the seeded Ingest lag high alarm,
which turns this panel amber.

Below them, the push lane's front door. Every push and webhook post waits for the server's
one publish turn, and a wait past 5 seconds is refused with `503`, so **Push Lane Refusals** reads as
a share of **Push Lane Publishes**, 0 when healthy, and **Push Lane Turn Wait** at the 99th
percentile and at worst says how close the lane runs to refusing. A refused push minted nothing, so
it is not on the Ingest hop's figures: this pair is where it shows. The lab reads the same figures as
the [publish row](/developer/lab-measuring/#reading-the-push-lanes-turn) of its delivery table.

### Queues

What is waiting. The telemetry batches not yet delivered to the server's consumer and those
delivered but not yet acknowledged, the calculations waiting to run, the outbox's queued effects
and how long the oldest due one has waited, and the share of the window the telemetry lane spent
busy. A lane near fully busy with a backlog that only grows is a server that cannot keep up,
usually before any figure elsewhere moves.

The server's own sweeps (settling commands an outpost never reported, evaluating event rules) read the
same way: **Sweep Failures** against **Sweeps**, `a / b`, a row per sweep, `0 / n` when every pass in
the window succeeded. **Telemetry Ack Failures** counts the batches the server landed but could not
confirm to the bus, which the bus redelivers; it reads 0 in any window the consumer acked, so a
figure above 0 is the only one that needs reading.

**Telemetry Ack Floor** reads against the **Telemetry Stream Head**, `a / b`: the sequence at and
below which the consumer has answered every batch, beside the newest batch the stream stored. The
gap between them is the backlog in sequences, healthy small and not growing. A floor that reaches a
head read earlier means every batch stored by then has landed or been dropped, even while later
ones are in flight; the lab's delivery read settles on exactly that before it counts loss.

### Retention

Whether old data is dropped on time. **Retention Behind** has a row per lane: 0 when the lane's
last pass caught up with its window, 1 when it stopped short or failed. A lane that stays at 1
raises the seeded Retention behind alarm. Beside it, the rows each pass deleted, the oldest metric
day's age read against the retention window (steady at about the window plus a day once retention
keeps up), and the database's size with each table's. **Retention Pass Failures** is the last pass's:
0 on a clean pass, 1 when it failed, and like the pass's other facts it reads its latest however old.

## The outpost table

::screenshot{#platform-health-outposts}

One row per outpost. **Status** is the same liveness pill the [Outposts](/operator/collection/)
page shows (`up`, `down` or `never`), judged at the same moment the uptime is, beside the outpost's
health. A row's tone is that health: the seeded rules on the platform keys decide it, and the
page adds no threshold of its own.

The columns are the platform keys, grouped:

- **Checkin**: how long since the outpost last checked in.
- **Schedule**: how late its collection ticks run, and how many overran or were skipped.
- **Commands**: how many commands wait for it, the oldest one's age, and how many are stuck or
  expired.
- **Worklist**: **Worklist Pull Loss** is the share of the outpost's worklist pulls in the newest report
  window that the bus refused or the outpost could not read, as a percent. An outpost whose pull fails keeps
  running its last worklist, so every other figure can read healthy while no change made since (a new
  task, a rotated credential, a gate) reaches it. 0% is healthy and anything above it turns red; a
  window with no pull carries the last pull's outcome, so an outpost refused on every pull reads 100%
  until one is served, an outpost never served its first worklist included: it heartbeats and reports
  while it waits, so it reads refused rather than down. Two minutes at 100% raises the seeded **Worklist stale** warning on the outpost's
  platform component, cleared by the first pull served.
- **Loss**: **Outpost Loss** is the outpost's own share of [where work is lost](#where-work-is-lost): the
  end to end over the last hour of the hops its own component records (the outpost hop), every
  kind summed. 0% is healthy; an outpost whose hops took nothing in reads **not reported**. Its series
  are on the outpost's platform component, one per kind.

Hover a column's header, or tab to it, for what the key measures; the text is the key's description from the
[metrics catalog](/admin/metrics/), not prose written into the page. A figure the outpost has
never reported reads **not reported**, never 0: a 0 would claim the outpost measured nothing wrong.

::screenshot{#platform-health-outpost-worklist}

The overrun, skip and expired columns are counts over a window (the collection report window, or
the server's command pass for expired commands), written every window, 0 when nothing happened. So a
count is the newest window's: an outpost that skipped five polls last week and none since shows 0 today.
Expired commands are the newest pass's total, the undelivered and the unexecuted together; the
outpost's platform component splits them by instance.

Click a row to open the outpost's **platform component**, the same component view any device has.
Each figure on the row is a series there, with its history. The arrow at the end of the row opens
the outpost in the Outposts page instead, where enrollment and editing live.

## Without a fleet-wide read

The rows are every outpost, so the page needs a fleet-wide `outpost:read`. If yours covers only some
locations, the page says it needs a fleet-wide outpost read instead of listing a partial fleet, and the
Home tile reads the same.

The platform components belong to no location, so only a fleet-wide (all-scope) read reaches them.
If your component read is scoped to part of the fleet, the page still lists every outpost with its
pill, and one line says the platform figures need a fleet-wide read: the figures are left out, not
shown as zero, and the server panels are left out whole. Where work is lost is left out with them,
and the Loss column reads not reported. Without a fleet-wide system read the Platform health reads
`-`.

## With a simulator

While a [simulator](/operator/simulation/) is connected, and you hold `simulation:read`, the page
gains a section below the outposts: the same condition that shows **Simulation** in the sidebar, so the
two appear and disappear together. Everything above it is the platform's own account of itself. The
simulator is the one witness outside the platform: it counts what each simulated component saw arrive and
how it answered, while the outpost counts what it sent and the server counts what landed. Set side by side,
the two accounts **close the loop**: anything lost between them is a gap the page counts, not one it
infers. Only a simulator can say what a device was asked, so a fleet of real gear shows no section.

### The closed loop

Each outpost with a simulator gets a card. Its first figures are the telemetry batches the server landed
for the outpost over the window and the most requests the simulator held at once. An outpost's command queue
depth is a column of the outposts table (**Pending Commands**), read from the platform's own keys.

The gap table is the loop itself, one row per hop a request or a batch travels:

- **connect, not accepted**: connections the outpost opened that no listener on the simulator accepted,
  pooled over every listener on the outpost, so its protocol reads `any listener`.
- **sent, not received**: requests whose bytes left the outpost that the simulator never received.
- **received, not settled**: requests the simulator received and never finished, with an answer, a
  refusal or an error.
- **answered, not returned**: answers the simulator gave that the outpost never got back.
- **published, not landed**: telemetry batches the bus acknowledged that never landed on the server.
- **spool dropped**: batches the outpost's spool gave up on.
- **unhit endpoint**: a poll target due at least twice over the window that the simulator saw nothing for.

Each row is a **loss ratio**, like every health figure in Omniglass: what was lost at the hop over what
went into it, 0 healthy, with both counts beside it. A hop nothing went into reads `-`, never 0 and never
a division error. Every gap is a lower bound: a request still in flight at the window's end, an answer
late past the outpost's timeout, a batch landed just outside the window could each hide a loss, so
**Masked by** names that term, with its count when it has one. The worst gaps sort first.

Below the gaps, the protocol table says what each protocol drew from the simulator over the window:
connections **Accepted**, requests **Received** and **Answered**, the simulator's own p95 service time,
the outpost's **Poll targets** on the protocol, and the most requests it held at once. A probe that only
connects (a tcp reachability check), or logs in and asks nothing, draws a connection and no request, so
those rows count accepted connections beside 0 received. The device table lists the simulated components a page at a time (25 rows), with the requests each
received by protocol. A filter above it narrows the list by name, system or location, every word of what
you type, so a name the seeded fleet repeats (`amp-1` in four rooms) is told apart by the system and
the locations from the root down that sit beside it. The **State** column is never blank: a device is
**answering**, **impaired** (the simulator impairs it on purpose), or **due, never seen** (a poll
target due over the window that saw no request); the ones that need a look sort first. A device's name
opens its drawer on the Simulation page.

### The sliding window

The simulator's and the outpost's counters only grow from the moment each starts, so a total since start
would carry an hour-old loss into every read after it. Instead the server reads each outpost every minute
and keeps its recent reads: the window is the last ten minutes, and it slides a minute with each read.
Each read is a bracket of three, the simulator, the outpost, the simulator again, so a request in transit
between two reads lands inside the bracket and never reads as a gap. Batches are counted by the time
they landed, through the read after the window's end, so one the bus acknowledged just before the end
has time to land. The card's header names the window's start and end.

A lab brackets faster, so its window fills in seconds: every 10 seconds (a 100 second window) on a
lab you run, every second (a 10 second window) on the throwaway labs the tests and walkthroughs run.
`OMNIGLASS_CLOSED_LOOP_BRACKET` sets it on a server, from `1s` to `1m`. To count which poll targets
were due, the server also has to know how often the outpost polls: set
`OMNIGLASS_CLOSED_LOOP_HEARTBEAT` and `OMNIGLASS_CLOSED_LOOP_PROBE_EVERY` to the outposts' `--heartbeat`
and `--probe-every` (the lab sets all three). The window lives in the server's memory, per process: a
server that restarts starts it over, and nothing of it is stored.

### How each gap reads

- **warming up**: the server does not hold a window and the read after it yet. The card says so and
  shows no number, since a count from a partial window would read as a whole one. After three reads
  the window is one bracket long; it grows a bracket at a time to ten, then slides.
- **loss**: nothing explains the count, so a gap above 0 is a fault, and its row and ratio turn red.
- **impaired**: the outpost's simulator has an [impairment](/operator/simulation/#break-it-on-purpose)
  applied, which loses traffic on purpose below the simulator's view. The gap is expected, not a
  fault, and reads blue. The attribution is outpost-wide: every gap on that outpost reads impaired while
  any device on it is. A fresh lab plants three faults as impairments (see
  [three faults the lab starts with](/operator/simulation/#three-faults-the-lab-starts-with)), all at the
  headquarters, so on its outpost (`edge-hq`) every gap carries the label and the faulted devices' own drops keep their protocol's gap above 0
  until a presenter lifts them. Once the window slides past the repair, it clears.
- **restarted**: a counter went backwards inside the window, because the outpost or its simulator started
  again, or the fleet the simulator serves changed (a device added or removed, or the simulator's
  first sync of its fleet). A request sent to a device the simulator had not bound yet is never
  received, and is no loss of the path. No figure from that window means anything, so the card says
  so and shows none until the window slides past the restart or the change. That is the ring's span
  plus two brackets (a window of sliding brackets, so a few minutes at the defaults), which is the
  stretch with no measured reading after a real fleet change.
- **a target the simulator does not serve**: the outpost's worklist and the simulator's device list move
  on their own clocks (the simulator re-pulls every 10 seconds), so for a moment the outpost polls a device
  the simulator has not bound yet, or one it has stopped serving, with no change to the served fleet
  inside the window. The simulator names the devices it serves, and the polls sent to any other target
  print as masked on the gap, never as loss. A real loss on a served device still reads loss. A fleet
  past 2000 devices is not named, so nothing is masked this way.
- **not observed by the sim**: the kernel answers it (a ping), so the simulator never sees it.

An impairment that drops packets shows where the protocol rides on them. Snmp is datagrams: a dropped
request is gone, so the outpost counts it sent, the simulator never sees it, and **sent, not received**
opens. Tcp retransmits what it loses, and a connect that never completes sent nothing, so loss on a tcp
device slows it but opens no gap. The walkthrough below drops an snmp device's packets and watches the
gap open and clear.

## From the CLI

`omniglass platform health` reads this page for a terminal or a script: the health values, the open alarms,
each hop's loss and the end to end, the outposts with loss, and every failure above zero, as one table or
`--json`, exiting nonzero when the platform is not healthy or a part of it is not visible to the token.
The [CLI reference](/reference/cli/platform/#omniglass-platform-health) lists its sampling flags.

The page is one read of the platform view, so `omniglass view platform list` returns the same
answer: the system health, each server's build and start time with its panel groups (each key's
current figure, a ranked key's routes, and the alarms open on the server), the outpost key groups,
each outpost's health with its current figures and its `loss`, and the `pipeline` with each hop's
figures per kind and per component. A key an outpost has not reported is absent from its `figures`,
and a hop or an outpost with nothing to compose has no `loss`, never zero, so the command reads
not-reported the same way the page does.

`omniglass view platform simulation list` is the simulation section's read (`simulation:read`, and a
fleet-wide component read, since an outpost's window spans every device it simulates): each outpost's window
state, start and end, its gaps with their ratios and readings, its protocols and its devices.

## Walkthroughs

From Home, open the tile and read the header and each section's one-line reading, open where work is
lost and read each hop as a loss ratio and the outpost hop's explainer, open the outposts and the
simulator's gaps, then open the server's panels on the Requests panel and follow the slowest route's
figure from its tooltip onto its series on the server's platform component.

::walkthrough{#read-platform-health}

Read where work is lost at 0, open a hop's explainer, break a simulated panel, watch the outage
land on the panel (it reads down and its polls are held) while the outpost hop stays at 0, and follow
the outpost's row in the outpost hop to its delivery series.

::walkthrough{#find-where-work-is-lost}

On a lab with a simulator, drop every packet toward one snmp device from its drawer, watch its gap
open on Platform health read as impaired, then repair it and watch the gap return to 0 as the window
slides past.

::walkthrough{#watch-an-impaired-device}

## Limits today

- **The schedule hop is not drawn.** The path starts at the next hop; the schedule hop's figures are written but not shown here. Tracked in [#1739](https://github.com/hyperscaleav/omniglass/issues/1739).
- **The device table omits answers.** It does not show what each device answered. Tracked in [#1721](https://github.com/hyperscaleav/omniglass/issues/1721).
- **Cadence is told to the server.** Each outpost does not report its own cadence; the server is told it. Tracked in [#1722](https://github.com/hyperscaleav/omniglass/issues/1722).
- **Impairment attribution is per outpost.** A gap reads impaired when any device on the outpost is impaired, not by the protocol the impairment touched. Tracked in [#1662](https://github.com/hyperscaleav/omniglass/issues/1662).
- **A dropped tcp connect opens no gap.** The outpost does not tally each dial, so loss on a tcp connect slows a device without opening a gap. Tracked in [#1723](https://github.com/hyperscaleav/omniglass/issues/1723).
