---
title: Outposts and reachability
description: "Enrolling a collection outpost, adding a transport-named endpoint to a component, and reading the per-endpoint reachability and the log events an outpost reports."
sidebar:
  order: 401
---

Collection is how the fleet learns whether a device is reachable and what it reports. An **edge
outpost** runs the probes, a component's **endpoint** is the API the outpost reaches for, the component's
**Reachability** panel shows the reachability, and the **Events** and **Logs** lanes of its Timeline mark the
occurrences the outpost ships back. This page walks the console surfaces; the model behind them is
[data collection](/concepts/collection/), and every action here has the same
[scope](/user-guide/#what-you-see-is-your-scope) and permission checks as the rest of the console.

## Outposts

**Outposts** under Admin in the sidebar (with `outpost:read`, which must be **all-scope**, since an outpost is
fleet-wide, so a location-scoped operator cannot list outposts) is the collection-daemon
list. A person who holds `outpost:read` only at some locations does not see the entry, and opening its address
shows a page that names the permission and says it must be held for the whole fleet. Each row reads the way every list in the console reads: the outpost's **label** on the
first line and its **name** beneath it (shown only when the two differ), then a **liveness pill** (up,
upgrade required, down, or never, derived from its last heartbeat against the server's down window), the relative
last-heartbeat time, the **version** it runs, and its tags. A red **upgrade required** means the outpost runs a
version that does not work with the server's, so its collection is paused: the server accepts none of
its data, and the outpost keeps collecting and holds it until they run compatible versions
([versions](/concepts/collection/outposts/#versions)). Its version shows in a red badge too. A version
in a yellow badge is only a patch apart from the server's: it still works, and is worth putting on the same version when
you can. A row opens the outpost's detail. For either, the detail names both versions and links to the
server's version to download (a development build has none) and to
[how to upgrade](/deployment/production/#upgrades-and-rollback). The components of an outpost that
needs an upgrade show "outpost upgrade required" in place of their collection state.

- With `outpost:create` and `outpost:enroll`, **New outpost** registers an outpost (the name is its
  fleet address) and mints its **enrollment token**. The form also takes an optional
  **label** and **location**. The token is a secret shown **once**, in a
  copy-to-clipboard field with a "shown once, cannot be retrieved again" warning. Copy it now
  and start the outpost with it. It works once: the outpost trades it for its own certificate, and checks that it is
  talking to your server. The server stores only a hash of its secret and never logs it.
- The detail is **read-edit-save**, like a component or location. With `outpost:update`, **Edit**
  changes the outpost's **label**, **description**, and **location** (a descriptive
  placement picked from the fleet's locations, not a scope); the **name is immutable** (it is
  the fleet address and enrollment identity). The location clears if that location is deleted.
  The detail names every location above it, up to the top. One you may not open is plain text.
- The detail carries a **Tags** panel: with `outpost:update`, edit mode adds and removes governed
  [tags](/admin-guide/values/tags/) (keys whose vocabulary allows outposts), the same tag editor the
  component and location details use. The outpost list shows a Tags column and filters by any tag key.
- With `outpost:delete`, **Delete** (the destructive action, left of the footer) **decommissions** the outpost after a confirm: its endpoints, derived tasks, tags, and enrollment are removed. The telemetry it collected from a component's own endpoint stays. If its platform component reported about others, the confirm says how many lose that history, and the delete is refused unless you can edit each of them.
- **Enroll** (or **Re-enroll**, if it is already enrolled) is a secondary action in the detail's
  kebab: it makes a new token and ends the outpost's earlier token and certificate. Start the outpost with the
  new one. Do this when an outpost lost its [identity folder](/concepts/collection/outposts/#a-certificate-for-each-outpost).
- The detail also shows whether the outpost is enrolled, when it last sent a heartbeat and its version.

### What an outpost collects

An outpost can collect thousands of endpoints, so its detail opens wide and answers the first
question first: is anything it collects down? Under the outpost's own facts sit three parts:

- **Endpoints**, a row of counts: the total, then how many are **responding**, **down**, **stale**,
  **unknown** (no probe result yet) and **disabled** (no enabled task collects it). Each count is a
  button that narrows the list below to that state; press it again, or **total**, to see them all.
- **Needs attention**, the endpoints that are down or stale, grouped by the system they sit in (or
  by their component when they sit in none). Each row shows the endpoint, its component and location,
  and how long ago it went down or was last heard from. A row opens its component. When nothing is
  down or stale it says so, for example "All 120 endpoints responding".
- **All endpoints**, every endpoint the outpost collects, grouped by **system**, **location** or
  **transport**. Groups start closed, each with its count and how many are down, the groups with the
  most down first. An open group shows 50 rows and then **Show more**. The search box narrows the list
  by any word of an endpoint's label, component, system, location or transport; a narrowed list opens
  its groups so you see what you asked for. A group you opened stays open while you search, and is
  still open when you clear the search.

**Stale** means the outpost has not heard from the endpoint within the freshness window (150
seconds). What it last said may no longer be true. An endpoint turns stale on its own as time passes:
the page works it out on its own clock, with no request.

The list is live. It reads only this outpost's endpoints (`GET /outposts/{name}/endpoints`, gated by
`outpost:read`, which must be all-scope) and follows the outpost on the page's one live stream, so an
endpoint that goes down moves under Needs attention within a second, with no reload. You see only the
endpoints whose component you can read.

The outpost detail also carries a read-only **Self-logs** panel (backed by `GET /outposts/{name}/logs`,
gated by `outpost:read`): the outpost's own recent operational log lines, newest first, over the last
24 hours, so an outpost that is up but misbehaving explains itself without a shell on the box.

### Getting a first reachability from the command line

An endpoint with no outpost pin, and no outpost bound above it, is collected by **the server**, so on a
new install an endpoint reads a reachability with no outpost at all ([server collection](/concepts/collection/outposts/#server-collection)).
Its read says `"collected_by": "server"`, and the console says "The server" where an outpost would be named.
Use an outpost when the device sits where the server cannot reach, such as a remote site. The
console path above and this CLI path do the same things, in this order:

```sh
# 1. Register the outpost, then mint its enrollment token (shown once).
omniglass outpost create --name edge-1
omniglass outpost enroll edge-1

# 2. Run the outpost with that token, in its own terminal or service. It trades it
#    for its own certificate, pulls its worklist and starts probing. It keeps its
#    files in the data folder, so name one you can write.
OMNIGLASS_DATA_DIR="$HOME/.omniglass" omniglass outpost run --server http://localhost:8080 --name edge-1 --token <token>

# 3. Assign the endpoint to the outpost. The endpoint's id and name are in the reachability read.
omniglass endpoint update <endpoint> --outpost edge-1

# 4. Read the reachability. The first probe lands within a probe interval of the outpost's next worklist pull.
omniglass component reachability list <component>
```

The data folder holds the outpost's [identity folder](/concepts/collection/outposts/#a-certificate-for-each-outpost)
and its spool folder, where unsent data waits. If you leave `OMNIGLASS_DATA_DIR` unset, it is `.omniglass`
in the folder you run the command from, so a start from somewhere else does not find them. The container
image sets it to `/var/lib/omniglass`. Use the same setting each time you start the outpost.

Until step 3, the server probes the endpoint, unless an outpost is already bound to its component, its
location or the platform: then that outpost does (see [Setting an outpost once](#setting-an-outpost-once-for-a-location)).
Step 3 pins this one endpoint, and a pin beats every binding. To set the outpost for a whole location
instead, bind it there. To pin the endpoint to the server on purpose, run
`omniglass endpoint update <endpoint> --pinned-to-server`; `--pinned-to-server=false` clears the pin. If you turn
`collection.server_enabled` off, an endpoint the server would collect (no pin, nothing bound above it) reads `"reachability": null` and
`"pending": "no-outpost"`: nothing is assigned to probe it. Before the first probe lands, an endpoint
reads `"pending": "awaiting-probe"`, and the field is gone once a reachability exists. The console's Endpoints panel says
the same beneath the row, with a link to the Outposts page (or, once an outpost is assigned, to that outpost's
blade). If it stays at `awaiting-probe`, the outpost is not running or not enrolled: check its liveness
pill on **Outposts**.

### Setting an outpost once for a location

Instead of setting an outpost on each endpoint, set it once on a location, and every endpoint on the
components under that location is collected there. You can also set it on one component (and the
components below it), or on the whole platform. The nearest one wins, and an outpost set on an
endpoint itself beats them all ([how the order works](/concepts/collection/outposts/#where-an-endpoint-is-collected)).

In the console, open a location. **Collected by**, at the top of its **Overview**, is one line that
names who collects what is under the location: an outpost, or "The server" when nothing is set. Hover
it, or focus it with the keyboard, to see where that was set, for example "Set at Campus A", "Set at
this location" or "The default". The owner is named by its name, not its address, and the name is a link to it. To change it, open
the location's **Configure** tab and choose **Edit**. With `location:update`:

1. In **Collected by**, pick an outpost, or **The server**, in the list.
2. Choose **Set outpost**. Every endpoint below the location that has no pin of its own moves to it.
3. To take the binding away, choose **Remove**. The location goes back to what it inherits from the
   location above it, or from the platform.

A component works the same way. Its **Overview** says who collects each endpoint in the
**Collection** section, as "via outpost-a" on the endpoint's row, and hovering it says where that was
set. Its **Configure** tab
has the same **Collected by** list, with `component:update` to set or remove an outpost on that one
component, and it lists the outpost among the effective values, with the binding that won and the ones
it beat, the same way it lists tags and variables. An endpoint's own read says the same thing in its
**Collected by** field, as the outpost's name or "the server", with where it was set as a tooltip
("Pinned on this endpoint" for a pin).

Moving endpoints that hold a secret to a different collector needs `secret:bind` as well. If you do
not have it, the console shows the refusal, which names the secret, right where you made the change,
and nothing moves.

The same setting from the command line:

```sh
# Collect everything under a location on edge-1
omniglass location outpost-binding set <location> --outpost edge-1

# Collect one component, and the components below it, on edge-2
omniglass component outpost-binding set <component> --outpost edge-2

# The platform-wide default (needs platform:update over the whole install)
omniglass platform outpost-binding set --outpost edge-1

# Take a binding away; the endpoints go back to what is above it
omniglass location outpost-binding delete <location>

# See every binding you can read
omniglass outpost-binding list

# Ask where a component's endpoints are collected, and why
omniglass component effective-placement list <component>
```

To make the server collect under a location that an outpost covers, set the binding with
`--server-collects` instead of `--outpost` (give one, not both):

```sh
omniglass location outpost-binding set <location> --server-collects
```

Setting a binding on a location needs `location:update` on that location, on a component needs
`component:update` on it, and on the platform needs `platform:update` from a grant over the whole
install. The outposts whose work moved pull their new worklists at once. Each endpoint and component read shows its `placement`: the outpost
and what set it. Deleting an outpost deletes the bindings that named it.

Which outposts you can name depends on your role
([the rule](/concepts/access/identity-access/#which-outposts-you-may-choose)). With a role over the whole
fleet, you can name any. With a role at one location or component, you can name an outpost that already
serves a location or component you can open; any other name answers "outpost not found". If your location is new and has no
outpost yet, ask someone with a role over the whole fleet to set the first one.

Moving where an endpoint is collected sends its attached secrets to the new collector, so any write that
does it also needs `secret:bind` over each secret: setting or removing a binding, moving a component or a
location, clearing an endpoint's pin, and deleting an outpost that endpoints inherited. If you lack it, the
write is refused with a 403 that names the secret, and nothing changes. A write that moves no endpoint with
a secret needs only the permissions above.

To take an endpoint's own outpost off, so it follows the bindings again, run
`omniglass endpoint update <endpoint> --outpost ""` (use `--pinned-to-server=false` for the server pin).
`omniglass location effective-placement list <location>` shows which outpost a location gives and why.

## Endpoints

An endpoint is an **API on a component** that an outpost reaches for, and it lives **on the
component**: there is no standalone Endpoints surface. Open a component from the Fleet
list's **Components** tab (with `endpoint:read`) and its endpoints read as a panel on the
detail, each
showing the endpoint's **label** over its transport name, its reachability, its outpost placement, and
its probed target. An endpoint is **named by its transport**: you pick the wire it speaks over and
the endpoint takes that transport as its name, unique within its component, so one component can
have one `tcp` and one `http` (and an `https` beside them), and a second endpoint of a transport it
already has is refused.
Because you never type that name, the **label** is the one string on an endpoint that is yours:
give it one ("Control processor") to say what the connection is FOR, since `ssh` only says how it is
reached and reads the same on every component in the fleet. It is optional, and an endpoint
without one reads its transport name exactly.

An endpoint reads **the same whole story in two places**: the component's expanded endpoint row
and the endpoint's own drawer (**Manage**) render one body, so neither shows less than the
other. It holds the identity and target, the driver (a link into its drawer) and version, the
availability strip with its uptime, the reach ladder with each rung's last result and time, the
session and any reasons the gate is held, the parameters and inputs with where each value came
from (set on this endpoint, the driver's default, or derived from inputs), the **names** of the
secrets it keeps (never a value; one marked **deleted**, **does not apply** or **pick again** is not
sent, so edit the endpoint and pick one), whether it is an out-of-band management path, and each
poll with its interval, what it last read, and the **Test** that runs it now. The long
sections fold under a one-line summary.

- A new component gets its first endpoint in [the add-a-component flow](/user-guide/fleet-setup/add-a-component/),
  which picks the product's driver and credential and tests it before it ends.
- With `endpoint:create`, **Add endpoint** on the component detail creates one, in either of
  two faces:
  - **Probe**: give it a **label** (optional, and the only name-like string you type here),
    choose a **transport** (the picker reads the code registry the binary ships,
    `GET /transports`: `icmp` and `tcp` probe layers 3 and 4, `ssh`, `http` and `https` climb to
    layer 7 (the probe draws a real response, so reached-but-not-responsive and
    responded-but-not-authenticated are visible states; an http probe never sends a credential), `udp` proves its rung with its
    driver's request, so attach a driver rather than probe it bare, and `snmp` proves its rung
    with a standard get carrying its driver's community, so it too needs a driver, never a standalone
    probe; there is no free-text name), an outpost placement, and a target (`host:port` for the
    tcp-family transports, `host` for icmp).

    From the CLI or the API a probe's address is the one `target` key of its `params`, written as
    `host:port`, or a bare `host` on icmp (which dials no port) and snmp (which defaults to 161); a
    bare host on any other transport is refused, since the outpost would dial nothing. `timeout` tunes any probe's wait; `count` and `timeout` together tune an icmp probe, and `tls-mode` a `tls`, `https`, or `wss` one.
    Params present at create or edit are validated: a `timeout` that is not a positive Go duration
    string (e.g. `"30s"`, `"1m30s"`), or a `count` on icmp that is not a non-negative integer,
    are refused with a 422 on create (a 400 on an edit) naming the field. There are no `host` or
    `port` keys: on every dialed transport (all but `udp`, which binds its `listen-port` and dials
    no target, and `webhook`, which the server hosts and nothing dials), params that carry no `target`, or carry either of those keys, are refused the same way,
    because the outpost would otherwise skip the endpoint forever and its reachability would never
    read. That includes a create with no `params` field at all, and an edit that leaves the
    endpoint without a target (its stored params, when the edit brings none).

    ```bash
    omniglass endpoint create --component amp-9 --transport tcp --params '{"target":"10.20.4.61:8080"}'
    ```

  - **Attach a driver**: pick a **driver** (only drivers whose declarative spec exists are
    offered) and fill the **inputs** its spec declares: a host, a port with its default
    pre-filled, credentials as **secret references** (the name or the id of a secret of the
    declared shape, never a value). A name takes the nearest secret of that name to the component, and
    the endpoint keeps that exact one. The spec derives the transport, the target, and the endpoint's
    tasks: a poll task per poll function, a standing listen task per listener. The
    [Drivers](/admin-guide/catalog/drivers/) page shows each spec's menu before you attach it.

    From the CLI or the API the same attach is one call. An input the spec declares as a number
    takes a JSON number, so the SNMP port is `10161`, not `"10161"` (a string still works, and the
    endpoint stores either as the string `"10161"`); a boolean, object or array is refused with a
    422 naming the input:

    ```bash
    omniglass endpoint create --component amp-9 --driver snmp-generic \
      --inputs '{"host":"10.20.4.61","port":10161,"community":"lab-community"}'
    ```

  The owning component is the one you are on. Either face **derives the endpoint's tasks**
  for you, so a fresh endpoint is working collection with no second step.
- With `endpoint:update`, editing an endpoint changes its **outpost placement** and where it
  connects. Its **Collected by** list starts with **Use what it inherits**, which names the outpost
  its component and locations give it (for example "Use what it inherits: outpost-a"). Pick an outpost, or **The server (pinned)**, to give it a pin of its
  own instead. An endpoint pinned to the server or to an outpost can go back to inheriting by picking
  **Use what it inherits** again. It also changes where it
  connects: a bare probe's **target**, or an attached driver's **inputs** (its host, its port, the
  secret it authenticates with, by name or id), edited in place and checked against the driver, with
  no re-attach. The transport (and so the name) is fixed at creation.
- With `endpoint:delete`, deleting an endpoint removes it and **cascades its derived task**.
- Deleting an endpoint also clears, at once, the alarms on the values only it observed, each
  recording that its endpoint was deleted; a value another endpoint still observes keeps its alarm,
  judged by that endpoint ([alarms](/user-guide/daily-work/alarms/)).

Setting up monitoring on a component nothing collects from yet is both faces in turn: the SNMP
driver for what the component reports, then a probe for reachability, each placed on an outpost, with
reachability and samples arriving on the component's view seconds later. The view refreshes on its
own as they land, so there is nothing to reload. The walkthrough runs against a simulated
component, so the outpost is really collecting.

::walkthrough{#set-up-monitoring}

A driver attached with a mistake (an address typed one octet short) is fixed on the endpoint itself:
correct the input, save, and the outpost reconnects at its next check-in, so samples arrive seconds
later.

::walkthrough{#fix-an-endpoint-in-place}

Because an endpoint belongs to a component, it inherits that component's scope: an endpoint
on a component outside your scope is not shown. An outpost **purge cascades** its endpoints and
their derived tasks.

### Test a poll now

A driver-attached endpoint ends with proof that it collects, not a wait for the next cycle. With
`endpoint:run`, each poll the endpoint's driver declares carries a **Test** button, and an endpoint
with several also carries **Test all**, on the endpoint's blade (which a new attach opens on) and
under the endpoint in the component's **Collection** section. A person without the permission sees
no Test control at all.

A test runs the poll once, now, through the outpost that holds the endpoint, outside its schedule
(which does not change), and draws the answer in place:

- **Read:** each sample the poll extracted, with its value and unit, the round-trip time the
  outpost measured, and the outpost that ran it. The samples land as a scheduled run's do. Emits
  that did not locate their value are listed under the samples, and a poll that answered but
  read nothing says so.
- **No answer:** a run that read no samples and whose faults say the connect or the wait failed
  (a timeout, a refused connection, no route) is a failed test, not a read. The card shows the
  fault as written, and the add-a-component flow offers to go back and fix the endpoint.
- **Gated:** an endpoint the outpost holds (a refusal such as a wrong community, a changed key, an
  unreachable probe, or a reboot in flight) refuses the run and nothing is sent. The card carries
  the gate's own reason, the same one the endpoint's notice shows. The notice beside the card
  offers the way to lift it (**Retry** or **Open endpoint**) where it shows one.
- **No outpost:** no outpost holds the endpoint (no pin, nothing bound above it) and server collection is off, or its outpost is not
  connected, so nothing can run the poll. An endpoint the server collects runs like any other.
- **Failed or timed out:** the outpost ran the poll and could not complete it (it names why), or
  did not answer within the run's budget; too many runs in flight at once is told apart too.

Test all runs the polls one after another, since the outpost serves one request at a time per
endpoint. The same run is one call from the CLI or the API (`run-endpoint-poll`,
`POST /endpoints/{endpoint}/polls/{poll}:run`).

::walkthrough{#test-an-endpoints-poll}

## Tasks

A task is the **collection work** an outpost runs, and it is **derived**, not authored: creating an
endpoint creates its one poll task. A task has **no name**: it is a binding, a **function**
running over an **endpoint**, so it reads as its endpoint (the anchor) plus that function,
never a redundant label. There is no Tasks surface in the console. An outpost's detail counts an
endpoint that no enabled task collects as **disabled** ([what an outpost collects](#what-an-outpost-collects)).
`omniglass task list` (with `task:read`) lists the tasks themselves: each with its endpoint, the
function it runs (the built-in **reachability** check, or a driver function carried whole in the
task's spec: `snmp-generic/scalars`, `newtron-panel-nvp/status`, a standing listener), and whether it
is enabled. The outpost a task runs on follows its endpoint's placement. To change what an outpost
collects, add or remove the **endpoint**; there is no task create, edit, or delete.

## Reachability

Every component's detail carries an **Endpoints** panel showing composed reachability: is each
of its endpoints reachable, and why. One row per endpoint shows the endpoint (its label, or its
transport name where it has none) and its address, a **reachability
pill** (responding, down, stale, or unknown, the last for an endpoint with no reachability yet,
whose row says why beneath it: "Waiting for the server's first probe" (or the outpost's) when its collector has not landed a first probe, or, when no outpost holds it and server collection is off, that nothing collects it; a reachability is stored only when it changes, so the
pill ages an endpoint by when the server last received anything its task delivered, its **last
seen**, and an endpoint answering every probe stays responding however long ago it last changed
state), an **availability strip** drawn from the
reachability's up/down transitions over time, and an expandable **gate breakdown** with each probe's signal and timing, then the composed
reachability (the endpoint is up only when every applicable probe passed). Every row also wears its
**reachability ladder**, the rungs a connection is checked on bottom up: **reachable** (a ping,
informational only, so its chip is dashed and a component that blocks ping never reads down for
it), **responsive** (the transport answering: a connect, the protocol's handshake, or, where an open
port cannot be detected, a named request answered; this is the gate, and nothing above it is tried
until it passes) and **authenticated** (the login, shown once a
credential was actually tried). Hover or focus a rung for what it checks and what it says now. A
rung a refusal holds wears the refusal glyph and the rungs above it read untried, while the rungs
below keep their readings: an endpoint whose login was refused still shows its ping and its
transport answering. While the transport does not answer, the login is not tried, so
**authenticated** reads untried however the last login went. Over a datagram transport (udp, snmp) a **responsive** rung that got silence
(its reason, stored beside the reading, is `timeout`) reads **no answer**, not down: silence proves
nothing there. The host may be off, the agent or service stopped, the v2c community wrong (an agent
drops a wrong community without a word), or the port filtered. A port that answers with an ICMP
port-unreachable (the reason is `refused`) is the opposite: the host is up and nothing listens on the
port, so the row's pill, the collection badge and the rung's hint read the affirmative **port closed**.
A reading stored before the outpost wrote its reason reads **no answer**. The rung's hint, the
collection badge on the component and the row's pill name those causes. The reachability reading and
the unreachable streak are unchanged, so a run of silence still alarms; only what it says changed. A tcp connect that times out
still reads down. A down endpoint also shows a plain-language **why** line. Every value is a
real reading from the outpost, and the panel is also the authoring surface: its header carries **Add
endpoint** (with `endpoint:create`) and each row that maps to an endpoint a **Manage** affordance
opening that endpoint's detail.

A **webhook** endpoint is a push endpoint, hosted by the server: a sender posts to its URL,
nothing is dialed, so its row carries no ladder, no strip and no reachability yet. It reads **last heard**
(never heard until a post lands, and silence is never read as down), the scheme that checks each
post (`hmac`, `token`, `basic`, or **unsigned** for scheme none, where anyone holding the URL can
post), and a red count of the posts the scheme refused, whose hover names the latest reason and
sender. Expanded, it shows the URL the sender posts to with the token masked; **Reveal** and
**Copy** (with `secret:reveal`, each audited) show and copy it whole. The Collection card lists it
as **hosted by the server** and **listening**. The CLI's `omniglass unclaimed-source list` shows
the senders posting to a URL no endpoint holds, the inbox you claim one from by creating its
endpoint.

A **tls** or **https** endpoint's breakdown adds three rows, each teaching itself on hover: the **handshake** (the
transport rung, the TLS handshake answered, and how long it took), the **certificate** (its days
left, amber inside a month and red once expired, and its expiry date; while a certificate is
refused it says so rather than show the last accepted one's) and **trust**, how the endpoint
judges the certificate: verified against the outpost's roots, pinned on first use (with the key it
pins), or **not verified**. Skipping verification is an operator's choice, never a driver's default,
so its row reads it in amber and the endpoint's row wears **unverified** without being expanded. The
mode is one of the endpoint's driver inputs (`tls-mode`), edited on the endpoint's detail like its
host or port. A pinned key that changes reads **rejected** with class `certificate`, naming both
keys; once you know the component was replaced, `omniglass endpoint retry <component>/https --certificate <the
offered key>` trusts the new one ([tls](/concepts/collection/transports/#tls)).

An **http** or **https** endpoint's driver sends real requests, each carrying the endpoint's
credential (a basic login, a bearer token, or an API key, by the driver's declared scheme). Its
**authenticated** rung is proven by those requests, never the probe, which sends no credential: the
first answer that accepts the credential reads yes. A component that refuses it (a 401) gates the
endpoint, class `auth`, its row saying why and offering **Retry** ([a refusal with no
session](#a-refusal-with-no-session)), and nothing that carries the credential is sent again until
the endpoint changes (point it at the right secret, or rotate the secret) or you retry it, while its
ping and its transport keep reporting ([http and https](/concepts/collection/transports/#http-and-https)).

A driver whose component signs in once (a form login that sets a cookie, a JSON login that answers
a token) logs in before its first request and keeps that session for every poll and command after,
in the outpost's memory alone: never in the database, the console or a log line. When the component
forgets the session (a reboot, an idle timeout) the next request logs in exactly once more, and the
endpoint stays up. A wrong password is one login attempt: the endpoint reads **rejected**, class
`auth`, with the component's reason (`auth: the login was sent back to the login page (302 to
/login)`), and logs in again only once you fix the secret (or point the endpoint at the right one)
([logging in over http](/concepts/collection/transports/#logging-in-over-http)). A component answering
HTTP digest is read the same way, its password never sent.

An http or https endpoint whose driver holds the component's server-sent events stream (the seeded
Kestrel driver does) has a session like a line endpoint's: its session pill reads **up** while the
stream is open, and every change the component announces lands the moment it happens, no poll
involved. A dropped stream reads **recovering**, then picks up where it left off (from the last event
it was sent, which the component replays after), so nothing is lost or counted twice; a component that refuses the stream's credential
reads **rejected** with the reason, and holds the endpoint's polls beneath the same refusal until you
fix the secret ([a server-sent events stream](/concepts/collection/transports/#a-server-sent-events-stream)).

A **websocket** or **wss** endpoint (the lab's Kestrel control socket driver is one) holds one
socket that carries everything: its session pill reads **up** while the socket is open, a change the
component pushes lands the moment it happens, and its polls and commands ride the same socket, each
answered by the reply that carries back the id the outpost gave it. A dropped socket, or one whose
component stops answering the outpost's pings, reads **recovering** and comes back with its
subscription sent again; a component that refuses the upgrade's credential reads **rejected** with
the reason after one attempt, until you fix the secret. A wss endpoint pins its component's key as
an https endpoint does, and **Trust this key** works the same way
([websocket and wss](/concepts/collection/transports/#websocket-and-wss)).

A **udp** endpoint has no port to open, so its breakdown lists its **request** rung beside the ping:
the driver's named request, answered (with its round trip) or not, which is the layer its reachability
follows. A component
that answers ping but not the request reads down. Its why line tells a closed port from silence:
a port that answers with an ICMP port-unreachable reads **port closed** (nothing is listening on it),
while a request that goes unanswered reads **no answer** (the service is down, the port is filtered, or
the datagrams are lost); one that blocks ping but answers reads up. A lost datagram is re-sent within the endpoint's timeout, so a little
loss never reads down. The endpoint binds its own port on the outpost (its driver's `listen-port`
input, else one the outpost picks), which the component's pushes arrive on; edit it on the endpoint's
detail like its host or port ([udp](/concepts/collection/transports/#udp)).

To author a reachability check, add an **endpoint** to the component (above), from this
panel's own header: a bare probe endpoint is the reachability check, and **attaching a
driver** is the authoring flow for real collection (the spec's functions become the
endpoint's tasks, and their samples land on the component). There is no standalone
Endpoints page.

### Held sessions

An endpoint whose driver holds its connection open (a line protocol over `tcp`, `tls`, `telnet` or
`ssh`) is a **session**, and its state wears a pill beside the ladder on the component's
**Collection** card, on the **Endpoints** panel, and on the endpoint's own detail: **establishing**
(the first connection, dialing then logging in), **up** (held and logged in; polls and commands
borrow it), **recovering** (it dropped and the outpost is redialing on a backoff), **down** (five
attempts in a row failed; the outpost keeps redialing slowly, so a component that returns comes back
on its own) or **rejected** (the component refused in a way retrying cannot fix, such as a wrong
password, a changed host key or a certificate; the outpost dials no more). Rejected is amber with a refusal glyph,
apart from down's red, because it is the one state the outpost will not leave without someone acting.
Beside the pill is how long ago the state changed. A state is stored only when it changes, so the
pill is judged by the endpoint's last seen: an endpoint that has delivered nothing for a while
turns the pill grey, and its tooltip says what it last read.

A **down** or **rejected** session also says **why**, in the outpost's words for down and, for
rejected, the refusal's class and the component's own text (`auth: auth rejected`), scrubbed by the
outpost of anything it sent, so a credential never reaches the console. A rejected session offers two
ways out:

- **Retry**, with `endpoint:retry` (operators hold it), redials once with the endpoint as it is: the
  right move when the component itself was fixed (its account unlocked, its password reset to what
  the secret holds). It is audited, and the button holds its spinner until the session moves.
  Without the permission the button is greyed and its tooltip says so, and the server refuses the
  call anyway.
- **Fix the endpoint**: on the Collection card and the Endpoints panel the notice opens the
  endpoint, whose own notice offers **Edit credential** (with `endpoint:update`), its edit face with
  the secret input focused. Pointing the login at the secret holding the right credential, rotating
  that secret's value, or correcting the address or port changes what the endpoint connects with,
  so the refusal no longer holds and the outpost tries again at its next check-in, with no retry.

A component whose console password was rotated while its endpoint kept the old secret reads
rejected; pointing the login at the rotated secret brings the session up seconds later. The
walkthrough runs against a simulated touch panel, so the outpost really logs in.

::walkthrough{#fix-a-rejected-session}

#### A changed key

An `ssh` endpoint pins the host key its component presents: the outpost trusts the first key it sees,
and every later connection must present the same one. A component that presents another (it was
reinstalled, its hardware was swapped, or something sits in the middle answering in its place)
reads **rejected** before anything logs in, and the notice says **The host key changed** and names
both keys: the **pinned** one and the one the component **offered** instead. Both come from the
outpost's refusal as data, so what the console shows is exactly what the outpost refused.

**Trust this key**, with `endpoint:retry`, makes the offered key the new pin. It confirms first:
the confirm shows both keys again, and **Reasons** names the three causes, each
explained on hover, since only the first two are safe to trust. Compare the offered key with the
one the component's own console shows before trusting a change nobody can account for. On
confirming, the outpost redials onto the new pin once and the session comes up; the audit log records
the key replaced, the key trusted, and who trusted it. The confirm sends exactly the key it shows:
if the offer on record moves while it is open, the confirm says so and will not send, and the server
refuses any key other than the one the refusal on record names. That record is the outpost's last word,
and a refused outpost dials no more, so a component that changed again since (its own console shows a
third key) needs a **Retry** first: the outpost reads the key it offers now, and that is the one to
trust. Without the permission the
button is greyed and its tooltip says so, while the two keys still read, so a viewer can tell an
operator what changed. **Retry** stays beside it for the rarer case where the original component
came back.

In the learner's lab, the touch panel in Bardeen (`hq-mr75-1-touch-control-1`, its endpoint Panel SSH)
pins the key it had before it was reimaged, so it reads rejected for a changed host key; trusting the offered key brings it up.

::walkthrough{#trust-a-changed-host-key}

#### A refusal with no session

An endpoint that holds no session is still checked by its reachability probe, and a probe can be
refused in a way retrying cannot fix too: an snmp agent answering `authorizationError` for the
endpoint's community, a udp reply its driver declares terminal, a tls certificate that fails
verification, or the ssh probe's credential. The outpost gates the endpoint exactly as it gates a
session, and the row says so the same way, with no session pill beside the ladder: the held rung
wears the refusal glyph, and beneath the row **Why it was refused** gives the class and the
component's own words (`auth: the agent answered authorizationError for the community`), with
**Retry** and the way into the endpoint, whose own notice offers **Edit credential** with the secret
input focused (an snmp endpoint's `community`). A changed key the probe met names both keys and
offers **Trust this key**, as above. Retry holds its spinner until the refusal moves: the outpost lifts
the gate at its next check-in and tries once, and a refusal met again sets it anew. Without
`endpoint:retry` the button is greyed and its tooltip says so, while the reason still reads. Where
the gate holds the endpoint's polls too (any refusal at the transport rung, and a credential every
poll carries: an snmp community, or an http or https driver's credential), the Collection card reads
**polls stopped** beside it. A refused snmp or udp endpoint is watched by ping instead: if ping was
answering and stops, the endpoint reads down and its why line says ping stopped answering while the
refused sign-in is held
([how it decides](/concepts/collection/#a-held-refusal-is-watched-by-ping)). An **http** or **https** endpoint holds no session unless its driver
holds the component's event stream (above; a login's session lives in its outpost's memory, never as a
held connection), and its refusals read the same with or without one: a 401 to a request carrying its
credential gates it, class `auth`, with the reason `auth: the component refused the credential
(401)`, a login the component refuses gates it the same way with its own reason (`auth: the login
was sent back to the login page (302 to /login)`), and an https certificate the endpoint refuses
gates it at the handshake, a changed key offering **Trust this key**.

In the learner's lab, the Hall's touch panel (`hq-auditorium-1-touch-control-1`, in the
headquarters' auditorium) answers SNMP, and its
endpoint reads its community from a secret holding the one the panel's agent refuses, so it reads
refused, class `auth`; pointing its `community` input at `sim-community` lifts the gate.

::walkthrough{#fix-a-refused-probe}

## Events

Alongside sampled readings, a component carries two occurrence lanes on its **Timeline** tab, both
read-only, gated by `component:read`, and read through the views binding (`view:read`; without it
the lane says so). Both read the page's one time range, the last 24 hours until another is picked,
and draw each occurrence as a marker on the same axis as health, alarms and commands; a crowd of
them is one marker with its count, and the lane says when the range holds more than the newest 3,000.
The **Events** lane marks the typed **events**: discrete things that *happened* (a `call-started`)
that a component published natively, its driver mapped from what it read, or a rule derived.
Clicking a marker lists the events it stands for, each with its **time**, the **event type** it is
typed by, and its **message**. The **Logs** lane marks the component's raw **log lines** (the
ingest lane, [ADR-0066](/developer/architecture/decisions/adr-0066/)):
untyped text a rule may later derive events from, what its driver read as a log line and what its
listeners left unclaimed ([an emit lands on any lane](/concepts/collection/#an-emit-lands-on-any-lane)),
each marker coloured by its worst **severity** (one of RFC 5424's eight levels). The lane reads the
lines at or above the severity picked beside it (**warning and worse** to start), and a line is
placed by when it arrived, so a component whose clock reset still shows what it logged today; its
marker's list gives each line's **time**, **severity** and **message**. A system's Timeline carries
the same two lanes over its members, naming only the members your `component:read` admits. The
log reads in the API and CLI also narrow by **source**, their choices the sources the range
carries. Most log lines never become events.

Where a reachability is a sampled state, an event or a log line is a past occurrence, so the
panels are read differently: the reachability answers "is it reachable *now*", the logs and events answer
"what did it *say*, and when". Both land under the same [scope](/user-guide/#what-you-see-is-your-scope) and owner
checks as every other reading, so an out-of-scope component's events and logs are a non-disclosing 404,
exactly like its reachability. Every value is a real occurrence from the outpost.

## Limits today

- When a component joins or leaves a system, an open outpost detail keeps grouping its endpoints as
  before until something else on the outpost changes or you reopen it
  ([#3582](https://github.com/hyperscaleav/omniglass/issues/3582)).
