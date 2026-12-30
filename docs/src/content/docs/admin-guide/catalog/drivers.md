---
title: Drivers
description: "The Drivers catalog: official rows read-only, admin-gated custom ones, attaching a driver to an endpoint, built-in and collected data, records and record keys, and checking a spec."
sidebar:
  order: 303
---

**Catalog, under Components: Drivers** (`/drivers`, with `driver:read`, covered by every viewer's `*:read` floor)
is the directory of **drivers**: the normalized menu that turns a device family's API into
what to fetch, how to parse it, and what actuates,
on the same flat-catalog pattern as [Location Types](/admin-guide/catalog/location-types/) and [Tags](/admin-guide/values/tags/).
Where a [vendor](/admin-guide/catalog/products/#vendors) names who a device comes from, a driver names how it is
talked to (for example `Generic SNMP` or `Newtron NVP`). Each row shows the **name** (the
operator-facing name, for example `snmp-generic`), the **label**, an optional
**version**, and its **origin** (**official** or **custom**). A driver also carries
an `id`, a uuid minted by the database, the internal address the handle resolves to
([ADR-0062](/developer/architecture/decisions/adr-0062/)); the handle is what you type and read.

A driver's body is its **spec**, a versioned declarative document (data, not code) that one engine
interprets. Writing one is driver-author work, covered by [the driver spec](/developer/integration/driver-spec/);
this page is what an admin does with the catalog around it.

## The catalog

A driver's drawer lists the products that use it and the components it serves, and links each metric,
property and command type its spec names: see [Follow the catalog](/admin-guide/catalog/).

A driver is consumed by the [product](/admin-guide/catalog/products/) catalog: a product references its driver
through an optional `driver_id`, chosen from the driver picker on the product's create and edit forms,
and the shipped generic device product binds the generic SNMP driver this way. See
[core entities](/concepts/fleet/core-entities/) for where it sits in the fleet model.

- **New driver** (with `driver:create`, an admin permission) opens a create drawer: give it a
  **name** (unique tenant-wide, e.g. `snmp-generic`), a **label**, and,
  optionally, a **version**.
- Pick a row to open its **detail blade**. The footer **Edit** pencil (with `driver:update`) edits
  the label and version. The blade does not edit the **name**: rename a custom driver with
  `omniglass driver rename <name> --name <new>` (`driver:rename`), which keeps every product and
  endpoint that uses it and re-derives the endpoints' tasks under the new name, as a version change
  does. **Delete**
  (with `driver:delete`) removes the row, behind a confirm.
  **New**, **Edit** and **Delete** show only to someone whose grant covers
  [everything](/admin-guide/catalog/#who-may-change-a-list).
- An **official** row is always read-only: the blade footer shows one note, "Official, read-only", with the reason on hover: "Official: ships with Omniglass and updates with it."
  Omniglass ships one official driver, the generic SNMP driver every unclassified device reads
  through (rendered under [the declarative menu](/concepts/collection/#drivers-the-declarative-menu)),
  upserted idempotently at boot so it cannot drift install to install; add a custom driver for
  anything else. A lab adds the drivers of its fictional brand universe as custom rows, each with
  a real spec, the way you would add your own
  ([ADR-3250](/developer/architecture/decisions/adr-3250/)); the examples below name them. Every
  shipped and lab driver **stars** the values worth seeing at a glance (a display's power and input, a codec's call
  state), listed in that table's Stars column; a page opens on the values its drivers read and
  star, a meeting platform's on the rooms it reports for. A custom driver stars its own in its spec ([stars](/developer/integration/driver-spec/#stars)).
  Beside it, the Identity column lists the keys that tell one component from another, which a component's
  page [opens with](/user-guide/basics/fleet/#which-component-it-is). Most drivers list none and have the
  default: the serial number, then the hostname or IP address. A custom driver can list its own
  ([identity](/developer/integration/driver-spec/#identity)).
- **Delete** refuses while an **endpoint is attached** through the driver (422): an attach
  derives real collection work from the spec, so the driver cannot vanish out from under it.
  The [product](/admin-guide/catalog/products/) link stays soft: `product.driver_id` is
  `on delete set null`, so deleting an unattached driver detaches it from those products
  (their driver clears) rather than blocking. Official rows stay refused outright (422).

Minting a driver is admin-gated; the picker that consumes it lives on the
[product](/admin-guide/catalog/products/) create and edit forms. The same operations are `omniglass driver
list/get/create/update/delete` from the CLI (see the [CLI reference](/reference/cli/)).

## Attaching a driver to an endpoint

A row without a spec is a **stub** and cannot be attached. Attaching happens on the component's own
detail ([outposts and reachability](/user-guide/collection/outposts/)): the spec derives the endpoint and its
tasks. The endpoint's inputs (the host, the port, an attached secret by name or id) then edit in place on its
blade or with `omniglass endpoint update <component>/<endpoint> --inputs ...`, checked against the
spec's declared inputs, with no re-attach. Clearing an optional input restores its default; a required
one cannot be cleared.

Changing a spec (or its version) reaches the endpoints already attached through it: their tasks
re-derive in the update's own transaction, under its one audit row, and the next poll runs the new
spec. An official spec a new release ships reaches them at boot the same way. A spec **validates at
write**, so one that references an unregistered sample name, an unknown secret shape, or a broken
template refuses with the fault named (422).

A webhook driver's attach also mints the endpoint's token, the `webhook-token` secret on the
component: reveal it with `omniglass secret reveal <component id>/webhook-token` (audited) and give
the sender `/api/v1/webhooks/<token>` on the server's address and the signing key.
`omniglass endpoint rotateToken <component>/webhook` mints another, and the old URL answers 404 at
once.

## Built-in and collected data

An endpoint carries two kinds of data, and a driver configures only one of them:

- **Built-in data** is what Omniglass knows about the endpoint itself, and every endpoint gets it,
  whatever its driver, because the endpoint cannot work without it:
  - its reachability ladder's readings and timings;
  - a held session's state and reason;
  - the gate and the pins it holds;
  - `collection-failed`;
  - its own collection telemetry, once a report window: how long its polls took and how many failed,
    the pushes its listeners claimed and did not, and for a webhook endpoint the posts the server
    accepted and refused.

  Omniglass produces it from the endpoint's transport. A driver never declares or emits it, and a
  spec that emits one is refused. A driver only tunes how some of it is gathered: its `ladder` ([the driver spec](/developer/integration/driver-spec/))
  picks the reachability rung and whether to ping. The keys are the `outpost-probe` and `platform` writer
  classes, listed from the code on [who writes a key](/concepts/telemetry/properties/#who-writes-a-key-the-writer-class).
- **Collected data** is what the device's own API says: a volume, a call state, an input. It is
  exactly what the driver's polls and listeners emit, each a **collected** key, and the driver
  decides what is read and how often (a poll's `schedule.every`).

A device that only pushes, or reports little of its own, still carries its built-in data; what makes
it worth watching is what its driver collects.

## Records and record keys: one answer about many owners

A cloud service or a controller fronting many devices answers about all of them at once: one
request lists every room, one webhook post names two. A poll or a listener reads such an answer
with two fields:

- `records` names the array in the JSON body (`rooms`, or `data.rooms`). Each element is read as
  its own payload, so every emit (and the record key) reads once per element.
- `record_key` names the **key**, a registered property type such as `ucc-room-id`, and the
  extract that reads its value off each element.

```yaml
polls:
  - name: rooms
    schedule: { every: 30s }
    request: { path: /rooms }
    records: rooms
    record_key: { key: ucc-room-id, extract: { jsonpath: id } }
    emits:
      - { name: call-state, extract: { jsonpath: state } }
```

Polled against `{"rooms":[{"id":"r1","state":"in-call"},{"id":"r2","state":"idle"}]}`, that
function yields two `call-state` values, one naming room `r1` and one naming `r2`. An element with
no `id` lands nothing while the others land; however many elements miss, the run reports one fault
counting them and naming the first ten. At most 2048 elements are read from one answer, and one
fault says how many past that were not. A listener reading `records` must declare a `record_key`
unless it emits only log lines; a poll reading `records` with no `record_key` reads a table on its own
component instead (a table, one instance per row; see [the driver spec](/developer/integration/driver-spec/)). Log lines carry no
record key and land as before. A save refuses a key that is not a registered property type, an
extract the transport cannot read, and `records` on anything but a JSON body. A
[preview](#check-preview-and-run-a-poll-now) shows each sample's record key.

### A poll that lists every record

When a poll returns the service's whole list, add `lists_records: true`. A read that gets every page
without error then tells Omniglass which records the service no longer lists, and each one is marked
[missing](/concepts/fleet/relationships/#when-a-service-stops-listing-something). Use it on the poll
that lists every system or every component, and not on one that lists only some, such as a list of
volumes.

### Paged lists

A platform with thousands of rooms lists them a page at a time. A poll that reads `records` declares
`paginate` on its request, and one poll walks every page, gathers the records of all of them, then
identifies and fans them out once, exactly as a single answer is. The engine knows no field name:
the driver spells every one, so a platform's own cursor name appears only in its driver.

```yaml
polls:
  - name: rooms
    schedule: { every: 30s }
    request:
      path: /api/rooms
      paginate:
        style: cursor
        size_param: page_size
        size: 100
        cursor_from: next_page_token     # where each answer carries the cursor
        cursor_param: next_page_token    # the query parameter it is sent back in
    records: rooms
    record_key: { key: ucc-room-id, extract: { jsonpath: id } }
    emits:
      - { name: call-state, extract: { jsonpath: state } }
```

- `style: cursor`: a value read off each answer is sent on the next request. `cursor_from` is a
  dotted path in the JSON body (`meta.cursor`), or `cursor_from_header` a response header; send it back
  in `cursor_param` (a query parameter) or `cursor_header` (a request header). An absent, null or
  empty cursor is the last page.
- `style: page`: the request sends an ascending number in `page_param`, from `first_page` (1 when
  absent, 0 for a zero-based API). The walk stops at an answer with no records, or sooner when the
  answer declares its total: `pages_from` (the path of the page count) or `total_from` (the path of the
  record count; needs `size`).
- `size_param` and `size` go together and ask for a page size; absent, the platform's default applies.
- Bounds: `max_pages` (default 100, at most 1000) and `max_records` (default 10000, at most 100000)
  bound one poll. Reaching either, a cursor that answers itself, or a page that fails faults the poll
  naming the endpoint and the page, and **nothing lands**: there is no partial fan-out. A paged poll's
  `max_records` replaces the 2048 cap of an unpaged answer.

One driver may carry several such polls on its one endpoint (an endpoint is named for its transport, so
a component holds one `https` endpoint): the UCC platform's `ucc-rooms` polls its rooms, its dashboard
and its managed components, each identifying its own records by its own key (`ucc-room-id` for the rooms
and the dashboard, `ucc-device-id` for the components), so one relationship
says which system a room id is, and another which component a device id is.

A page-number API: `paginate: { style: page, page_param: page, first_page: 1, size_param: per_page, size: 100, pages_from: meta.total_pages }`.
`paginate` rides a GET poll that declares `records`; a save refuses it anywhere else.

A record's values land on the system or component the record is **about**, never on the service that
reported it ([shared-API
collection](/concepts/collection/#shared-api-collection-one-component-many-owners)). A driver can say
how to tell what a record is about, by its serial number for example, and then Omniglass
[proposes the link for you to approve](/concepts/fleet/relationships/#when-a-driver-matches-its-records). When it
does not, or the match finds none, you say it by making a
[manages relationship](/concepts/fleet/relationships/) from the service, naming the record's key and
value (a booking service's record takes a `schedules` relationship instead, and is never matched):

```bash
omniglass relationship create --type manages \
  --upstream hq-meeting-1 --key ucc-room-id --value hq-huddle-room-1 \
  --downstream-kind system --downstream hq-huddle-room-1
```

Until you do, the record is **unmatched**: its values are kept, and no system or component shows them. List a service's unmatched
records with `omniglass component unmatched list hq-meeting-1`. Each row shows the key, the value,
how often the record was heard, the keys it carried and the relationship type that would match it. Only
someone who may update the service can list them. Once the relationship is made, its values show on what it
names, [from when the relationship starts](/concepts/fleet/relationships/#who-reported-a-value-and-what-it-is-about). Making one takes [rights on both ends](/concepts/access/identity-access/#who-decides-a-link): update on the
service and the system, or edit and command rights on both the service and the component.

Only collected keys land this way. Each value lands on the system or component itself (the empty
instance), and its source names the service and its endpoint (`hq-meeting-1/https`).

## Tables over SNMP: walk

A switch's ports or a PDU's outlets are rows of an SNMP table. An snmp poll reads one by declaring
`walk` on its request, the table's column OIDs, and every row the walk finds lands as one instance of
each emit reading a column, so a port added to the switch is collected on the next poll with no
driver edit:

```yaml
polls:
  - name: ports
    schedule: { every: 60s }
    request:
      walk: { columns: ["1.3.6.1.2.1.31.1.1.1.1", "1.3.6.1.2.1.2.2.1.8"] }   # ifName, ifOperStatus
    instance: { oid: "1.3.6.1.2.1.31.1.1.1.1" }                           # rows named by ifName
    row: port                                                             # what one row is
    emits:
      - { name: link-state, extract: { oid: "1.3.6.1.2.1.2.2.1.8" }, transform: { map: { "1": up, "2": down } } }
```

That lands `link-state` at `Gi1/0/1`, `Gi1/0/2` and so on, the endpoint in `source`. The lab's
`gantry-poe-snmp` reads a PoE switch's ports this way (#2892): its `ports` poll walks ifName,
ifOperStatus and ifHighSpeed beside the vendor's per-port PoE draw and error columns, joined by the
port's index, so every port lands as `link-state`, `link-speed`, `port-poe-power`,
`port-error-count` and `poe-state` (whether the port is set to give power, #4168) at its ifName (`ge1` to `ge48`), and the 8-, 24- and 48-port models share the one
driver. ifName is the name column because it is the one an agent keeps unique: ifDescr repeats across
vendors' ports and ifAlias is operator text. With no
`instance`, a row is named by its OID index (`10101`). The lab's `ferrite-pdu-snmp` reads a PDU's
outlets this way with no `instance`: its `outlets` poll walks the state column
(`1.3.6.1.4.1.55560.2.1.2`) and the current column (`.3`, #4168), so each outlet lands as `outlet-state`
and `outlet-current` (in amperes) at its outlet number, which is
physical, where the outlet's name is operator text and would rename the row. A walk stops at the end of each column, at its
row cap (`max_rows`, 10,000 by default and 100,000 at most) or at the poll's timeout, and says which
rows exist only when it read every column to its end: past the cap it lands the rows it read and a
fault names the cap, and a timeout is a fault naming the column. A `get` beside the `walk` reads its
scalars as a second read in the same poll. The full field list is in
[the driver spec](/developer/integration/driver-spec/).

`row` says what one row of the table is, as an operator counts them: the console names the table's
first column by it, counts its rows in it (*24 ports live, 2 missing*) and uses it in the remove
confirm and the alarm rule's field. A poll that reads a table (a walk, or records with no record_key)
must declare it, or the save is refused naming the poll; other polls may omit it, and then read as
**Instance**. It is one lowercase word of at most 20 letters (`port`, `outlet`, `channel`). For example, the lab's
`gantry-poe-snmp` declares `row: port` on its `ports` poll.

A table with no name column is named by its index, and that index can carry meaning. The lab's
`gantry-poe-snmp` also reads what is plugged into the switch (#2875): its `neighbors` poll walks
LLDP-MIB's `lldpRemTable` (`row: neighbor`; `lldp-neighbor-name`, `lldp-neighbor-chassis-id` and
`lldp-neighbor-port-id` at rows like `0.3.1`, the neighbor on local port 3), and its `forwarding` poll
walks Q-BRIDGE-MIB's `dot1qTpFdbTable` (`row: address`; `fdb-port` at rows like `1.2.0.0.0.0.1`, the
filtering database then the address's six octets). Its `ports` poll reads each port's ifIndex as
`port-index`. The other two polls each say which port a row belongs to with
[`port_of`](/developer/integration/driver-spec/#ports): a lookup key the port reports, and an
expression over the row that gives the value to match. `neighbors` declares
`port_of: { lookup: port-index, key: "parts[1]" }`, so row `0.3.1` belongs to the port whose
`port-index` is 3. `forwarding` declares `port_of: { lookup: port-index, key: "values['fdb-port']" }`,
so each address belongs to the port its `fdb-port` value names. This works when the switch names a
port in these tables by a number its `ports` poll also reports. The server reads these keys on each port to
[propose which component is connected to which port](/concepts/fleet/core-entities/#proposed-connections-discovery-proposes-an-operator-decides).
A poll that emits `lldp-neighbor-name`, `lldp-neighbor-chassis-id`, `lldp-neighbor-port-id` or
`fdb-port` must declare `port_of`: without it the server could not tell which port a row is on, so
the save (or the seed) is refused, naming the poll.

## Check, preview, and run a poll now

Three commands take the guesswork out of writing a spec, each a route an agent can call as an
[MCP tool](/reference/mcp/) too:

```sh
# Check a spec as a save would, writing nothing: every fault, each on its function
omniglass driver validate --spec "$(cat display-web.json)" | jq '.findings[] | {function, message}'

# Run its polls once through an outpost against the component, storing nothing
omniglass driver preview --outpost edge-hq --spec "$(cat display-web.json)" \
  --inputs '{"host":"10.20.4.31","login":"display-login"}' | jq '.results[] | {poll, samples, faults}'

# Once attached, run an endpoint's poll now; its samples land
omniglass endpoint poll run hq-divisible-conference-1-main-display-1/http identity
```

Validate needs only `driver:read`. A preview (`driver:preview`) answers with the samples each poll
extracted, each emit that did not locate, and an excerpt of the raw answer to write the next extractor
against, masked of the secret it used; a secret input must be one you may bind (`secret:bind`), since the preview
hands it to the target you name. Give the secret's id, or its name when you can use only one secret of that name. A preview runs a poll that is its own request (http, https, snmp, a
tcp line); a poll riding a held session (telnet, ssh, a websocket, a tls line, a login session) is
attached first and run now (`endpoint:run`), which lands its samples and is refused, with the reason,
while the endpoint is gated. A preview aimed at a device already attached takes its turn with that
endpoint's own work, never sending beside it, and is refused the same way (409, naming the reason)
while the endpoint is gated; an outpost too busy to queue another answers 429, so retry in a moment.
Both are operator grants, audited
([collection](/concepts/collection/#on-demand-validate-preview-and-run-a-poll-now)).
