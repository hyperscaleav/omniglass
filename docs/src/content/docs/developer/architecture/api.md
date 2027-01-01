---
title: API design
description: "How the API is built: Huma operations that generate the OpenAPI document and every client, AIP-style resources and :verb methods, one error shape, and a permission stamped on every route."
sidebar:
  order: 308
---

The API is the one way into Omniglass. The console, the CLI, the [MCP server](#also-an-mcp-surface),
scripts and integrations all call the same HTTP operations under `/api/v1`, and those operations are
the only caller of the [Storage Gateway](/developer/architecture/storage/). Outposts are the one exception: past
their first claim they speak the NATS contract instead ([below](#the-outpost-path-is-the-nats-contract)).

Every route, its parameters and its body are in the [API reference](/reference/api/), rendered from
the OpenAPI document, so this page carries none of them. It is the conventions every route follows.

## One source, generated outward

An operation is a Go struct registered with [Huma](https://huma.rocks/) on a chi router
(`internal/api`). `make gen` dumps the OpenAPI 3.1 document from those registrations
(`api/openapi.json` and `api/openapi.yaml`) and generates everything else from it: the typed console
client (`web/src/api/api.gen.ts`), the cobra CLI (`internal/cli`), the MCP tool catalog
(`internal/mcp`), and the reference pages. The live server and the spec dump register through the one
function, so the routed surface and the document cannot disagree, and CI fails a PR whose generated
files are stale. The doctrine and the generator table are [API first](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/api-first.md).

A running server also serves its own document at `/api/v1/openapi.json` and `/api/v1/openapi.yaml`,
so a client can discover the contract of the version it is talking to.

## Shape: resources and `:verb` methods

Paths are derivable, not special-cased:

- **A resource is one plural kebab-case noun**, and nesting means ownership: `/components/{name}/alarms`
  are a component's alarms. Each catalog is its own collection (`/metric-types`, `/event-types`).
- **Standard methods** are `POST` to create, `GET` to read, `PATCH` to update part of a row, `DELETE`
  to remove. There is no upsert.
- **Removal has one verb per kind.**
  `DELETE` is soft where the row is kept (an alarm clear, an instance end, a relationship's end, a
  property clear's tombstone, a user's archive) and hard where it is not; `:undelete` brings a soft-deleted resource
  back; `:purge` removes one permanently, and exists only beside a soft `DELETE`. A custom verb never
  does a standard method's job. Every route declares its kind where it is registered, so the spec
  carries it as `x-removal` (`soft`, `hard` or `purge`) and the
  [API reference](/reference/api/) says it on each operation; a guard test fails a `DELETE` that
  declares neither, and any other spelling of a permanent removal. A replaced route stays as a
  working alias marked `deprecated`, naming its replacement in `x-replaced-by`.
- **Anything else is a custom method with a colon**, `:verb` rather than `/verb`:
  `/components/{name}/commands:issue`, `/secrets/{secret}:reveal`, `/outposts:claim`. On a member it
  acts on that row; on the collection (`/systems:checkName`, `/components:batchCreate`) it acts on the
  set.
- **The verb is the permission.** `:issue` is gated by `command:issue`, so a route and its
  [authorization](/concepts/access/identity-access/) share one vocabulary.
- **A rename and a move are their own verbs**, never `PATCH` fields. `:rename` breaks every reference
  someone stored outside Omniglass, and `:move` changes what scope a row falls under, so each is an act
  a grant can withhold on its own
  ([ADR-0088](/developer/architecture/decisions/adr-0088/)). Every write that changes where a row sits
  also asks one rule, in the storage layer: the caller must already hold every right the move would
  give them ([what a move needs](/concepts/access/identity-access/#what-a-move-needs)).
  A component's, system's, location's or user group's `:rename` takes `validate_only`, as the batch
  creates do: it runs every check the rename runs and writes nothing, so a form checks a typed name in
  the rename's own permission and scopes. The collection's `:checkName` serves a create form only.
- **`/auth/me` is the self-service family**: it resolves its target from the session, never a path
  id, so it needs no permission beyond being signed in. Its admin counterparts on `/users/{id}` do.

### Every operator resource answers to its name

A row with a name carries two handles: a uuid `id`, which every foreign key stores, and a renameable
`name`, which an operator reads and types. A create takes the name, the database mints the uuid, and
every write returns it, so a client that must never drift stores the uuid
([ADR-0076](/developer/architecture/decisions/adr-0076/)).

Wherever a uuid is accepted, so is the name:

| Resource | Accepts beside the uuid | Example |
|---|---|---|
| location, system, component | a bare name, or a dotted address | `boi.17c.415a.$comp.display-1` |
| endpoint | `<component>/<endpoint name>` | `boi.17c.415a.$comp.display-1/https` |
| secret, variable | a bare name, or `<owner>/<name>` (`$platform` for the install) | `$platform/demo-panel-login` |
| file | its filename | `codec-firmware-2.1.4.txt` |
| user group | its name | `night-shift` |
| user | a username or a machine user's name | `alice` |

The slash in an endpoint, secret or variable reference is one path segment, so a URL percent-encodes
it; the generated CLI does that for you. A dotted address is a positional lookup resolved by structure.

**Scope decides before ambiguity does.** A name is matched only against the rows the caller may read,
so a row out of scope never makes an in-scope name ambiguous, and an absent row and a hidden one give
the same 404. A name more than one visible row answers to is a 409 that lists each candidate in a
spelling that does resolve. Resolution runs inside the request's transaction and yields the uuid; the
permission check and the audit row then run on that row exactly as for a uuid.

Rows without a name stay uuid-only: an alarm, an audit row, a grant, a session or token, and a task
(whose id is its content hash).

### A catalog key is a namespace and a key

Every catalog route that names a row (metric, property, event and command types, component, system
and location types, severity levels, notification types, event, action and calc rules, vendors,
products, drivers, standards, dashboards and schedules; secret types and roles are listed whole and have no item route)
addresses it as exactly two path segments, `/<collection>/{namespace}/{key}`: `builtin` for
the platform's shipped rows, `local` for the operator's. So `GET /metric-types/{namespace}/{name}`
answers `builtin/rtt` and `local/rtt` each with its own row, even where the operator's `rtt` shadows the
shipped one, and a child route reads each key in its own namespace:
`PUT /products/{namespace}/{id}/metrics/{metric_namespace}/{metric}` binds `builtin/room-temperature` to
`local/panel`. The shape is fixed at two segments so a key never collides with a child collection and
nothing is escaped; a custom method keeps its verb, `POST /calc-rules/{namespace}/{name}:rename`.

The key segment takes a name or a uuid. A uuid answers only under its row's namespace: the same uuid
under another namespace is a 404, like a name that namespace does not hold. The edge resolves each
pair once, after the permission check, so a caller without the read learns nothing of which keys
exist. Each catalog body carries `namespace` beside `name`. A create lands in `local` when it names
none; naming `builtin` is a 422, since only the boot seed writes the platform's rows. The CLI takes
`ns/key` or a bare name, which it resolves along the search path (`local`, then `builtin`) before the call:

```sh
omniglass metric-type get builtin/icmp-rtt-avg
omniglass metric-type get pump-speed            # local/pump-speed, else builtin/pump-speed
omniglass product metric delete local/panel room-temperature
```

:::caution[A breaking change to released routes (#1434)]
Before this, a catalog row was addressed by its key alone, one segment after the collection, and that route is
gone: a client still on it gets a 404 or a 405. No production install exists yet, so the move is a
hard cut rather than a deprecation period with an alias (see
[Versioning and evolution](#versioning-and-evolution)); the release notes carry it as a
`BREAKING CHANGE`. To migrate, put the row's namespace before its key: a shipped row is `builtin/<name>`,
a row you created is `local/<name>`, and every list and read body now carries `namespace` to tell you
which.
:::

## Lists: filter, order, page

Every list runs through the scoped gateway, so it never returns a row outside the caller's visible
set, and any count is over visible rows only. Lists take their own typed filters (a severity, a
location subtree, `include_cleared`). Those that can grow without bound page: `GET /alarms` with an
opaque `page_token` and `next_page_token`, and `GET /audit-log` backward with `before` and `limit`, and `GET /components` by `limit` with the same opaque `page_token` and `next_page_token`.

## Writes: the update mask

A `PATCH` writes the fields its body populated and leaves the rest alone. To clear a field that has no
empty value of its own (an integer, a list, a nullable object), the body names it in `update_mask`,
AIP-134 exactly:

- **No mask**: the implied mask, the fields the body populated.
- **A mask**: exactly the named fields change, so one the body leaves empty is cleared.
- **`["*"]`**: full replacement, every patchable field written.
- **A field the route does not patch**: a 422 naming it, never a silent no-op.

The mask rides in the body, top-level names only, resolved by one primitive (`internal/updatemask`).
A nullable string keeps the older three-state convention instead: omitted leaves it, `""` clears it, a
value sets it. A nullable object always clears through the mask, since `{}` is a value and a decoded
`null` looks like an omitted key
([ADR-0106](/developer/architecture/decisions/adr-0106/)).

The console saves an edit with the fields the person changed, so a page that was opened earlier does
not write back what someone else has changed since. Two routes help it do that:

- A contract line (a property or metric on a product, standard or location type) has a `PUT` that
  writes the whole line, and a `PATCH` that changes part of it. The `PATCH` never declares a line, so
  one withdrawn meanwhile is a 404.
- A slot's `PATCH` declares the slot when it is not there. Send `allow_missing: false` to only revise,
  so a slot withdrawn meanwhile is a 404.

Two people changing the same field still write one over the other.

## Errors: one problem+json shape

Every error is RFC 9457 `application/problem+json` in Huma's stock shape: `title`, `status`, `detail`,
and for validation an `errors` array of `{location, message, value}`
([ADR-0068](/developer/architecture/decisions/adr-0068/)).

| Status | Meaning |
|---|---|
| 400 | a malformed request |
| 401 | not signed in |
| 403 | the caller lacks the permission, or can read the target but may not do this to it |
| 404 | not found, including out of the caller's read scope |
| 409 | a conflict: a name already taken in its bucket, an ambiguous name, a stale or racing write |
| 422 | well-formed but invalid, naming the field or the rule |
| 429 | too many at once (open watches, waiting commands) |
| 503 | a dependency is not there to take it (a push that no landing committed, no assistant model) |

The 403 and 404 split by where the target sits in the caller's
[scope](/concepts/access/identity-access/): a target the caller cannot read is a 404, so the API never
confirms a row exists outside what the caller can see; a target it can read but not act on is a 403,
which leaks nothing it could not already read. A create, a draft or a move splits on the parent it
names the same way, so a parent outside read is the 404 of a parent that does not exist, and the
403s it can earn name their cause: a parent it can read but not place a row under, and a root create
no grant admits ([the three-way split](/concepts/access/identity-access/#the-three-way-status-split)).

**A zero byte in text** is a 422 naming the field, because the database cannot store it. One check
covers every route that takes a JSON body. A file's bytes may hold anything, since they travel
base64-encoded. Device readings are kept instead: a `POST /telemetry:push` or a webhook
post lands with each zero byte replaced.

**A very large whole number** is a 422 naming the field, wherever a field takes any value: a
variable or property value, a contract default, a schema or a settings patch. Such a field is read as
a 64-bit float, and so are the rules and the console that read it later, so a whole number outside
-9007199254740991 to 9007199254740991 would be stored as a different one. One that would be stored digit for digit is taken: `100000000000000000000` is what
the server writes back for `1e20`, so a client can send it again. The check runs before the
body is read, against the type it is read into, so a typed field (an integer, or a body field kept as
raw JSON) is not touched, and neither is a number written with a point or an exponent. A driver input
is stored as text, so a large number there keeps its digits.

A telemetry push is never refused for one. A component sends it on its own, and refusing the batch
would lose every other reading in it. A large whole number in a property value or an event payload
is stored as sent. Rules and the console still read it as a float.

## Every route is stamped and scoped

Each operation declares its permission at registration, and the stamp lands in the document as
`x-omniglass-permission`. A route whose write lands on the install-wide tier carries a second,
`x-omniglass-platform-permission`, which counts only from a grant over the whole install; one whose
second check depends on the body (a component create that names a system also writes a membership) carries
`x-omniglass-conditional-permission` ([ADR-0107](/developer/architecture/decisions/adr-0107/)).
A stamp that changes a [shared list](/concepts/access/identity-access/#a-shared-list-belongs-to-every-location)
(`vendor:update`) counts only from a grant over everything as well. The route gate checks this from the
permission itself, so a new catalog's routes are held to it with nothing to add.
So the document is a machine-readable map of the authorization contract, and the set of stamps is the
[permission universe](/concepts/access/identity-access/#the-permission-universe-published-per-route) the
Roles page shows.

Every query carries the caller's scope, injected by the gateway, and every write records its
[audit](/concepts/access/audit/) row in the same transaction as the change. Both are
[identity and access](/concepts/access/identity-access/) invariants, not conventions a handler opts into.

## Long-running work: the command is the handle

Issuing a command to a device does not hold the request open for the device. `:issue` answers the
command row at once, its `phase` saying where it stands (queued, delivered, awaiting a reply or an
observation, then settled, failed, timed out or sent, not confirmed), and `GET /components/{name}/commands/{id}` follows
it. A caller that would rather wait passes `wait` and a `wait_timeout` of at most 120 seconds, and is
answered with the row as it stands when it settles or the wait runs out
([commands](/concepts/telemetry/commands/)).

## Reads shaped for a surface

A typed `GET` answers "what is this row". A few reads answer "what does this screen need" instead,
where composing the row reads in the browser would be the wrong shape: `GET /views/fleet` (every
location, system and a dot per component, for Explore), `GET /views/platform` (for Platform health),
and `GET /search` (the command palette). Each is read-only, resolves its own scope per tier, and serves
the values the platform already recorded, so two surfaces cannot disagree about one system. Where the
caller may not read a row's location, the fleet view names every location above the row in `above`, by
name and label alone ([ADR-3888](/developer/architecture/decisions/adr-3888/)). A component, an alarm and an
outpost carry the same list. One gateway method, `LocationPaths`, answers it for a whole page of rows in one
walk up the tree and one scope check, and an id the caller may not read never leaves the gateway. A component
with no location of its own is given where the nearest one above it with one is, and says
`location_inherited`. A system is given only its own location
([ADR-4569](/developer/architecture/decisions/adr-4569/)). The answer never says which one that was.

Capacity has two routes beside them. `GET /platform/capacity` is the live read: each measured queue's
actual utilization from the latest window of the `queue-*` platform metrics, its forecast from the
deployment's current volumes and the generated unit-cost table, the headroom, the bottleneck and the
ceiling (withheld below the 10 percent utilization floor, with the calibrated reference labelled), and
the queues it does not measure and the figures not yet calibrated listed by name. The evaluations a
second figure is what the pipeline runs, labelled by where its rate came from (measured on this install, projected from this install's rate per system for a sizing of another fleet,
or the bench's per system), and `systems_per_server` says how many systems one server holds. `POST /platform/capacity:size` sizes a deployment: volumes in the
body, the same shape back, nothing read from the database and nothing written. Both are gated by
`platform:read` at the fleet-wide scope, as Platform health is, since the figures describe the whole
deployment.

The writes that add load check the same model before they run: `POST /systems`, `POST /systems:batchCreate`
and `POST /outposts/{outpost}/simulation/systems` (each system added, with the driver each of its slots'
components is attached to), `PATCH /systems/{name}` when it
binds a standard whose calc rules the system does not already run, `POST /endpoints` when it attaches a
driver, and `PATCH /products/{namespace}/{id}` when it sets a driver (every component of the product
gains the polls). The check is a read after the route's permission gate and after a dry run of the write
(`storage.WithDryRun`: the write's own steps, its scope checks included, then rolled back), so a write the
caller may not make is refused for that before any capacity figure is read (#3433). It is never a
reason for the write to fail on its own: if a queue the write loads reaches its scale threshold (the queue's
`scale_at`: its measured target, or with none 80 percent of its forecast utilization, 60 for the rule
evaluation pipeline), the write lands and its response carries `capacity_warnings`, each entry a `queue` with its
`utilization_before` and `utilization_after`, with `lower_bound` when a table poll's rows are not yet known. Only the instance setting `capacity.plan_limit` refuses, with
a `409` problem of type `.../problems/plan-limit-exceeded` whose body adds `limit` (`max_utilization` or
`max_systems`), the `queue`, the `ceiling` and what the write would have brought it to (`projected`); the
setting is empty by default, so a stock install never refuses. The figures (`utilization_before`,
`utilization_after`, `lower_bound`, `ceiling`, `projected`) are about the whole install, so they are given
only to a caller with a fleet-wide `platform:read`, the gate of `GET /platform/capacity`; anyone else gets
each queue named alone and a refusal whose detail says the deployment is at its plan limit. A queue the unit-cost table does not price
yet neither warns nor counts against a limit. See
[the plan limit](/admin-guide/values/settings/#the-plan-limit).

A read nobody could write a route for in advance (a dashboard widget pointed at anything, an agent's
question) goes through a [view binding](/developer/architecture/views/) instead: `POST /views:run` for history
and `GET /views:watch` for the live tail, the scoped reads of the sample store, beside one more:
`GET /views/windowed-value`, one key on one owner this period against the last
([a value, period over period](/developer/architecture/views/#a-value-period-over-period)).

The writes of a [dashboard](/developer/architecture/dashboards/), a document people also keep in
files, take YAML as well as JSON (`Content-Type: application/yaml`): it is turned into JSON
before it is checked, so a refusal names the same field either way, and the answer is JSON.

The same stream is how the console stays current without polling
([ADR-2731](/developer/architecture/decisions/adr-2731/)):
beside its bindings a watch names `topics` (`system:<ref>`, `component:<ref>`), and a `changed` event
says a write moved one. A notice is an invalidation, not the data: the client refetches the route it
already reads, so authorization, redaction and the answer's shape stay on that route. Each topic
resolves in the caller's scope when the stream opens. One that does not resolve (deleted, its name
now ambiguous, or out of scope, all the same answer) is dropped and named in a `gone` event, and the
stream stays open for the rest; a stream names a topic at most once each 250 ms. A property value that is checked
again and has not changed moves no topic, so a watch that shows ages also names the topic in `observed`,
and an `observed` event says to read again, at most once each 30 seconds
([ADR-4433](/developer/architecture/decisions/adr-4433/)).

Every Server-Sent Events route keeps the same hygiene: it sends `X-Accel-Buffering: no` so a proxy
does not hold its events, and sets a 10 second write deadline before each send, so a client that stops
reading ends its stream rather than holding a goroutine. A resumable stream (the watch) also sends
`retry:` and, when the server shuts down, ends with a final `mark` carrying its position.

## Health, and why

A health read serves its reasons beside its value. `GET /systems/{name}/health` answers the system's
health with every slot it needs, the members down in each and the alarms on them; a location's names
each system beneath it; each carries the recorded transitions in its range. The value is computed from
the rows served beside it and no read writes anything, so a report can never disagree with its own
evidence. Raising or clearing an alarm recomputes health in the same transaction as the write
([health](/concepts/health-and-alarms/health/),
[ADR-0050](/developer/architecture/decisions/adr-0050/)).

## Versioning and evolution

The path carries the major version. Within `/api/v1` change is additive only: a new field, a new
optional parameter, a new resource, never a removal or a change of meaning. A change to a released
route that cannot be additive is a breaking change, called out in its release notes.

## Also an MCP surface

The same document generates the MCP server, one more client over the same routes.
An operation becomes a tool when its registration carries the `x-omniglass-mcp` stamp; `cmd/mcpgen`
turns every stamped operation into one, listed in the [MCP tools reference](/reference/mcp/). It is a
chosen catalog, not one tool per route, and never a hand-kept list.

The server is at `/mcp` over streamable HTTP, and over stdio through `omniglass mcp`. It admits only a
bearer token the API accepts and dispatches every tool call back through the router with it, so a
call takes the route's permission, scope and audit exactly as a direct call does, its audit row marked
with the `mcp` channel. Each tool carries the hints its method and gate imply (read-only, destructive,
idempotent) so a client can hold a write for its person's confirmation, and its agent class, which an
install's [agent policy](/developer/integration/agents/#what-an-agent-may-do) may refuse outright.

The catalog is **credential-blind**
([ADR-2025](/developer/architecture/decisions/adr-2025/)):
an operation whose request or answer carries a credential in plaintext is stamped
`x-omniglass-plaintext`, and the generator never makes a tool of it. Beside the tools the server serves
embedded **skills** as MCP prompts, workflows such as triaging an alarm, listed in the
[MCP skills reference](/reference/mcp/skills/)
([ADR-2026](/developer/architecture/decisions/adr-2026/)). How
an agent signs in and what it may do: [connect an agent](/developer/integration/agents/) and [AI](/developer/architecture/ai/).

An agent reaches the view binding through its generated tool, `run-views`, beside the per-resource list tools; there is no dedicated fleet query tool.

## The outpost path is the NATS contract

An outpost calls the API once, to claim its enrollment (`POST /outposts:claim`), and is answered with
where to reach the bus and the certificate authority to check it by. Neither side sends a secret, since the
call may be plain HTTP. Everything after that, its certificate, telemetry up and commands down, rides NATS subjects (core
request and reply, no JetStream), typed and versioned like this document: see [messaging](/developer/architecture/messaging/) and
[outposts](/concepts/collection/outposts/).

## Limits today

- **No generic list parameters.** Lists take their own typed filters and only a few page (alarms, the audit log, components). There is no common `filter`, `order_by` or `page_size`, and no `fields` read mask. Tracked in [#522](https://github.com/hyperscaleav/omniglass/issues/522) and [#1011](https://github.com/hyperscaleav/omniglass/issues/1011).
- **No idempotency or optimistic concurrency.** A `POST` has no `Idempotency-Key`, so a retry can repeat the act, and a conditional update carries no version, so concurrent writers last-write-win. A long operation returns a handle only where it is a command. Tracked in [#522](https://github.com/hyperscaleav/omniglass/issues/522).
- **No fleet query tool.** An agent reads the view binding through its generated `run-views` tool and the per-resource list tools, with no dedicated fleet query tool or analytics skill over the binding. Tracked in [#2050](https://github.com/hyperscaleav/omniglass/issues/2050).
