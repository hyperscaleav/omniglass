---
title: Outposts
description: "How an outpost works: it pulls its worklist, runs each task on its own interval through its endpoint's lane, holds sessions, gates on reachability, and ships what it collects once."
sidebar:
  order: 402
---

An **outpost** is a collection process placed near the fleet that runs tasks and commands over
endpoints and reports back. It is the same `omniglass` binary in its `outpost run` mode. It pulls its
**worklist** from the server, runs the work on the spot, parses what it reads at the edge, and ships
the results over the bus. To operate outposts, see [the operator collection guide](/user-guide/collection/outposts/); what
an outpost runs is described by [collection](/concepts/collection/), and what it reports of its
own health by [self-monitoring](/developer/architecture/self-monitoring/).

## The outpost

An outpost follows the identity triad. Its **`id`** is the immutable key every reference stores
(`endpoint.outpost_id`). Its **`name`** is its fleet address: the token in every bus subject it uses
and its enrollment identity, so it has no `:rename` (moving it would move a live subject) and the
`PATCH /outposts/{name}` body carries no name. Its **`label`** is the friendly string.

Its optional **location** is descriptive, not a scope: an outpost serves the whole fleet, and the
location clears if that location is deleted. The create and update still resolve the location within
the caller's own `location:read` scope, so a location outside it is refused as absent.

An outpost is a **taggable owner**: [tags](/concepts/values/tags/) whose `applies_to` includes `outpost`
bind to it directly, with no cascade. Creating an outpost (`outpost:create`) does not enroll it;
enrolling is a separate act (`outpost:enroll`, [below](#enrollment)). Decommissioning
(`DELETE /outposts/{name}`, `outpost:delete`) deletes the outpost and cascades its endpoints, their
derived tasks, its tags, its self-logs, its [platform component](/developer/architecture/self-monitoring/) and
its credential. The telemetry it collected from a component's own endpoint stays. What its platform component reported about
other components and systems goes, and the delete
[says how many lose some](/concepts/fleet/relationships/#deleting-a-service-deletes-what-it-reported) first.
It takes the right to edit each of them, so `outpost:delete` alone is not enough when there are any.

An outpost acts only for itself. Its bus credential is permitted only its own subjects, and the
server's landing pool confines what it lands to the tasks placed on it: a batch group for another outpost's
task is dropped, warned about once per outpost per minute and counted on the outpost's
`orphaned_batches` and `last_orphaned_at`. A batch for a task that was deleted in the meantime (its
device was removed while it was being collected) is dropped and counted the same way. In the
delivery ledger it reads `task-gone`, not `orphaned`: the operator deleted what it measured, so it is
accounted for and not loss.

### Serving its own simulated components

`omniglass outpost run --simulate` runs the [simulator](/concepts/collection/simulation/#in-the-outposts-own-process)
in the outpost's own process, and the outpost collects from it as it would from hardware. The
simulator holds the outpost's identity, so there is no second enrollment.
Its flags, the privileges each needs and how to run it are on
[running a simulator](/deployment/simulator/); the [lab](/developer/contributing/lab/) runs its outpost this way.

## Getting its instructions

The **worklist** is everything placed on the outpost, resolved by the server: each task with its
driver function baked (its request, schedule and emits, each emit's lane fixed at attach), its
driver's `session` block and ladder, its inputs, and the secrets it holds
([ADR-0135](/developer/architecture/decisions/adr-0135/)). The
outpost never sees a driver spec, and keeps no endpoint config apart from its last worklist.

A reply travels **grouped by endpoint**: an endpoint's fields (params, ladder, learned pin, last
rejection, connection fingerprint) ride once however many tasks run over it, and the task specs,
session blocks and credentials tasks share ride once in dictionaries a task names by index
([ADR-1583](/developer/architecture/decisions/adr-1583/)). The
reply also carries a `config_generation`, the newest `updated_at` among the outpost's endpoints, which
moves at operator pace, never at telemetry pace.

A poll's interval is its driver's `schedule.every`.

### Pulling the worklist

The pull runs on its own goroutine and interval, apart from the heartbeat (`--worklist-every`, 30 s by
default, each wait jittered within 10%), over request-reply on `og.v1.worklist.<outpost>`. A pull
that fails never stops the outpost
([ADR-1577](/developer/architecture/decisions/adr-1577/)):

- **Retried, never fatal.** Every pull, the first included, retries on a jittered backoff from 1 s to
  a 30 s cap, each failure logged at WARN. After the first success a failed pull keeps the last good
  worklist, every task and session of it. Before it, the outpost still heartbeats and reports itself,
  so an outpost refused from the start reads as up with its pulls refused
  ([ADR-1882](/developer/architecture/decisions/adr-1882/)).
- **Counted, so a stale worklist reads as loss.** Keeping the last worklist hides the failure, so the
  outpost reports `worklist-pull-loss-ratio` every report window, and the seeded `worklist-stale` rule
  warns when it holds at 1 ([self-monitoring](/developer/architecture/self-monitoring/#self-monitoring-every-outposts-account-of-itself)).
- **Failed whole by the server.** A worklist the server cannot read in full, or one still over the
  bus's `max_payload` once compressed, is answered with an `Omniglass-Error` header and no body. A
  database blip never reaches the outpost as a short worklist, which would tear down the sessions of
  the tasks it dropped.
- **Compressed past 64 KB.** A larger reply is gzipped and marked `Content-Encoding: gzip`.
- **Served from a bounded pool.** The outpost states its wait in an `Omniglass-Timeout` header. The
  server stamps each pull's arrival, queues it (up to 256) and answers it from a pool of workers (8 by
  default, held under the database pool's size). A pull past its deadline is dropped unread, one whose
  deadline passes mid-build is abandoned, and one that meets a full queue is refused at once as busy,
  so the outpost backs off rather than waiting out its budget.

The worklist grows only when an operator changes what the outpost runs or the outpost learns
something: a key pinned on first use or an endpoint's last rejection, each riding once on its
endpoint's entry.

One reply carries an outpost's whole worklist, so `max_payload` (1 MB) caps how much one outpost
can run: on the 3,000-system corporate seed, headquarters is about 463 KB gzipped.

### The change nudge

A scheduled pull alone leaves an edit waiting up to one interval. Instead, the commit of any write
that changes an outpost's worklist **nudges** that outpost, and it pulls at once
([ADR-1945](/developer/architecture/decisions/adr-1945/)):

- **The write announces, in its transaction.** It issues a Postgres `NOTIFY` naming each outpost it
  touched, which Postgres delivers only on commit, once per outpost. The writers are an endpoint's
  create, edit, `:retry` or delete (an edit that moves an endpoint names both outposts); a driver
  change to its spec; a secret's delete or field edit (the outposts of every endpoint that holds it and
  whose component it covers); a network link made or ended; a component
  rename or move; a location moved to a new parent; and a change to `collection.report_seconds`, which
  every worklist carries. A label-only edit nudges nothing.
- **The server forwards it.** The bus holds one listening database connection, outside the pool, and
  publishes an empty message on `og.v1.worklist-changed.<outpost>`. A dropped listener reconnects on a
  backoff; a change committed while it is down reaches its outpost on the next scheduled pull.
- **The outpost coalesces.** It subscribes before its first pull, folds a burst into one more pull, and
  pulls at most once every 200 ms. A backing-off pull is not cut short.

The nudge carries nothing, so a lost one costs only the wait for the next scheduled pull:
`--worklist-every` is how stale an outpost can be at worst, and the nudge is how fresh it is when
nothing is lost. Once a worklist lands, the outpost reconciles its held sessions and hands the new
tasks to its dispatcher at once, so a declared change is running within a second, with no restart and
nothing to apply. On the server, an endpoint edit or a driver spec change re-derives the affected tasks
in the same transaction, and a session whose
[connection fingerprint](/concepts/collection/#the-connection-fingerprint-and-the-layered-gate)
moved is recycled on the pull that carries it.

## The outpost-server protocol

The edge is **outbound-only**: an outpost often sits behind NAT, so the server never dials it. An
outpost is one authenticated client of the server's in-process NATS server, and every flow rides a
subject carrying its own name, which its credential alone is permitted:

| Subject | Shape | What |
|---|---|---|
| `og.v1.worklist.<outpost>` | request-reply | the worklist pull |
| `og.v1.worklist-changed.<outpost>` | server to outpost | the change nudge |
| `og.v1.heartbeat.<outpost>` | outpost to server | liveness and the outpost's release; the server stamps `last_heartbeat_at` |
| `og.v1.telemetry.<outpost>` | request-reply | telemetry batches, answered after the commit, [below](#delivery-a-batch-lands-once) |
| `og.v1.command.<outpost>` | request-reply | the command queue pull |
| `og.v1.commandstatus.<outpost>` | request-reply | a command's outcome, answered once the server has recorded it |
| `og.v1.run.<outpost>` | server to outpost, request-reply | an on-demand run, [below](#on-demand-runs-asked-answered-once) |

### Versions

Keep the server and its outposts on **compatible versions**. Before 1.0 the messages between them can
change in any minor release, so the major and minor version must match: 0.2.0 and 0.2.5 work together,
0.2.x and 0.3.x do not. A development build works only with itself
([ADR-3403](/developer/architecture/decisions/adr-3403/)). The server and the outpost apply the same
rule: the outpost sends its version with its heartbeat, its pulls and its data, and the server names its
own on each worklist reply.

An outpost on a version that does not work with the server is **paused**, and its status reads
**upgrade required**. It still checks in, so you can
see it, and it keeps collecting with the work it already had. But it gets no new work, commands or
on-demand runs, and the server accepts none of its data: it answers "paused", so the outpost holds each
batch in its spool folder rather than dropping it, and sends it once the two run compatible versions,
even across the restart an upgrade makes. Both
sides log a warning, and the outpost repeats its own every 15 minutes. Its components stay placed on it.
An outpost that needs an upgrade also raises a high alarm, **Outpost upgrade required**, on its own
component, so it shows in Alarms and reaches whoever is subscribed. The alarm clears once the outpost
is upgraded.

An outpost only a patch apart from the server (0.2.0 with 0.2.1) works as usual. The console marks its
version in yellow as a reminder to put both on the same version when you can. It also raises a
warning alarm, **Outpost version differs**, which clears when the versions match, or gives way to
**Outpost upgrade required** if the two fall out of step.

An outpost signs in with a [certificate of its own](#a-certificate-for-each-outpost).

### Commands: a durable server queue, a stateless edge

A command is issued server-side and queued in the database; the edge holds nothing durable. The outpost
pulls its pending commands, rendered for it over the driver's binding, on its heartbeat, actuates them
one at a time through each endpoint's lane, and reports each outcome. The pull itself marks a command
dispatched, and one never reported is redelivered or expires, so a restarted outpost loses nothing
([ADR-0136](/developer/architecture/decisions/adr-0136/),
[queue health](/concepts/telemetry/commands/#queue-health-each-outposts-command-queue-measured)).

### Delivery: a batch lands once

The outpost sends **at-least-once** and the platform lands each batch **once**
([ADR-0453](/developer/architecture/decisions/adr-0453/),
[ADR-0311](/developer/architecture/decisions/adr-0311/)).

- **One spool.** Every telemetry send (a task's samples, a collection failure, a session
  transition, the self-logs) goes through one spool. A task's result joins as a **group**, and the
  spool coalesces pending groups into one batch: it flushes after a second, or sooner when the next
  group would pass the batch's 512 KiB budget (half the bus's `max_payload` on a bus configured below
  1 MiB). A session's pushed samples flush at once.
- **Cut to fit.** One poll can collect more than a batch's budget: a meeting platform listing every
  device of a large fleet does. The spool cuts such a group into parts within the budget, each the
  same task at the same time with a run of its samples in order, so the bus never sees a batch over its
  payload and every sample ships (#3129). Each part carries the poll's whole table read, so the server
  holds every part's rows to the instance cap as it held the whole group's (a read over half the budget
  still leaves each part half the budget of samples, so it rides a few times, not once per sample).
  Only one sample larger than the budget, which no cut makes smaller, still rides alone.
- **Fixed at the flush.** The flush marshals the batch once and mints its `Nats-Msg-Id` (a UUIDv7), so
  every retry sends the same bytes under the same id. A batch counts as sent only once a server has
  committed it to Postgres and replied: the send is a request, and the reply follows the commit
  ([messaging](/developer/architecture/messaging/#ingest-a-batch-is-a-request)).
- **In order, never blocking.** One shipper keeps **one batch in flight**, the head of the spool, and
  sends the next only once the head is acked, so no caller waits on the server and the batches land in
  the order they were sent, across servers and retries, which the property lane's transition guard
  depends on. A batch not acked, because a server was busy, failed to land it or died, stays at the
  spool's head and is sent again under the same id after a wait that doubles from a quarter second to
  15 seconds, jittered so a restarted server does not meet every outpost at once; a connection that
  drops with the request in flight ends the wait at once. A copy of a batch a server already committed
  is held to a no-op by the server's batch **receipt**, whichever server takes it
  ([messaging](/developer/architecture/messaging/#delivery-a-batch-lands-once)). The connection buffers
  nothing across a reconnect and reconnects without limit. At shutdown the outpost keeps sending until the
  spool is empty or its bound ends.
- **Kept on disk.** Each batch is written to the outpost's **spool folder** as it is queued, one
  file a batch, and its file is removed once a server has it. The write happens outside the spool's
  lock, so a slow disk slows only that write: the queue, the other lanes and the shipper go on, and a
  batch can ship from memory while its file is still being written. So what the outpost has not sent survives
  a restart, a crash or an upgrade: the next start sends it first, under the id and bytes it was
  minted with, and the receipt keeps a batch the server already had from landing twice. The folder is
  `spool/<name>` under the data folder (`OMNIGLASS_DATA_DIR`, `/var/lib/omniglass` in the image), or
  `--spool-dir`. Give each outpost its own, on a volume that outlives its container: one outpost locks
  its folder, and a second is refused it. The queue keeps only a short record of each batch in memory and reads
  its bytes back to send it. A file the outpost cannot read is never dropped quietly: one a newer
  outpost wrote is left for that outpost, a damaged one is moved to `unreadable/` in the folder, and
  each is named in a warning at start. An outpost that cannot write its spool folder still runs, holding in
  memory at the memory caps below, and says so in a warning. That is the spool folder alone. The
  [identity folder](#a-certificate-for-each-outpost) must be writable when the outpost trades its token,
  or the outpost stops and names it.
- **Bounded, and told.** On disk the spool keeps at most 256 MiB (`--spool-max-mib`) or 12 hours
  (`--spool-max-age`, at most 20), and 50,000 batches; in memory, 10,000 batches, 16 MiB or 12 hours.
  A batch carried over a restart ages from when it was first queued. Past a cap
  it drops the oldest batch not in flight, says so once when it starts and once with the count when it
  drains, and makes the next tick resend current state (each held session's state and auth result,
  each listener's faults), so the server never keeps showing a session up that went down meanwhile.
  The 12-hour cap, and the 20-hour most it may be set to, sit inside the receipt's 24-hour horizon. A
  held batch whose file cannot be read back when its turn comes is dropped as `spool-unreadable` and
  told, and the batches behind it go on. A batch the bus can never take (over its
  payload limit, which the cut leaves only to a single oversized sample, or one a server refuses for
  good) is dropped and told rather than blocking every batch behind it.
  One edge sits at the caps: a batch in flight when the age or overflow cap drops it may still be
  committed by a server that stalled rather than died, and the batch after it, sent next, can then land
  before it. The caps are not changed for this; the edge is reachable only when a backlog has outlasted
  them.

Every batch carries a **delivery ledger**: the spool's boot id, a dense `seq`, the items of each kind
it carries and the items minted before it, and the highest seq below which nothing is still queued. A
batch that never lands leaves a hole the server counts by kind. The ledger also carries the outpost's
own losses: a drop at a cap or a bus refusal as a run of seqs with its cause, and items lost before
any batch carried them (self-log lines the bounded buffer dropped, a group that failed to encode) as
running totals. So the read can tell the outpost hop from the ingest hop
([the loss ratio](/developer/architecture/messaging/#accounting-every-item-the-loss-ratio)).

A restart mints a new boot, so batches still spooled when an outpost is killed can never settle. The
read names that boot unshipped and reads it as far as it landed, but cannot count what it held.

### On-demand runs: asked, answered once

The server can ask an outpost to run work now on `og.v1.run.<outpost>`, a request the outpost answers
once.
Nothing is queued: an outpost not connected is an answer (the API's 503), one that does not answer in
the run's budget another (504), and a run past the operator queue's cap is refused at once (429).

- A **preview** stores nothing and touches no held session; its excerpt is scrubbed of the credential.
  It takes the lane of the endpoint its transport and target name, or runs off-lane when it names none.
- A **run now** takes its endpoint's lane ahead of the scheduled work, borrows the endpoint's session,
  honors its gate, and publishes exactly as a scheduled run would; the schedule is untouched.

### Credentials at the edge

The server puts the exact secrets an endpoint holds into the worklist, each only while it applies to the
endpoint's component, so device secrets travel to the outpost, confined to the components placed on it. The outpost holds them in memory only
and never writes them; a rotated secret moves the connection fingerprint and recycles the session
([ADR-0158](/developer/architecture/decisions/adr-0158/)).

### Enrollment

An outpost is created server-side first. Pressing **Enroll** mints a per-outpost enrollment token
(`POST /outposts/{name}:enroll`), and the outpost claims its identity on first connect
(`POST /outposts:claim`). It sends the hash of the token's secret, never the secret, and is told where the
bus is and which certificate authority to check it by. It then trades the token for its own certificate over the
encrypted bus.

### An encrypted connection

The bus carries device passwords, so everything on it is encrypted with TLS. There is nothing to set up and
no way to turn it off ([ADR-1250](/developer/architecture/decisions/adr-1250/)).

- **The server makes its own certificate authority (CA)** at its first start and keeps it in Postgres, its
  private key sealed under the encryption key. Each server signs its own bus certificate with it, and renews
  it before it ends.
- **The outpost checks the server.** The part of the enrollment token after the dot is the CA's fingerprint.
  An outpost trusts the CA with that fingerprint and no other, so a stranger who answers instead of
  the server is refused, even when the claim itself ran over plain HTTP.
- **The bus's address does not matter.** The check is of the CA, not of a host name, so the bus can sit
  behind a load balancer or a tunnel. That hop has to pass TLS through, not end it.

An outpost started with a token that does not name the server's CA stops and says to enroll it again. That
happens after an upgrade from a release without TLS, and after the CA is
[replaced](/deployment/production/#replacing-the-bus-ca). One already running when the CA is replaced logs the
same advice and keeps trying. Either way the old tokens and certificates no longer sign in.

An outpost also checks the certificate's dates, so its clock has to be right to within a day.

### A certificate for each outpost

The server checks the outpost too. Each outpost signs in with its own certificate, so a token someone copies
later opens nothing.

- **The token works once.** On its first start the outpost makes a private key, saves it, and trades its token for a
  certificate. The key never leaves the outpost. After that the token is refused for any other key. The audit
  trail records the trade as a `certify` on the outpost, with the hash of the key it took.
- **The certificate is for one outpost.** The server writes the outpost's name on it, and it signs in as that
  outpost only.
- **It renews on its own.** A certificate lasts 90 days, and a running outpost replaces it in the last 30. If its
  folder will not take the new one (a full disk), it runs on with it and tries to save it every minute.
- **It can be ended.** Enrolling the outpost again, deleting it, or replacing the CA ends its certificate. An outpost
  still connected is cut off within about 15 seconds.

The key and certificate live in the outpost's **identity folder**: `identity/<name>` under the data folder, or
`--identity-dir`. Keep the folder private, and on a volume that outlives the container. An outpost that loses it
cannot use its old token, so enroll it again and start it with the new one. An outpost that cannot write the folder
stops before it uses its token.

An outpost that has its folder starts without a token. Leaving the token in its settings is still useful: if the
outpost is cut off until its certificate ends, it trades the same token again, for the same key, and is back on its
own. Without the token, enroll it again.

## Placement

A listener runs where its transport puts it.
A **webhook** is received by the **server**, which a cloud sender reaches over public HTTPS and an
outpost behind NAT cannot, so a webhook endpoint takes no outpost and its URL is the server's
(`/api/v1/webhooks/<token>`).

### Server collection

The **server collects by default** ([ADR-3513](/developer/architecture/decisions/adr-3513/)). An
endpoint with no outpost, and no [binding](#where-an-endpoint-is-collected) above it, is collected by the server, and an endpoint can be pinned to the server
(`pinned_to_server: true` on create or update; `false` clears the pin). The server is a placement, not an
outpost, and it has no outpost row: a blank outpost already means the server, as it does for a
webhook. It runs the same engine in its own process. Nothing about it appears in an outpost list, a
picker or the outpost tables, and an outpost cannot take the name `_server`, which the server uses
only as an internal routing token.

- **One runner.** The server logs in to the bus with a secret it makes at start and keeps in
  memory, so there is no credential and no enrollment token. A clock lease picks the one replica
  that runs it, and it stops with the server.
- **Resolved when read.** The worklist, the change nudge, command routing and on-demand runs all
  resolve an endpoint's collector as its pin, else its bindings, else the server. Nothing is copied onto the
  endpoint, so placing it on an outpost later moves it with no other step.
- **Read as "the server".** An endpoint read carries `collected_by` (`outpost`, `server` or `none`),
  `pinned_to_server` and a `collection_note`. The console and CLI say "The server" where an outpost
  would be named.
- **Two settings.** `collection.server_enabled` (default on) turns it off: unplaced endpoints are then
  on no worklist, and a read says `collected_by: none` and why. `collection.server_private_ranges_allowed`
  (default allowed) is the switch for private address ranges.
- **An address guard.** An operator types a device's address, so the server checks every address it
  is about to dial. It never connects to loopback, link-local or cloud metadata addresses, or to the server's
  own interface addresses (read each time the engine starts), whatever any setting says. It connects to private ranges (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 and
  fc00::/7) while `collection.server_private_ranges_allowed` is on, which suits a self-hosted install
  that reaches its own network. A hosted install turns it off. The check runs on the address the
  connection really uses, so a host name that resolves to a refused address is refused too. A refused
  endpoint reads down, and its `reason` in the reachability read says which rule refused it. A change
  to the setting applies within about 15 seconds, with no restart. These rules cover the server only:
  an outpost dials the addresses it is told to, because it sits on the network it collects. One rule holds
  for both: a host name that resolves to a simulated address (`127.60.0.0/16`) is refused, since a
  simulated component is reached only by its address
  ([who may break a simulation](/concepts/access/identity-access/#who-may-break-a-simulation)).

**Upgrading.** Before server collection, an endpoint with no outpost was collected by nothing. After
you upgrade, the server dials every endpoint with no outpost pin and no outpost bound above it (a webhook
dials nothing), using the credentials attached to it. To review those endpoints first, turn
`collection.server_enabled` off before you upgrade, look at which endpoints have no outpost, then turn it on.

## Where an endpoint is collected

An endpoint is collected by the first of these that names a collector
([ADR-3514](/developer/architecture/decisions/adr-3514/)):

1. **The endpoint's own pin.** An outpost set on the endpoint, or `pinned_to_server`.
2. **The driver's declaration.** A driver whose spec says `collector: server` has its endpoints collected
   by the server ([ADR-3555](/developer/architecture/decisions/adr-3555/)). Most drivers say nothing, and this step names no collector.
3. **A component binding.** The nearest one up the component tree, from the endpoint's component
   to its root.
4. **A location binding.** The nearest one up the location tree, from the location the component sits in.
5. **The platform binding.**
6. **The server.** With nothing bound anywhere, the server collects, as in
   [Server collection](#server-collection).

This is the [cascade](/concepts/values/cascade/#placement-is-a-cascaded-value) with no system band. A
binding names an outpost, or names the server. A binding that names the server still beats one above
it, so a location can be carved out of a platform-wide outpost. A webhook is never placed.

Binding an outpost to a location makes every endpoint under it collect there, with no edit to the
endpoints. Removing the binding moves them back to what resolves above. The outposts whose work
changed are told at once, so the move shows on their worklists within a second.

Naming an outpost, in a pin or a binding, is held to what you can read: without a fleet-wide
`outpost:read` it must be one that already serves a location or component you can read
([which outposts you may choose](/concepts/access/identity-access/#which-outposts-you-may-choose)).

An endpoint and a component read both say where the endpoint is collected and why. The read has a
`placement` with the outpost and its source: `pin`, `driver`, `component`, `location`, `platform` or `default`
(the server), and the name of the component, location or driver the answer sits on.
`GET /components/{name}/effective-placement` lists every binding that reaches the component, the
winner and the ones it shadowed. A source you may not read is left out of the read.

The driver step is for the rare driver with one endpoint that only the server can reach, such as a
display driver whose endpoint talks to a service on the server's side of the network. The driver says it
once and no site has to pin that endpoint by hand. It is not how a cloud API is collected: a cloud API
gets its own standalone driver on one cloud component, and how its data fans out to devices is a separate
question ([#3556](https://github.com/hyperscaleav/omniglass/issues/3556)). The declaration covers every endpoint attached through the
driver and no other, so a component's other endpoints, on other drivers, still follow the bindings. A
pin on the endpoint still wins. Editing the driver's `collector` moves its endpoints, and the edit takes
`secret:bind` over each secret they carry, as any other move of an endpoint's collector does.

Deleting an outpost deletes its bindings. The endpoints under them fall back to what resolves above,
as if the binding had never been made; they never turn into the server's by accident of the delete.

Moving a component or a location to a new parent changes what binds it, and moves its endpoints with it.

An endpoint's own pin comes off with an empty `outpost` in an endpoint edit (`omniglass endpoint update
<endpoint> --outpost ""`), and the server pin with `pinned_to_server: false`. The endpoint then follows
its bindings again. A location read carries its own `placement` too, and
`GET /locations/{name}/effective-placement` lists the bindings that reach it. Both come from the same
queries that route the work, so what the console shows is what the outposts get.

A change of collector sends an endpoint's attached secrets to the new collector. Every write that changes
which collector an endpoint resolves to therefore takes `secret:bind` over each of those secrets, in the
caller's scope, as an endpoint edit does: setting or removing a binding, moving a component or a
location, clearing a pin, and deleting an outpost whose bindings its endpoints inherited. Without it the
whole write is refused with a 403 naming the secret, and nothing changes. A write that moves no endpoint
carrying a secret needs nothing more.

A site with two outposts splits its components by binding a location to each. A lost outpost's endpoints
wait until someone binds another outpost to the location or removes the binding.

## Running tasks

A task runs in one of two modes, **poll** (on its schedule) or **listen** (claiming what its endpoint's
held session or socket delivers); a held connection is a property of the endpoint's transport, not a
third mode ([collection](/concepts/collection/)). Either way the outpost locates and transforms
each emit at the edge and lands a `collection-failed` event for anything that does not parse.

Each kind of work runs on its own timer and its own bounded pool, so a slow device holds only its own
endpoint's lane, never the heartbeat or another endpoint's work
([ADR-1637](/developer/architecture/decisions/adr-1637/)):

| Kind | When it runs | Where it runs |
|---|---|---|
| heartbeat | `--heartbeat`, 30 s by default | publishes liveness, pulls commands, ships the spool, takes the dispatcher's window |
| worklist pull | `--worklist-every`, or at once on a nudge | the pull goroutine |
| polls and probes | each task's own interval, from the dispatcher | the lane pool, through the endpoint's lane |
| commands | pulled on the heartbeat | one at a time, each through its endpoint's lane |
| held sessions | while the worklist holds them, reconciled the moment it lands | one supervised goroutine each |
| housekeeping | the shorter of the report window and the heartbeat | unclaimed lines, push counts, the collection report |

## Sessions

An endpoint whose worklist carries a standing listen task, or a poll over a transport or driver that
needs a held connection, gets a **session**: one connection held across ticks, keyed by the endpoint,
that its polls and commands borrow instead of dialing per run. Its machine (establish, authenticate,
operate, recover, teardown), its states and its backoff are on
[collection](/concepts/collection/#sessions); auth and rejection, and the gate a refusal closes,
are there too ([auth and rejection](/concepts/collection/#auth-and-rejection)). There is no session
table: each transition lands as the `session-state` property on the endpoint's component, with
`session-reason` and an outpost self-log.

How the outpost runs its sessions:

- **Reconcile on arrival.** A worklist reconciles the held sessions and datagram sockets the moment it
  lands: added, removed, re-addressed or re-keyed endpoints are started, torn down or recycled then. A
  timed reconcile at the heartbeat interval is the safety net. Every reconcile runs on the outpost's one
  run-loop goroutine, the session maps' one writer.
- **Supervised.** Every session goroutine runs under a recover. A panic is logged with its stack,
  counted, and becomes that session's ordinary failure (`recovering`, reason `panic: <value>`), so a
  panic on one device's bytes costs that one session, never the outpost.
- **Bounded establish.** First dials and handshakes share outpost-wide slots (`--session-dials`, 16 by
  default), so an outpost restarting with hundreds of held endpoints opens them a few at a time. A
  redial takes no slot, so endpoints that never answer cannot hold up a healthy session's recovery.
- **Housekeeping on its own clock.** Unclaimed lines and push counts are taken on a grid at the report
  window, so a late pass never stretches the window that follows.

A **tls** endpoint keeps one public key pin, shared by its session and its probe and carried across
recycles: trusted on first use and published as `tls-certificate`, replaced by a pin the worklist
delivers, forgotten when the worklist withdraws it (the ssh host key likewise)
([tls](/concepts/collection/transports/#tls)).

A held session's reconnect, backoff and keepalive are fixed. A pulled cable closes nothing, so a
held connection also gives up on a peer that has acknowledged nothing for 45 seconds, idle or with a
message waiting. A healthy peer acknowledges even when it has nothing to say, so a quiet one stays up. The held transports are the line protocol
over tcp, the http stream and the websocket
([ADR-0153](/developer/architecture/decisions/adr-0153/)).

## Inbound handling on a shared connection

One reader per held connection routes every inbound message: **listeners first**, then the exchange in
flight by its declared reply shape (or, with none declared, the first unclaimed message), then
unclaimed, counted once a report window as the endpoint's `push-unclaimed-count`
([ADR-0151](/developer/architecture/decisions/adr-0151/),
[listeners over a held session](/concepts/collection/#listeners-over-a-held-session)). A websocket
exchange is matched by an id the outpost mints into it instead.

## The endpoint lane

Every discrete request an outpost makes rides **its endpoint's lane** on one bounded worker pool.
A lane is the unit of exclusion: one request in flight per endpoint, while two endpoints, of one
component or of fifty, run side by side.

- **Discrete work** rides the lane: scheduled polls and probes, and an operator's commands, run nows
  and previews. Operator work waits ahead of the scheduled work on the same lane; nothing is
  preempted.
- **Standing receivers** (listen tasks) never take a lane: a listen task is what holds the session the
  lane's polls borrow.
- **Each job asks the gate as it is taken.** A job consults the endpoint's
  [gate](#implicit-reachability) first, so work queued behind a request that closed it sends nothing: a
  command fails naming the reason, a run now or preview answers 409, and a scheduled poll is held and
  counted. Where several reasons hold, the most causal answers: `upstream`, then `disrupted`, then
  `refused`, then `unreachable`.
- **Overload is counted, never queued without bound.** A due whose last run is still in flight is
  skipped and counted. Operator work across every lane is capped at 64: past it a run now or preview
  answers 429, and the outpost counts offers against refusals in its window.

The outpost's queues are not durable: on reconnect it re-pulls its worklist and commands and ships its
spool, each batch landing once by its receipt.

### Sizing the pool

With `--lane-workers auto`, the default, an outpost sizes its pool from the CPU and memory it may use
([ADR-1869](/developer/architecture/decisions/adr-1869/)).
The CPU count alone is the wrong measure, because a run spends most of its time waiting on its device.
The outpost reads its limits from its cgroup (`cpu.max`, `memory.max`, the tightest up the tree) and its
host (`GOMAXPROCS`, `MemTotal`), takes the tighter of each, and then the tighter of two bounds:

- **CPU**: half the CPUs times a run's whole time over its CPU time; at 4.4 ms of CPU waiting 200 ms,
  about 23 lanes a CPU.
- **Memory**: a quarter of the memory, at 1 MiB a lane.

The result is clamped to 4 to 256; a number sets the pool outright (`--lane-workers`, or
`OMNIGLASS_LANE_WORKERS`). The outpost logs the count and the limits it read at boot, and reports it as
`lane-worker-count` beside `worker-busy-fraction`. A cgroup v1 memory limit is not read. The
[lab](/developer/contributing/lab/) caps each outpost container at one CPU, more for a large site (sized from the
site's load), so a scale run's parallelism is a known figure rather than the host's.

## Implicit reachability

Every endpoint with a host address gets reachability for free: the outpost's **probe** runs the
endpoint's ladder on its own interval (`--probe-every`, 30 s by default; keep it under the console's
150 s staleness window). Its rungs and their samples are on
[collection](/concepts/collection/#the-connection-fingerprint-and-the-layered-gate): the ping is
**informational** (except [while a refusal is held](/concepts/collection/#a-held-refusal-is-watched-by-ping)) and shared once per host per probe slot, the transport rung (a connect, a handshake,
or for udp and snmp a request answered) is the gate, and the session rung is the login. The endpoint's
`endpoint-reachable` is their AND.

The probe feeds the endpoint's **gate**, which holds a **set of reasons** and is open only when the
set is empty
([ADR-1650](/developer/architecture/decisions/adr-1650/)):

| Reason | Added by | Released by |
|---|---|---|
| `refused` | a terminal refusal on a rung | a fingerprint change, an operator's `:retry`, or the rung passing |
| `unreachable` | two consecutive down probe readings | the next up reading |
| `disrupted` | a disruptive command, before it is sent, on every endpoint of its hold set | after the quiet period, each endpoint's first up reading from a probe begun after it; the hold backstop releases the rest |
| `upstream` | a closed gate on a component the endpoint is reached through | the upstream opening, then the endpoint's own first up reading |

- **Unreachable.** One lost probe never stops collection, and a rung down only because a refusal
  holds it does not count. While it holds, a due poll is **held**: nothing sent, no failure and no
  backoff booked, counted as `poll-held-count`, since a poll the outpost chose not to send is not a
  lost sample. Held sessions and listeners are not gated by it; their own reconnect handles a gone
  device.
- **Disrupted.** A [disruptive command](/concepts/telemetry/commands/#the-command_type-catalog) arrives with
  its [hold set](/concepts/telemetry/commands/#the-hold-set-follows-connections-and-hosts), and the outpost closes
  each of those gates before it sends. For the type's quiet period nothing runs against them; then each
  reopens on its own first up reading, and the type's `hold_seconds` backstop reopens the rest, counted
  as `hold-expiry-count`, so a device that never came back is seen
  ([ADR-1651](/developer/architecture/decisions/adr-1651/)).
  The server reads the published reason too: while it stands, the endpoint's reachability rule does
  not fire on the downs its boot reads.
- **Upstream.** A component reached through another (a
  [network link](/concepts/fleet/core-entities/#connections-and-hosts-what-a-component-needs))
  is held while any endpoint of its upstream has a closed gate, so a gateway going down raises one
  root cause, not a storm behind it. The reason names the root of the closure, derived by one pure
  function whenever any reason set moves, and a loop never holds itself up. An out-of-band
  endpoint is never held.

The gate is published as `endpoint-rejection` and carried back on the worklist, so a restarted outpost
adopts a refusal and an upstream hold rather than retrying against an unchanged fingerprint; it does
not adopt `unreachable` or `disrupted`, which the probe re-earns.

An upstream, a hold set or a preview on another outpost is not followed, and a held
session's own redial does not wait out its upstream's hold.

The shared ping reports `icmp-reachable` and an averaged `icmp-rtt-avg`, and no loss.

## Shipping samples

The outpost ships a `TelemetryBatch` (generated from `proto/og/v1/telemetry.proto`) on its own
telemetry subject: a **task group** per task it ran (the task, its observed time, and its metric,
property, event and log lanes, and the ids of the commands the outpost had run before the reading
started, which is how a reading [settles a command](/concepts/telemetry/commands/#settlement-the-settlement-is-computed-the-outcome-is-recorded)),
the outpost's own self-log lines, and its
[outpost-self block](/developer/architecture/self-monitoring/#self-monitoring-every-outposts-account-of-itself).
The outpost stamps no component identity: the server binds each group's owner from its task's endpoint
and lands it under the outpost's confinement. Batches are held and sent again until a server acks them
([delivery](#delivery-a-batch-lands-once)).

## Scheduling, concurrency, and self-observability

Each poll and probe runs on **its own interval**, from a dispatcher with a timer of its own, not on the
heartbeat. Every task sits once in a due-time heap; the dispatcher sleeps until the earliest due, hands
it to its endpoint's lane, and books its next due. A driver
poll's interval is its `schedule.every` (the heartbeat interval when it declares none); a probe's is
`--probe-every`.

- **A stable phase.** A task's dues fall on a grid of its own, offset by a hash of its id, so a
  restarted outpost lands each task on the same slots and a fleet of tasks with one interval spreads
  across it rather than firing together. A task new to the worklist, or whose connection fingerprint
  moved, runs at once.
- **Skip, not burst.** A task still in flight at its next due is skipped and counted, never queued
  behind itself, and a late pass runs a task once and books the next slot ahead of now.
- **Outcomes book on the grid.** A failed fetch retries on a backoff that doubles from a second up to
  the interval (a device's `Retry-After` is a floor); a terminal refusal waits its interval unless its
  session comes back up; a poll its gate holds is counted held and runs the moment the gate opens.

What the outpost reports of its schedule: per endpoint, `poll-due-count` and `poll-skipped-count` each
report window (skipped over due is the endpoint's schedule loss); and of itself, the longest pass, the
dues that met their run in flight, the worst lateness and gap excess, and the pool's busy share, as
platform metrics ([self-monitoring](/developer/architecture/self-monitoring/#self-monitoring-every-outposts-account-of-itself)).
The window's high-water marks (`worker-busy-count`, `dispatch-queue-depth`) are said in a
`dispatch window` self-log line, only for a window that skipped a due or refused an operator's request,
so an outpost keeping its schedule logs nothing.

## Limits today

- **A silent component is noticed fastest on Linux.** The 45 second limit on a held connection is Linux's. On macOS and Windows an idle connection takes about 2.5 minutes, and one with a message waiting can read up for about 15. Tracked in [#4059](https://github.com/hyperscaleav/omniglass/issues/4059).
- **Cadence is the driver's.** A poll's interval is its driver's `schedule.every`; an operator cannot override it. Tracked in [#1373](https://github.com/hyperscaleav/omniglass/issues/1373).
- **One reply carries the whole worklist.** An outpost's worklist is capped by the bus's `max_payload` (1 MB), so one outpost can run only so much. Tracked in [#2606](https://github.com/hyperscaleav/omniglass/issues/2606).
- **A command waits for the heartbeat.** The outpost pulls commands on its heartbeat, so a command can wait up to one heartbeat before it runs. Tracked in [#1635](https://github.com/hyperscaleav/omniglass/issues/1635).
- **A killed boot's tail is uncounted.** Batches spooled when an outpost is killed never settle, and the loss read cannot say how many items they held. Tracked in [#1733](https://github.com/hyperscaleav/omniglass/issues/1733).
- **Enrollment is per outpost.** Each outpost needs its own enrollment token; there is no shared token for a fleet. Tracked in [#1025](https://github.com/hyperscaleav/omniglass/issues/1025).
- **Push listeners sit on one side.** A webhook is received only by the server; syslog, SNMP traps and shared-port tcp and udp listeners are not built. Tracked in [#1157](https://github.com/hyperscaleav/omniglass/issues/1157) and [#1158](https://github.com/hyperscaleav/omniglass/issues/1158).
- **Command health can land on the wrong server in a cluster.** The server's engine runs on the holder of the `server-collection` lease, but command-queue figures are written by whichever server holds the separate `command-health` lease, so with more than one server they can land on a different server's component. Tracked in [#3263](https://github.com/hyperscaleav/omniglass/issues/3263).
- **Placement is manual.** Components do not spread across a site's outposts, and a lost outpost's endpoints are not reassigned. Tracked in [#1687](https://github.com/hyperscaleav/omniglass/issues/1687), [#1688](https://github.com/hyperscaleav/omniglass/issues/1688) and [#1689](https://github.com/hyperscaleav/omniglass/issues/1689).
- **No cascaded labels or raw bytes at the edge.** Samples are not stamped with their endpoint's cascaded labels, and a `collection-failed` event does not carry the wire bytes that failed to parse. Tracked in [#1253](https://github.com/hyperscaleav/omniglass/issues/1253) and [#1251](https://github.com/hyperscaleav/omniglass/issues/1251).
- **Session pool knobs are fixed.** A held session cannot declare an idle timeout, a maximum lifetime or more than one connection, and mqtt, modbus/tcp, bacnet/ip and knxnet/ip have no held transport. Tracked in [#1254](https://github.com/hyperscaleav/omniglass/issues/1254), [#1036](https://github.com/hyperscaleav/omniglass/issues/1036), [#1039](https://github.com/hyperscaleav/omniglass/issues/1039), [#1040](https://github.com/hyperscaleav/omniglass/issues/1040) and [#1041](https://github.com/hyperscaleav/omniglass/issues/1041).
- **No prompt framing.** A driver cannot declare a prompt that delimits a held answer. Tracked in [#1057](https://github.com/hyperscaleav/omniglass/issues/1057).
- **No component-wide exclusion.** Exclusion is per endpoint, so a device that cannot take two endpoints' requests at once is not protected. Tracked in [#1649](https://github.com/hyperscaleav/omniglass/issues/1649).
- **Gates stop at the outpost.** Upstream, hold-set and preview gates do not cross outposts, and a held session's redial does not wait out its upstream's hold. Tracked in [#1655](https://github.com/hyperscaleav/omniglass/issues/1655) and [#1703](https://github.com/hyperscaleav/omniglass/issues/1703).
- **No ping loss.** The ping reports reachability and an averaged round trip, not packet loss or variation. Tracked in [#1063](https://github.com/hyperscaleav/omniglass/issues/1063).
- **Probes share the lane pool.** Probes run in the same pool as polls, so a small pool can throttle the reachability gate. Tracked in [#1624](https://github.com/hyperscaleav/omniglass/issues/1624).
