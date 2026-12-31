---
title: Driver spec
description: "The declarative driver spec reference for driver authors: the document one engine interprets, its transports, sessions, ladder, emits, commands and push ingress."
sidebar:
  order: 104
---

**For:** someone writing or reading a [driver](/admin-guide/catalog/drivers/)'s spec. An admin attaching an existing
driver does not need this page: the [Drivers](/admin-guide/catalog/drivers/) page covers the catalog, the attach
flow and checking a spec. Author a spec with `omniglass driver create --spec ...`, and check it with
`omniglass driver validate` before you save (see [check, preview, and run a poll now](/admin-guide/catalog/drivers/#check-preview-and-run-a-poll-now)).

A driver's body is its **spec** ([ADR-0135](/developer/architecture/decisions/adr-0135/)):
a versioned declarative document (data, not code) naming the transport it rides, the **inputs**
an attach must supply (host, port, credentials as secret references), and its three function
families (poll functions, listeners, command bindings). The detail blade renders the spec as
the **menu it is**: what each poll asks and what lands, what each listener waits for, what each
command binding actuates. On a line protocol a listener's **arm** commands (the subscribe
conversation) are sent on every connection the outpost holds, its **match** rule claims the
component's pushes, and each claimed line lands as a sample, an event or a log line with no poll involved (a listener rides a
held line session or a udp socket, and is refused at write on any other transport, where nothing
would run it); a request may
declare its **reply** shape (`request.reply`, a `prefix` or `regex`) so its answer is picked out of
those pushes, plus an optional `error` shape (`reply.error`) for the device's refusals, which then
answer the request as a failure carrying the device's text instead of timing out. Every `regex` in
a spec is Go RE2 with **substring** semantics: `INPUT \S+` also matches `EVT INPUT hdmi2`, so anchor
a pattern meant to match a whole line (`^INPUT \S+$`). `unmatched: collection-failed` makes a line
nobody claims a collection fault, and `unmatched: log` a log line on the component, rather than a counted discard ([routing](/concepts/collection/#listeners-over-a-held-session)).
An emit names a **collected** key. A built-in key (every `outpost-probe` or `platform` key, [listed from
the code](/concepts/telemetry/properties/#who-writes-a-key-the-writer-class)),
`command-issued`, or a key a calc rule outputs is refused at the spec's write, naming the key, since
each has its own writer ([who writes a key](/concepts/telemetry/properties/#who-writes-a-key-the-writer-class)):
the outpost would otherwise take a driver's value as its own observation, the pin or the gate. A spec
stored before that refusal is held to it where it acts: the worklist strips such an emit from the
tasks an outpost receives (the rest still run), a re-derivation never bakes one, and the server names the
spec and its tasks in a warning at boot so you can mend it.

An emit lands on **any of the four lanes** ([an emit lands on any lane](/concepts/collection/#an-emit-lands-on-any-lane)).
A metric or a property names its key and one `extract`. An **event** names its event type and
carries a `message` and `attributes`, each a constant (`value`) or an `extract` with an optional
`transform` (a cast to `int` or `float` renders a number in the payload); the message defaults to
the whole claimed line or answer, and attributes the event type's `payload_schema` closes out, or
leaves out a field it requires, are refused at write. A **log line** declares `log` instead of a
name, with its `severity` and `facility` (each a constant or an extract), its `source` (by default
the endpoint's transport), a `message` and `attributes`; its severity maps onto RFC 5424's eight
levels (`warn` reads `warning`, `err` reads `error`, and a word the table does not know is kept as
the `severity_raw` attribute). A log line always lands: a message that does not extract falls back
to the whole line, and a severity or attribute that does not is left out, each a
`collection-failed` naming it. Any emit may read its time from what it reads (`ts`, an `extract`
and a `layout`: `rfc3339`, `rfc3164` with an optional `zone`, `unix`, `unix-ms`, or `go:` a Go
reference layout); a time more than five minutes ahead lands at arrival. On a plain poll an event or
a log line lands when its content changes, not every run. `unmatched: log` lands each line no
listener claims as a log line, whole. The lab's `newtron-panel-nvp` lands an input push as the
`video-input` property and an `input-changed` event, the panel's diagnostics lines as log lines
with their severity, and anything else it pushes as raw log lines:

```yaml
unmatched: log
listeners:
  - name: events
    arm: ["SUBSCRIBE INPUT", "SUBSCRIBE SCENE"]
    match: { prefix: "EVT INPUT " }
    emits:
      - { name: video-input, extract: { regex: "^EVT INPUT (\\S+)$" } }
      - name: input-changed
        message: { value: "Video input changed" }
        attributes:
          input: { extract: { regex: "^EVT INPUT (\\S+)$" } }
  - name: logs
    arm: ["SUBSCRIBE LOG"]
    match: { prefix: "LOG " }
    emits:
      - log:
          severity: { extract: { regex: "^LOG (\\S+)" } }
          facility: { value: panel }
        message: { extract: { regex: "^LOG (?:\\S+\\s+)?(.+)$" } }
```
An emit's name may end in an **instance suffix**, `name[instance]`, naming which of several values
of one key it is: a fan, a port, a channel
([the instance dimension](/concepts/telemetry/properties/#the-instance-dimension-many-values-of-one-name-on-one-owner)).
`fan-speed[intake]` and `fan-speed[exhaust]` land two series of the one catalog key `fan-speed` on
the component, each at its instance, the endpoint that collected them in `source`; an emit with no
suffix is the component's own value, at the empty instance. The spec's write parses the suffix once:
the name splits at its last `[`, which a `]` must close at the end, the bare name is held to the
catalog as any emit's is, and a write is refused, naming the function and the emit, when the bare
name or the instance is empty (`[intake]`, `fan-speed[]`), a bracket does not close (`fan-speed[`,
`fan-speed]x[`), the brackets nest or repeat (`fan[a][b]`), the instance carries surrounding space,
a control character or more than 256 bytes, or it names a transport
(`fan-speed[snmp]`: an endpoint is a value's observer, its `source`, never one of its instances). It is
one grammar on every lane of every poll and listener. A function with a `record_key` refuses a
suffix, since its records fan out to each owner's own value. A static instance is live while the
driver's spec still emits it: drop `fan-speed[exhaust]` from the spec and exhaust leaves every
owner-level read, the fan's history kept.

```yaml
polls:
  - name: fans
    schedule: { every: 30s }
    request: { line: "GET FANS" }
    emits:
      - { name: "fan-speed[intake]", extract: { regex: "INTAKE (\\d+)" } }
      - { name: "fan-speed[exhaust]", extract: { regex: "EXHAUST (\\d+)" } }
```
A poll that reads `records` with no `record_key` reads a **table** on its own component: each element
of the array is a row, and each row is an instance of every emit's type, the endpoint that read it in
`source` ([records and record keys](/admin-guide/catalog/drivers/#records-and-record-keys-one-answer-about-many-owners) is the
fan-out a `record_key` makes instead). `instance: { jsonpath: <field> }` names each row by a field of
its own record; with no `instance`, a row is named by its index in the read (`0`, `1`, ...).

```yaml
polls:
  - name: fans
    schedule: { every: 30s }
    request: { path: /fans }
    records: fans
    row: fan
    instance: { jsonpath: id }
    emits:
      - { name: fan-speed, extract: { jsonpath: rpm } }
```

Polled against `{"fans":[{"id":"intake","rpm":1200},{"id":"exhaust","rpm":1400}]}`, that poll lands
`fan-speed` at instance `intake` and at instance `exhaust` on the component. A row whose declared name
is missing, empty, carries a control character or more than 256 bytes, or names a transport, lands at
its index instead, and the run reports one fault counting such rows. Two rows sharing a name in one
read land as `<name>#<index>` (`lag#0`, `lag#2`) with a fault naming the duplicate; the read still
counts as complete. The save refuses an `instance` with no `records`, an `instance` read by anything
but one `jsonpath`, and a table emit with a `name[instance]` suffix (the row is its instance).

A poll declaring both a `record_key` and an `instance` reads an **identified table**
([ADR-2865](/developer/architecture/decisions/adr-2865/),
amending ADR-2877 point 11): each record goes to the owner its relationship names (manages or schedules), and
lands there at the instance its `instance` field names, so one poll lands a room's two cameras as two
instances on that room. Rows are named within their owner (two rooms may each hold a row of one name);
a name shared within one owner lands as `<name>#<index>`, the index its position among that owner's rows,
with a fault. No complete read is accounted for an identified table, so its rows are not tracked
missing or ended and it takes no `expiry`: a row a read stops listing holds its last value, live to the
owner's reads, until the poll stops emitting the key or the relationship ends. The lab's `ucc-rooms` driver reads each
room's peripherals this way (`records: peripherals`, `record_key` the room, `instance: { jsonpath: id }`).

A row instance is **live** while the latest complete read of its table saw it: a read that no longer
lists `exhaust` takes exhaust out of every owner-level read, its history kept, and a later read that
lists it again resumes its series. An empty array is a complete read of no rows. A read that fails, or
holds more records than a read may (2048, or a paged poll's `max_records`), changes nothing about
which rows are live. A spec that stops reading the table, or stops emitting the key, keeps none of its
rows live. A row the latest complete read lacks is **missing** from that read, and **ends** once the
table's `expiry` has passed since it was last observed: a duration on the poll, a minute to a year
(`expiry: 168h`), 7 days when absent, declared only on a poll that reads a table (records with no
`record_key`, or a walk). A row seen again, missing or ended, is live on the series it had
([the lifecycle](/concepts/telemetry/properties/#the-instance-dimension-many-values-of-one-name-on-one-owner)).
A component holds at most 4,096 instances of a key from its tables; a read's new rows past that are
refused with a fault naming `max_instances`.

A poll that reads a table (a walk, or records with no `record_key`) must declare `row`, the noun one
row is (`row: port`, `row: outlet`), and the save refuses it with a message naming the poll when it
is missing. A poll that names rows another way (static instances, or an identified table) may declare
one; a poll that names none may omit it. The console names the table's first column, its counts, its remove confirm and the alarm rule's
instance field by it, and says **Instance** when a poll declares none. The instance read lists it per
key, on each poll that emits the key (`polls[].row`), and draws the keys one poll emits as one table, a
column each. The save refuses a `row` that is not one lowercase word of at most 20 letters (a to z
alone), and one on a poll that names no rows: a poll that reads no table and declares no static
instance (`name[instance]`). A poll of static instances may declare one too (`row: fan`).

### Ports

A poll whose rows are a device's ports (a switch's ports, a PDU's outlets) says so with **`port`**:
its `type`, the connector (`rj45`, `sfp`, `iec-outlet`), and its `protocols`, what the port carries
(`network`, `poe`, `ac_power`). Each row is then a port of the component, named by the instance its
data lands under (`ge2`, `3`), and every value reported under that instance is the port's, whichever
poll reported it. The driver lists no ports by hand: the rows the device answers with are its ports,
so one driver reads a model with 8 ports and a model with 48 the same way. Nothing new is stored: a
component's ports are read from the values it already holds
([`GET /components/{name}/ports`](/reference/api/), `omniglass component port list`, and
the [Ports card](/user-guide/basics/fleet/#ports) on its page).

A poll whose rows are not ports but belong to one (an LLDP neighbor seen on a port, an address the
switch learned on one) says which port with **`port_of`**: `lookup`, a key the driver's port poll
emits, and `key`, an [expression](/concepts/rules/expressions/) over the row that gives the value to
look for. The row belongs to the port whose `lookup` value equals it, on the same endpoint. The API marks a `lookup` value on each port (`lookup: true`), since it is a join
key rather than a fact about the port, and the Ports card leaves it out. The
expression sees `instance` (the row's instance), `parts` (that instance split on dots) and `values`
(the row's values by key, as text), and must give text:

```yaml
polls:
  - name: ports
    row: port
    port: { type: rj45, protocols: [network, poe] }
    instance: { oid: "1.3.6.1.2.1.31.1.1.1.1" }          # ifName: ge1, ge2
    emits:
      - { name: link-state, extract: { oid: "1.3.6.1.2.1.2.2.1.8" }, transform: { map: { "1": up, "2": down } } }
      - { name: port-index, extract: { oid: "1.3.6.1.2.1.2.2.1.1" } }   # ifIndex: 1, 2
  - name: neighbors
    row: neighbor
    port_of: { lookup: port-index, key: "parts[1]" }      # 0.3.1: the neighbor on port index 3
    emits:
      - { name: lldp-neighbor-name, extract: { oid: "1.0.8802.1.1.2.1.4.1.1.9" } }
```

Each protocol names the word a rule reads for it: `network` and `poe` the port's `link` and `power`,
`ac_power` an outlet's `power`. The port types, the protocols and those words come with Omniglass
(`internal/connection/catalog.yaml`); the save refuses a type or a protocol it does not hold, a
protocol the type does not carry, `port` or `port_of` on a poll that reads no table, both on one poll,
a `port_of` with no `lookup` or no `key`, a `key` that does not compile or does not give text, a
`lookup` that no port poll of the spec emits, and a poll that emits `lldp-neighbor-name`,
`lldp-neighbor-chassis-id`, `lldp-neighbor-port-id` or `fdb-port` with no `port_of`. Switch discovery
reads those keys only on the port a row belongs to, so without `port_of` it would read nothing.

A poll may declare `min_interval`, the fastest a **settle watch** may read it (#2891): while a
delivered command whose target the poll emits is unsettled, the outpost reads the poll every second
until the command's window closes, never faster than this. A duration above zero and no slower than
the poll's own `schedule`; absent, a watch reads every second. A device that cannot take a read a
second declares its floor here (`min_interval: 5s`).

An snmp poll reads a table by declaring **`walk`** on its request: `columns`, the column OIDs of one
table whose rows share an index, each walked by GETBULK to the end of its subtree; `max_repetitions`,
the OIDs one GETBULK asks for (25 when absent, at most 100); and `max_rows`, the row cap (10,000 when
absent, at most 100,000). Every emit reads either a column of the walk, landing once per row at the
row's instance, or an OID of the `get` beside it, landing at its own instance as a scalar does:

```yaml
transport: snmp
polls:
  - name: ports
    schedule: { every: 60s }
    request:
      get: ["1.3.6.1.2.1.1.3.0"]                    # sysUpTime.0, a scalar beside the table
      walk:
        columns: ["1.3.6.1.2.1.31.1.1.1.1", "1.3.6.1.2.1.2.2.1.8"]   # ifName, ifOperStatus
        max_repetitions: 25
    row: port
    instance: { oid: "1.3.6.1.2.1.31.1.1.1.1" }    # each row named by its ifName
    emits:
      - { name: uptime, extract: { oid: "1.3.6.1.2.1.1.3.0" }, transform: { scale: 0.01 } }
      - { name: link-state, extract: { oid: "1.3.6.1.2.1.2.2.1.8" }, transform: { map: { "1": up, "2": down } } }
```

Against an agent with ports `10101` and `10102` (ifName `Gi1/0/1` and `Gi1/0/2`), that poll lands
`link-state` at instances `Gi1/0/1` and `Gi1/0/2` and `uptime` at the empty instance. A row is named
by its declared name column (`instance: { oid: <column> }`, a column of the walk), else by its OID
index, the suffix after its column (`10101`, or `6.0.12.41.34.55.66` for a multi-arc index), and the
rules above hold: an empty or unusable name falls back to the index with a fault, and two rows sharing
a name land as `<name>#<index>` (`uplink#10101`). A row a column lacks faults that column's emit on
that row, and the read stays complete. Name a row by a stable column: `ifName`, never `ifDescr`,
which vendors repeat, or `ifAlias`, which is operator text and better collected as its own property.

The walk and the get are **two reads in one task**: each lands or faults on its own. A walk that
reaches the end of every column is a complete read of the table, and only it says which rows exist; a
column past `max_rows` lands the rows read before the cap and faults naming it; a walk the poll's
timeout ends (the whole walk shares it) is a fault naming the column, never an empty table. The save
refuses a walk on any other transport, a walk with no columns, a column that is not a numeric OID,
named twice or under another, a bound outside its range, an emit reading neither a column nor a get
OID, an emit reading both, an OID named as both a get and a column, a name column the walk does not
read, and a column emit with a `name[instance]` suffix.
A spec may declare a **session** block, the auth step the held session runs before anything rides
it ([auth and rejection](/concepts/collection/#auth-and-rejection)). `session.login` is a login
dialog: its `steps` each wait for a prompt (`expect`, a `prefix` or `regex` that may match a prompt
with no line ending, such as `login: `) and `send` a line, which may name a secret input's field
(`${secret.login.password}`, the input declared `kind: secret`), and its `ready` match says the
login passed. `session.terminal` lists the replies retrying cannot fix, each a `match` with a
`class` (`auth`, `host-key`, `certificate`, `protocol`): a line matching one, during the login or
answering any request, moves the session to `rejected`, where the outpost attempts nothing more until
the endpoint's connection fingerprint changes (its secret is rotated, its address, port or transport
changes, the driver's login declaration changes) or an operator retries it (**Retry** on the
rejected session's notice in the console, or `omniglass endpoint retry <component>/<endpoint>`, with
`endpoint:retry`); a label edit changes nothing. `session.reprobe`
(at least `5m`, default never) lets a rejected session try once more on its own. A wrong password the
component answers with a declared refusal then costs one attempt rather than a retry every 30 seconds;
a component that hangs up on a wrong password without saying so costs three (the login budget), and
then reads `rejected` as `auth`. Anchor a prompt's regex (`^login: ?$`): a prompt is matched on a line
the component pauses on, and an unanchored one also matches a banner such as `Last login: `. A spec
whose session only commands would ride (no poll or listener to hold it) refuses at write. Over `ssh`
the session's auth step is the transport's own: `session.credential` names the secret input it
authenticates with (required: a `basic-auth` username and password, or an `ssh-key` username and
private key; a `session.login` beside it only answers keyboard-interactive questions, and a question
nothing declared answers, such as a one-time code, rejects the session), `session.pty` asks for a
terminal and `session.exec` runs a command as the channel instead of a shell. The host key is trusted
on first use and kept as the endpoint's `ssh-host-key`; when it changes the session reads `rejected`
naming both keys, which the gate carries as data (the refusal's entry in `endpoint-rejection` ends with the pinned and the
offered key). The console's **Trust this key** on the session's notice trusts the offered one after
a confirm ([held sessions](/user-guide/collection/outposts/#a-changed-key)), and so does
`omniglass endpoint retry <component>/ssh --host-key <the offered key>`. While the refusal holds, the key must be
the offered one it names (any other is refused, 409, and changes nothing; retry without a key first
to have the outpost read a key the component presents since); with no refusal held, `--host-key`
declares a pin ahead of time, for a replacement whose key you already know.

A driver on `tls` speaks the line protocol over a TLS connection, its handshake the transport rung
([tls](/concepts/collection/transports/#tls)). How the handshake judges the certificate is the driver's
`tls-mode` input, a string input the engine reads by name, like `host` and `port`: `verify` (the
certificate chains to one of the outpost's system roots and names the host), `pin` (the first public
key offered is trusted, any other refused) or `skip` (nothing is checked). The driver declares its
default, as the lab's `newtron-nvp-tls` declares `pin` for gear that signs its own certificate; a
driver that declares no `tls-mode` input verifies; and a spec that defaults it to `skip` refuses at
write, since skipping verification is only ever an operator's choice. An operator edits the mode in
location on the endpoint like any input, which moves its connection fingerprint, so a session a
certificate refused tries again under the new mode with no retry. A refused certificate reads
`rejected` with class `certificate` and its reason; for a pinned key that changed, the reason names
both keys and `omniglass endpoint retry <component>/tls --certificate <the offered key>` trusts the new one.

```yaml
transport: tls
inputs:
  - { name: host, kind: string, required: true }
  - { name: port, kind: number, default: "51326" }
  - { name: tls-mode, kind: string, default: pin }
```

A spec may also declare its **reachability ladder** (`ladder`), bottom up: `ladder.ping.enabled`
(whether to ping at all; a ping is informational only, except [while a refusal is held](/concepts/collection/#a-held-refusal-is-watched-by-ping)), `ladder.transport.rung` (the
gate: `connect` on the transport's port, the protocol's `handshake`, or a named `request` answered,
given as `ladder.transport.request`, where an open port cannot be detected; it runs as a line over
`tcp`, a datagram over `udp`, or a get over `snmp`) and
`ladder.session.enabled` (whether a login rung exists). Every field defaults from the
transport registry, so most drivers declare nothing, and a rung the transport cannot run refuses at write. A
cloud API is never pinged, but its 443 is checked open before its session runs:

```yaml
transport: http
ladder:
  ping: { enabled: false }
  transport: { rung: connect }
```

A refusal at a rung gates that rung and the ones above it for the endpoint; the rungs below keep
reporting ([the gate](/concepts/collection/#the-connection-fingerprint-and-the-layered-gate)),
except an snmp endpoint's get, which carries the community, so beneath its auth gate it is not sent
and reads up, held (`held: auth since <ts>`): the refusal was an answer. It reads down only once a ping
that was answering stops.

A udp driver speaks the line protocol as datagrams ([udp](/concepts/collection/transports/#udp)). An open
udp port cannot be detected, so it must name its request rung, and it may declare a `listen-port`
input, the local port its endpoint binds, which its requests leave from and the component's pushes
arrive on (unset, the outpost picks one, which suits a component that answers to a request's source).
A datagram counts as the component's when it comes from the component's address, from any port, so gear
that answers from a separate send socket works; one from any other address is dropped and logged.
Every udp request declares its reply's shape (`reply`), since a datagram's answer is told from a
late reply to another ask only by it. An endpoint whose `host` is a DNS name follows the name when it
moves: the outpost re-resolves it once per tick, bounded by half the endpoint's timeout, and keeps the
socket, so a component that changes address is found again without a restart (a literal IP is never
resolved). A request may declare `retries` (udp only, 0 to 5), how many times a lost datagram is
re-sent within
the endpoint's timeout: a poll and the request rung default to 2, and a **command to none**, so
declare them only on a command that is safe to send twice (one that names its value, never a
relative step):

```yaml
transport: udp
inputs:
  - { name: host, kind: string, required: true }
  - { name: port, kind: number, default: "51327" }
  - { name: listen-port, kind: number }
ladder:
  transport:
    request: { line: "GET INPUT", reply: { prefix: "INPUT " } }
commands:
  - command_type: set-input
    request: { line: "SET INPUT ${value}", reply: { prefix: "INPUT " }, retries: 2 }
```

Over udp a `session` block may declare only `terminal` replies: nothing logs in or is held, and a
reply it names gates the endpoint at the transport rung.

An snmp driver's rung is a get of a standard OID, sysUpTime.0 unless it names another under
`ladder.transport.request.get` (numeric OIDs only; a line is refused), sent with the endpoint's
`community` secret. A v2c agent drops a wrong community silently, so it reads not answered and
retryable; an agent answering `authorizationError` reads rejected, class `auth`:

```yaml
transport: snmp
ladder:
  transport:
    request: { get: ["1.3.6.1.2.1.1.2.0"] }
```

An http or https driver sends real requests ([http and https](/concepts/collection/transports/#http-and-https)).
A request declares its `method` (GET unless it says otherwise), `path`, `query`, `headers`, a `body`
(a JSON value, encoded by its `body_format`: `json`, `form`, `xml` or `text`) and the answer's
`format` (`json`, `xml`, `html` or `text`, declared rather than read off the `Content-Type`, which gear
mislabels). An emit locates its value with one selector the format admits: a `jsonpath` on a json
answer, an `xpath` on an xml answer (its prefixes declared on the request's `namespaces`) or on an html
page, a `regex` on any. A selector must find exactly one value: none, or more than one outpost, is a
fault naming the emit, and the rest still land. A command's request renders `${value}` and
`${arg.<key>}` where you place them, escaped for where they land (a path segment, a query value, a
JSON or xml body), and a JSON body leaf that is exactly `${value}` keeps the value's type, so an
intended volume is sent as a number. A device's own units are shaped at the edge, so the platform
holds the canon either side: an emit's `transform: { scale: 0.01 }` reads a device's percentage as the
ratio (41 lands as 0.41), and a command binding's `transform: { scale: 100 }`, the inverse, scales the
intended value before `${value}` is substituted (an intended 0.41 goes out as 41). A response settle
reads the reply back through the same scale, so it compares to the intended value in the canon's
units. A command's transform declares a scale alone, and refuses a value that is not a number. A request never names a secret and never sets `Authorization`
or `Cookie`: the credential is the session block's.

```yaml
transport: https
inputs:
  - { name: host, kind: string, required: true }
  - { name: port, kind: number, default: "443" }
  - { name: tls-mode, kind: string, default: pin }
  - { name: login, kind: secret, secret_type: basic-auth, required: true }
session:
  credential: login
  scheme: basic
polls:
  - name: audio
    schedule: { every: 30s }
    request: { path: /api/audio }
    emits:
      # The bar reports 0 to 100; volume stores the ratio (0 to 1).
      - { name: volume, extract: { jsonpath: volume }, transform: { scale: 0.01 } }
  - name: firmware
    schedule: { every: 1h }
    request: { path: /api/status.xml, format: xml, namespaces: { d: "urn:polaris:dsp:1", sys: "urn:polaris:system:1" } }
    emits:
      - { name: firmware-version, extract: { xpath: "/d:status/sys:device/sys:firmware" } }
commands:
  - command_type: set-volume
    transform: { scale: 100 }   # the intended ratio, in the bar's 0 to 100
    request: { method: POST, path: /api/audio/volume, body: { volume: "${value}" } }
    settle: { from: response, success: { regex: '"ok":\s*true' } }
```

`session.scheme` says how the credential `session.credential` names rides every request: `basic` (a
`basic-auth` secret), `bearer` (a `bearer-token`), `api-key` (an `api-key`, placed by
`session.api_key: { in: header, name: X-Census-Key }` or `{ in: query, name: apikey }`), or `digest`
(a `basic-auth` secret answered as HTTP digest, MD5 or SHA-256: the outpost holds the component's
challenge, answers a stale nonce afresh, and never sends the password). A 401 to a
credentialed request reads `rejected`, class `auth`, and nothing credentialed is sent again until the
endpoint's connection fingerprint changes; a `session.terminal` rule may name a `status` (a gear's
403 for a wrong credential) or a body match. Any other 4xx faults that request alone and waits its
interval; a 408, 429 or 5xx retries on the backoff, no sooner than a `Retry-After`; a redirect is
not followed. The reachability probe never sends the credential, so an http endpoint's
`endpoint-authenticated` is proven by its polls; a driver whose commands carry a credential needs a
poll to carry it to the outpost. Over `https` the `tls-mode` input and the pinned key work as over `tls`
(above), and `omniglass endpoint retry <component>/https --certificate <the offered key>` trusts a changed key.

Gear whose web API signs in once declares `session.login` instead of a scheme
([logging in over http](/concepts/collection/transports/#logging-in-over-http)): the login dialog a telnet
driver declares, its steps requests. A step names only the secret fields it sends
(`${secret.login.password}`); the outpost keeps the session it opens (the component's cookies, the
values `capture` locates in the last answer, the `headers` that send them) in its memory alone, per
endpoint, and logs in again only when a request draws a 401, a redirect to the declared login
`path`, or the declared `expired` text, then replays that request once. A form login:

```yaml
session:
  login:
    path: /login
    steps:
      - request:
          method: POST
          path: /login
          body_format: form
          body: { username: "${secret.login.username}", password: "${secret.login.password}" }
```

A token login captures the token and sends it as a bearer; `expiry` renews it before it lapses:

```yaml
session:
  login:
    steps:
      - request: { method: POST, path: /api/login, body: { username: "${secret.login.username}", password: "${secret.login.password}" } }
    capture: [{ name: token, extract: { jsonpath: token } }]
    expiry: { jsonpath: expires_in }
    headers: { Authorization: "Bearer ${session.token}" }
    expired: { regex: "token expired" }
```

A login the component refuses (a 401, a redirect back to the login page, another 4xx, or a last
answer without its `ready` text or a value it captures) is tried once: the endpoint reads
`rejected`, class `auth`, with the component's reason, and logs in again only when the fingerprint
moves (fix the secret in place with `omniglass secret update`, or edit the endpoint's inputs). A
login answered with a 5xx or a dropped connection is retried, but the third in a row reads
`rejected` too. A session refused right after a fresh login reads `rejected`, never a second login.
`expiry` is seconds, held between 10 seconds and 30 days; zero or a missing value means none. A
login declares no scheme beside it, its step paths open with a literal `/`, and a header it sends
names only a capture, never a secret, `Cookie` or a header a poll or command sets.

A component whose web page updates live from a server-sent events stream declares the stream in its
session block, and listeners claim its events ([a server-sent events
stream](/concepts/collection/transports/#a-server-sent-events-stream)). The stream is a `GET` (a `path`, a
`query`, `headers` other than `Accept` and `Last-Event-ID`, which the outpost sends), read as `json`
(the default) or `text`, and it rides the session's scheme or login like every request. A listener
over http declares no `arm` (a stream has no upstream); its `match` may name the event (`event:
change`), and carry one data rule: a `prefix`, a `regex`, or a JSON `field` (`{ path: path, equals:
status.audio.volume }`, or a `regex` in place of `equals`):

```yaml
session:
  credential: login
  scheme: basic
  stream: { path: /api/events }
listeners:
  - name: volume-change
    match: { event: change, field: { path: path, equals: status.audio.volume } }
    emits:
      - { name: volume, extract: { jsonpath: value }, transform: { scale: 0.01 } }
```

The outpost holds the stream as the endpoint's session: it reads `up`, `recovering` after a drop (it
resumes from the last event id after the server's `retry`, landing nothing twice), and `rejected`
when the component refuses its credential, which also gates the endpoint's polls and commands. A
stream needs a listener (with none, nothing holds it), and a listener over http needs the stream.

A component whose control API is a websocket declares `transport: websocket` (or `wss`, over the
TLS handshake, with a `tls-mode` input as `tls` and `https` take), and one held socket carries its
polls, its commands and its listeners ([websocket and wss](/concepts/collection/transports/#websocket-and-wss)).
`session.upgrade` is the `GET` that opens it (a `path`, the root when absent, a `query`, `headers`,
never one the handshake owns), riding the session's scheme (`basic`, `bearer` or `api-key`; not
`digest`) or an http login. A request is a frame: a `line` sent as is, or a JSON `body` (a
whole-leaf `${value}` keeps the intended value's type). Its `reply` may `correlate` by a field: the
outpost writes a fresh id into that field of the body each time it sends it, and the answer is the
frame carrying the id back, so pushes and other answers between never confuse it. A listener's
`arm` is the subscribe frame, sent on every connection (one line, compact JSON), and its `match`
claims a push as any held session's does, a JSON `field` match the usual choice:

```yaml
transport: wss
session:
  credential: login
  scheme: basic
  upgrade: { path: /api/ws }
listeners:
  - name: volume-change
    arm: ['{"type":"subscribe","paths":["status.audio.volume"]}']
    match: { field: { path: path, equals: status.audio.volume } }
    emits:
      - { name: volume, extract: { jsonpath: value }, transform: { scale: 0.01 } }
commands:
  - command_type: set-volume
    transform: { scale: 100 }
    request: { body: { type: set, path: status.audio.volume, value: "${value}" }, reply: { correlate: id, error: { regex: '"type":"error"' } } }
    settle: { from: response, extract: { jsonpath: value } }
```

A component that answers a request without echoing an id declares a `field` reply instead (`reply:
{ field: { path: type, equals: result } }`), or a `prefix` or `regex` for a text frame. The socket
reads `up`, `recovering` when the component drops it or stops answering the outpost's pings, and
`rejected` when the upgrade is refused with a `401` or a `403`, after one attempt.

A telnet driver:

```yaml
session:
  login:
    steps:
      - { expect: { regex: "^login: ?$" }, send: "${secret.login.username}" }
      - { expect: { regex: "^Password: ?$" }, send: "${secret.login.password}" }
    ready: { prefix: "Newtron Panel 7 NVP ready" }
  terminal:
    - { class: auth, match: { prefix: "auth rejected" } }
  reprobe: 1h
```

A command binding declares its **settle** rule to read the device's answer: `settle: { from: response, ... }` to judge the reply as success or failure (extracting a value or matching a confirmation), or `settle: { from: observe }` to wait for the next probe to report the intended value (or simply record the issue if the device answers nothing you can judge). A **fire-and-forget** command (for example `reboot`) sets no value: it has no `target_property_type` or `target_metric_type` arm in the command type catalog. A fire-and-forget command ends on its outpost's execution report: it reads `sent-not-confirmed` once the device accepts it, since nothing shows it worked. It needs no settle rule. Where the device's reply does prove it worked, declare `settle: { from: response, success: { regex: ... } }`, and a matching reply settles it (`extract` is refused, since there is no value to compare). A **settleable** command (for example `set-input`) sets a value and opens an intended one, and judges success by reading the reply or waiting for the next probe to observe it.

A poll's `schedule.every` is how often the outpost asks the device, on the outpost's own timer rather
than its heartbeat: a `10s` poll runs every ten seconds at a stable phase of its own, whatever
the heartbeat.
A poll whose fetch fails (the device rebooting, say) retries sooner, on a backoff that starts at
one second and doubles up to the interval, so a daily poll is not lost for a day. A listener's pushes land as they arrive
whatever the schedule. Changing a spec (or its version) reaches the endpoints already attached through it: their tasks
re-derive in the update's own transaction, under its one audit row, and the next poll runs the
new spec; an official spec a new release ships reaches them at boot the same way.
A row without a spec is a **stub** and cannot be attached; specs are
authored over the API or CLI (`omniglass driver create --spec ...`) and **validate at write**,
so a spec that references an unregistered sample name, an unknown secret shape, or a broken
template refuses with the fault named (422). Attaching a driver to a component happens on the
component's own detail ([outposts and reachability](/user-guide/collection/outposts/)): the spec
derives the endpoint and its tasks. Its inputs (the host, the port, an attached secret by name or id) then
edit in place on the endpoint's blade or with `omniglass endpoint update <component>/<endpoint> --inputs ...`, checked
against the spec's declared inputs; no re-attach. Clearing an optional input restores its default;
a required one cannot be cleared.

## A driver that only receives pushes

A service that sends its own data needs no endpoint, since nothing connects to it. Its driver names no
`transport`, and no polls, listeners or commands. It says only what the service reports, under
`provides`. The lab's booking service is one. It schedules systems, so its entry is a `schedules` one:

```yaml
version: 1
provides:
  - type: schedules
    instances: records
    for: system
    record_key: { key: booking-room-id, unique: true }
    values: [booking-state, booking-count]
    expect_every: 2m
```

| Field | What it says |
|---|---|
| `type` | The relationship type: `manages` (the service manages what each record describes, and can send its commands when the entry says how) or `schedules` (a booking service and the systems it books) |
| `record_key` | The key the service names its records by: a registered property type |
| `values` | The catalog names a record carries |
| `expect_every` | The longest the service should go without pushing, `30s` or more. Past it, the [Not heard](/concepts/fleet/relationships/#when-a-service-goes-quiet) alarm raises |
| `record_every` | The longest a record can go without being reported. Past it, the record is [missing](/concepts/fleet/relationships/#when-a-service-stops-listing-something). Only on a `manages` entry: a schedules relationship keeps no time of when each record was last reported |

The driver does not say what kind of service it is for. That is its product's
[component type](/concepts/fleet/core-entities/#catalog-reference-data-component_type), such as
`booking-service`, which is also what a slot asks for one by.

The shortest `expect_every` counts when a driver declares more than one. Both times are durations, such as
`90s` or `2m`. An `expect_every` under `30s` is refused: the server checks every 15 seconds, so it cannot
time a shorter quiet. A driver with no transport may not declare inputs, a session, a ladder, a
collector, stars, an identity or a `health_check`: each of those needs an endpoint, and the save says which to drop.

**A service that pushes only on change** leaves `expect_every` out and names a health check instead, at
the top of the spec. It is one of the driver's own polls, and `every` repeats that poll's schedule, so
the driver does have a transport:

```yaml
version: 1
transport: https
health_check: { poll: health, every: 30s }
polls:
  - name: health
    schedule: { every: 30s }
    request: { path: /api/health }
    emits:
      - { name: service-state, extract: { jsonpath: status } }
```

What the services push is on [relationships](/concepts/fleet/relationships/#a-service-that-sends-its-own-records).

## A driver that matches its records

A driver can say which component or system a record is, so each link is proposed and nobody has to look it up.
A person approves it. Add
`match` to the record's entry under `provides`:

```yaml
provides:
  - type: manages
    instances: records
    for: component
    record_key: { key: ucc-device-id, unique: true }
    match:
      - 'record["serial-number"] == component["serial-number"]'
      - 'record["mac-address"] == component["mac-address"]'
  - type: manages
    instances: records
    for: system
    record_key: { key: ucc-room-id, unique: true }
    match:
      - 'any(members, #["ucc-room-id"] == record["ucc-room-id"])'
```

The lines are tried in order, and the first that finds anything settles it. What happens then is on
[relationships](/concepts/fleet/relationships/#when-a-driver-matches-its-records).

| In a line | What it reads |
|---|---|
| `record["key"]` | A value this driver reads for the record, after its transform, or the record's own ID under its record key |
| `component["key"]` | The component's own value now, on an entry `for: component` |
| `system["key"]` | The system's own value now, on an entry `for: system` |
| `any(members, ...)` | True when one component in the system fits; `#["key"]` is that component's value. Only on an entry `for: system` |

- **Each line needs one plain `==`** between a value of the record and a value of the component, system or
  member. That is what Omniglass looks up, so a line never compares every record with every component.
  Join more conditions with `&&`.
- **The driver must emit what it compares.** A line that reads a `record` key that no function with that
  `record_key` emits is refused at save, as is a key that is not a property type, and a name: names are never compared.
- **Quote the line.** In YAML, a `#` after a space starts a comment, so an unquoted `any(members, #[...])` is cut short.
- **A value lands once it is linked.** In the example, each device's record also says its room's ID (the platform's own words), so once a
  codec is linked it holds that ID, and the system can be matched through it.
- **A record's own ID is this service's.** When a line compares the record's key, as `ucc-room-id` does in the
  example, a component's value counts when this service gave it, or when the component or a person says it.
  One that another service gave does not count.
- **Only a `manages` entry has lines.** A match proposes a manages relationship and nothing else, so a
  `schedules` entry with `match` is refused at save: a booking service's records are related by a person.

## A poll that lists every record

A poll that reads `records` and a `record_key` can say it returns the service's whole list, with
`lists_records: true`:

```yaml
polls:
  - name: devices
    schedule: { every: 30s }
    request: { path: /api/devices }
    records: devices
    record_key: { key: ucc-device-id, extract: { jsonpath: id } }
    lists_records: true
```

When one run reads every page with no error and no cap, each live record on that key that the
list left out is [missing](/concepts/fleet/relationships/#when-a-service-stops-listing-something). An
empty list read to the end counts. A run that stopped early, was capped, or had an element with no
record key says nothing about what is missing. A save refuses `lists_records` on a poll with no
`records` or no `record_key`, and a second poll on the same key in one driver.

## A driver that receives webhooks

A cloud service or a component that posts to omniglass declares `transport: webhook`
([push ingress](/concepts/collection/transports/#push-ingress-webhooks-on-the-server)). Nothing is dialed,
so the spec declares listeners alone (no poll, no command, no ladder), and the server hosts them.
The session block says how a post is authenticated, never by default: `scheme: hmac` with a
`credential` naming an `hmac-key` secret input and a `webhook.signature` (the `header` it rides,
`algorithm` sha256 or sha1, `encoding` hex or base64, a `prefix` such as `sha256=`, and the
`timestamp` header the sender signs, joined to the body by a `separator`), `scheme: token` with a
`bearer-token` input and `webhook.token` (its `header` and `prefix`), `scheme: basic` with a
`basic-auth` input, or `scheme: none`, which checks nothing and leaves the endpoint reading
unsigned. Teach hmac over a signed timestamp first: a timestamp more than five minutes off is
refused, and `webhook.delivery` (the header carrying each post's delivery id) makes a sender's
redelivery land once. `webhook.format` says how the body is read (`json`, `xml`, `form` read by
`key`, or `text`), `webhook.challenge` names the query parameter a sender's `GET` verifies the URL
with, and a listener's `match` may read a header the sender sets (`header: { name, equals }` or
`regex`). What no listener claims lands as a log line, and a claimed post also lands its raw line
unless the listener says `log: false`. The lab's `ucc-webhook` driver maps the simulated UCC
service's meetings:

```yaml
transport: webhook
inputs:
  - { name: signing-key, kind: secret, secret_type: hmac-key, required: true }
session:
  scheme: hmac
  credential: signing-key
  webhook:
    signature: { header: X-UCC-Signature, prefix: "sha256=", timestamp: X-UCC-Timestamp }
    delivery: X-UCC-Delivery
listeners:
  - name: meeting-started
    match: { header: { name: x-ucc-event, equals: meeting.started } }
    emits:
      - name: call-started
        message: { value: "Meeting started" }
        attributes: { meeting: { extract: { jsonpath: meeting } } }
      - { name: call-state, extract: { jsonpath: event }, transform: { map: { meeting.started: active } } }
```

Attaching it creates the endpoint and mints its token, the `webhook-token` secret on the component:
reveal it with `omniglass secret reveal <component id>/webhook-token` (audited) and give the sender
`/api/v1/webhooks/<token>` on the server's address and the signing key. `omniglass endpoint
rotateToken <component>/webhook` mints another, and the old URL answers 404 at once.

## Collector

A spec may say who collects its endpoints: `collector`, either `outpost` (the default, which follows the
[outpost settings](/concepts/collection/outposts/#where-an-endpoint-is-collected)) or `server`. Leave it out
nearly always. Declare `server` only when one endpoint of a device's driver talks to something only the
server can reach, so no site has to pin that endpoint by hand:

```yaml
collector: server
```

It applies to every endpoint attached through the driver, and to no other endpoint of the component, which
keeps following the bindings. The order is the endpoint's own pin, then the driver's declaration, then the
component, location and platform bindings, then the server, so a pin still wins. An endpoint read names the
driver as its placement source (`source: driver`). Changing `collector` on an existing driver moves its
endpoints, and the edit is refused unless the caller may bind the secrets those endpoints carry
(`secret:bind`). A shipped driver's new declaration reaches endpoints at boot with no caller to ask: the endpoints move,
and one audit row (a `move` of the driver, with no actor) names the driver, how many moved, and from which
collector to which.

This is not for a cloud API. A cloud API gets its own standalone driver on one cloud component, and how its
data fans out to devices is a separate question ([#3556](https://github.com/hyperscaleav/omniglass/issues/3556)).

## Stars

A spec may **star** the keys worth seeing at a glance (a display's power and input, a codec's call
state): `stars`, an ordered list of keys. Each star is a key spelled exactly as the spec's emits
spell it, without its instance suffix, so a star covers every instance of the key. Metrics,
properties and events share one name space, so a bare key resolves to one signal on one lane, and
a star names no lane of its own. The write refuses, naming the key and the reason, a star the spec
never emits (no poll or listener emits it), a star on an event key (only metric and property keys
are starred), one instance of a key (`link-state[ge1]`), and the same key listed twice. There is no
cap, and the list's order is the order a reader shows them in.

```yaml
version: 1
transport: http
stars: [power-state, video-input]
polls:
  - name: status
    schedule: { every: 30s }
    request: { path: /api/status }
    emits:
      - { name: power-state, extract: { jsonpath: power } }
      - { name: video-input, extract: { jsonpath: input } }
```

The driver read (`omniglass driver get`, `GET /drivers/{namespace}/{name}`, and the list) carries
`stars`, each resolved along the search path to `{key, lane, namespace}`: an operator's local key
of the same name shadows the builtin one ([ADR-0318](/developer/architecture/decisions/adr-0318/)). The read
derives them from the spec on every read, so a star whose key has since left the catalog is left
out. Stars change nothing about collection: they decide only what a page shows first.

A value is starred when the driver that produced it stars its key, read off the value's own
source: the endpoint that observed it, or the service's endpoint for a value a service reported.
So a service's stars show on the systems and components its records land on (a system's call state
from a meeting platform), never on the service itself unless it holds the value too. The
view reads `omniglass component glance <name>` (`GET /views/components/{name}/glance`) and
`omniglass system glance <name>` (`GET /views/systems/{name}/glance`) answer an owner's starred
keys, each with its lane and the producing driver's fastest poll that emits it, and the rows that
hold them; the system read adds each member's. They need the owner's read alone, not `driver:read`.

## Identity

Someone calling a vendor needs to say exactly which device they are calling about. For most devices that is a
serial number. A cloud service has none, but it has an account. Only the driver knows what its component goes by,
so the driver says: `identity` is an ordered list of the keys that tell one component from every other one like
it. The first lines of the component's page show their values, on every tab
([which component it is](/user-guide/basics/fleet/#which-component-it-is)).

**Most drivers need no list.** A driver that lists nothing has a default: the serial number, then the hostname, or
the IP address when there is no hostname. A component with no driver has the same default.

Write a list when that is not what your component goes by:

```yaml
version: 1
transport: https
stars: [service-state]
identity: [account-id, hostname]
polls:
  - name: account
    schedule: { every: 5m }
    request: { path: /api/account }
    emits:
      - { name: account-id, extract: { jsonpath: id } }
      - { name: hostname, extract: { jsonpath: host } }
```

**Your list replaces the default.** It does not add to it, so list the serial number too if you still want it.
There is no cap: list as many keys as help, best first.

The list follows the same rules as [stars](#stars): each key is one the spec emits, without its instance, a
metric or a property and never an event, and listed once. A key cannot be in both lists, because the page
would show it twice. A save that breaks a rule is refused, and the refusal names the key.

List what does not change while it is the same component. A serial number does not change. A firmware version
does, so leave it out: it is on Telemetry with everything else.

**Which values show, and in what order.** The keys of the component's own drivers come first, in the order each
driver lists them. With two drivers, the driver names set the order, and the default applies only when neither
lists any. Then come the keys listed by the services that report on the component. So a platform's driver can
list a key, and its value shows on every component the platform reports it for. Each key shows once, and only
when it has a value, whether someone typed it or it is reported. A
[default](/admin-guide/catalog/products/) from the product is not a value here, since it is the same on every
component of that product. A key with one value per port or outlet does not show either, unless the component
also reports one for itself.

`omniglass component glance <name>` (`GET /views/components/{name}/glance`) returns the values as `identity`,
beside the starred ones. Each has its `key`, `value` and `value_origin`, which says where the value came
from. When someone typed a value and a different one is reported, `reported` has the other one.

The driver read lists the keys as `identity`, resolved the way `stars` is. When the driver lists none, they are the
default and `identity_default` is true, so you can see what it falls back to. There, `instead_of` on `ip-address`
names the key it stands in for.
