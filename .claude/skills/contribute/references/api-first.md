---
title: API first
description: The Go API is the single integration contract; the SPA, CLI, and YAML tooling are generated clients of it.
---

The Go HTTP API is the **single integration contract**. The SPA, the CLI, the outpost
worklist, and the YAML authoring tooling are all **generated clients** of it. Nothing but
the API talks to the database, and the API is described by one machine-readable spec that
cannot drift from the implementation.

## The source of truth is the Go API

Request/response types are Go structs (Huma). The OpenAPI 3.1 document is *generated* from
them, server-less, and committed. Everything downstream is generated from that document.
This is the rule: **you change a Go route or shape, you regenerate, you commit the derived
artifacts.** Which method a route takes follows one vocabulary, with removal declared soft, hard or
purge at registration ([ADR-2916](https://docs.omniglass.hyperscaleav.com/architecture/decisions/#adr-2916-one-removal-vocabulary-delete-soft-or-hard-undelete-and-purge-declared-on-every-route)). The `gen-drift` workflow (`.github/workflows/gen-drift.yml`) enforces it in CI,
failing the PR on any diff in the committed generated artifacts.

## The generation pipeline

| Generator | Input | Output | Consumer |
|---|---|---|---|
| `cmd/openapigen` | Huma Go structs | `api/openapi.json` (+ `.yaml`) | everything below |
| `cd web && pnpm run gen:api` | `openapi.json` | `web/src/api/api.gen.ts` (orval) and `web/src/api/paths.gen.ts` (its route index) | the typed SPA client in `web/src/api/client.ts` |
| `cmd/cligen` | `openapi.json` | `internal/cli/api_gen.go` (cobra) | the CLI, patched via `api_hooks.go` |
| `cmd/mcpgen` | `openapi.json` (the operations stamped `x-omniglass-mcp` in Go) | `internal/mcp/catalog_gen.go` and the [MCP tools reference](https://docs.omniglass.hyperscaleav.com/reference/mcp/) | the [MCP server](https://docs.omniglass.hyperscaleav.com/architecture/api/#also-an-mcp-surface) at `/mcp` and `omniglass mcp` |
| `cmd/docsgen` | the live cobra tree | `docs/src/content/docs/reference/cli/` (an index and one page per command group) | the published CLI reference |
| `cmd/erdgen` | the embedded migrations, applied to a throwaway Postgres and introspected | the D2 region of `docs/src/content/docs/architecture/data-model.md` and the schema facts `docs/src/generated/schema.json` | the published ERD and every docs storage table |
| `cmd/seedgen` | the twelve embedded seed YAMLs, parsed in-process (no database) | `docs/src/generated/seed.json`, roles carrying effective permissions | the docs' shipped-set claims |
| `cmd/configgen` | the declarative env registry in `internal/config` | `docs/src/generated/config.json` | the deployment guides' env tables |
| `gen-proto` | `proto/og/v1/*.proto` | committed `*.pb.go` | the NATS `TelemetryBatch` telemetry message |

One more stage is planned but has **no generator yet**: a JSONSchema for YAML editor validation.
It lands with its consuming slice.

One command runs them all (`make gen`); two focused targets regenerate a subset
(`make gen-proto` for the protobuf wire, `make gen-web` for the spec plus the typed SPA
client). The committed `*.pb.go` lets a contributor build without protoc or a running
server.

### After main moves

Two derived files are held to a merge-friendly layout by tests: one entry per line, map keys
sorted, list entries in their source order. For those two, hunks that touch different entries merge
on their own:

- `docs/src/generated/seed.json`: `cmd/seedgen`'s tests hold the layout, and
  `internal/seed`'s merge test adds two property types at different points in one YAML, regenerates
  each branch, and requires git's line merge of the two `seed.json` files to come back clean and
  equal to a fresh render.
- `api/openapi.json`: `cmd/openapigen`'s canonical-layout test holds the same shape.

The other generators' outputs carry no such layout test, so a merge of two branches that both
regenerated them may conflict even when the sources did not. What every generator is held to is the
weaker property, determinism. `gen-drift` runs `make gen` on every PR and diffs its outputs against
the committed ones, a second run held byte-identical to the author's first (the two
`web/src/lib/*.gen.ts` files it does not diff are held the same way by `make test`). Locally,
`make gen-twice` runs `make gen` twice and fails if the second run moves a byte of the tree.

When main has moved under your branch:

1. Rebase or merge `origin/main`.
2. Resolve conflicts in the **sources** only (a seed YAML, a Go struct). A derived file's conflict
   markers do not need reading: skip them.
3. Run `make gen`. It overwrites every derived file from the merged sources, so a conflict left in
   one (resolved any way, or not at all) is replaced.
4. Commit the result.

A merge that comes back clean can still leave a derived file stale (your row and theirs both merged,
but a count or a summary the generator computes moved), which is what `gen-drift` catches; step 3
fixes it the same way. The conflicts that remain are real: two PRs adding a row at the very same
spot of one list conflict in the YAML and the derived file alike: resolve the YAML by hand and let
the regeneration settle the derived file.

`sim/simfleet/plan.go` and `sim/component/coverage.go` are not derived: no generator
writes them, so they are edited and merged like any source (the simulation page's coverage table is
rendered from the second).

## A name is the address, a uuid is identity

**Every response carries both forms of a reference: the name an operator types and the id it
resolves to.** `{"parent": "rack", "parent_id": "0198f..."}`. The name is what a body round-trips;
the id is the stable handle that survives a rename.

**One name rule is enforced on every table declared to bear a name.** A name is the identifier an
operator types and an address carries (the `rm215a` in `boi.17c.rm215a`): one kebab token
on `^[a-z0-9][a-z0-9-]*$`, a 100 character ceiling, the uuid shape refused. One validator enforces
it, `storage.ValidateName(table, name)`, which reads the table's declared identity shape to settle
whether that table bears an operator-typed name at all rather than trusting whoever wrote the call
site. The rule lives in the contract, not just below
it: the create body carries `pattern` and `maxLength`, so the generated OpenAPI, the typed client,
the CLI, and the YAML JSONSchema all enforce it, and the Storage Gateway enforces it again for
callers that never touch a route.

**Every exception is named, in code.** `internal/storage/identity_shape.go` declares one of four
identity shapes for every table: key-bearing (an operator types its name), keyspace (an operator
types its name there too, on that same rule), a human identifier that is not a name, and id-only.
The last two carry a written reason, and the guard refuses an exception without one.

Which table is which is **not written down here**, because a hand-copied list is the drift class the
generate-first rule exists for. `identity_shape_test.go` checks the declaration against the generated
schema, so a new table is a failing test until somebody classifies it, and `cmd/identitygen` renders
it into [core entities](https://docs.omniglass.hyperscaleav.com/architecture/core-entities/). An earlier version of that guard only inspected
tables carrying a `name` column, which made it blind to 28 of the 51: absence of a `name` is not
evidence of absence of an identifier, and a username and a content hash both escaped.

There used to be a second rule beside that one, the **keyspace** rule, since retired: a dot-joined
path of kebab segments on a 128 character ceiling (`icmp.rtt-avg`), with the validator selecting
between the two from the table's declared shape. The two collapsed into one (#586). `icmp.rtt-avg` is now
`icmp-rtt-avg`, a name is a single token on every table that carries one, and with no path left to
parse there is one ceiling and nothing to select between.

The exclusions are load-bearing rather than tidy. Barring `.` is the single-token rule itself: a
name occupies exactly one position and can never split into two. Barring `*` and `>` keeps a name
from reading as a NATS subject pattern. Barring `$` is what lets an address use sigil accessors
without reserving any word, so a location may still legitimately take the name `sys`.

The test is a **round trip**: a response body can be fed back to the write that produced it
(create a component with `{"parent": "rack"}`, read it back as `{"parent": "rack"}`). When that
fails, every client has to fetch a second collection and join by uuid to render one label, each
slightly differently.

One exception, narrow: **an entity addressed by id**, because nobody names it (a stored property
value, an audit row, a grant). A name that is unique only inside something else is not an exception
to addressing: it is addressed by that something and its name, `<component>/<endpoint name>` for an
endpoint named after its transport, `<owner>/<name>` for a secret or a variable
([ADR-1133](https://docs.omniglass.hyperscaleav.com/architecture/decisions/#adr-1133-every-operator-resource-answers-to-its-name-and-an-endpoint-is-its-component-and-its-name)). A **catalog**
used to be a second exception, a slug-keyed catalog whose id *was* its
name (`product_id: "kestrel-vroom"`); that is gone. Every catalog now has a uuid primary key and
a renameable `name` ([ADR-0062](https://docs.omniglass.hyperscaleav.com/architecture/decisions/#adr-0062-a-registry-takes-a-uuid-primary-key-and-a-renameable-handle)),
so it obeys the rule like any fleet entity.

**Every foreign key stores the target's primary key**, a uuid, with no exception: a rename then
has nothing to rewrite, because nothing points at the friendly name. A `_id` column holding a
name, kept alive by `on update cascade`, is the shape this rule exists to prevent; that machinery
is now retired everywhere, including the last place it lived, the catalogs.

**A path or a join field accepts either form.** `GET /components/{ref}` and a body's
`{"parent": "..."}` both take a uuid or a name; the uuid is tried first, so an id never
collides with a name. That holds on every operator resource, not just the tree entities: a route
that takes a uuid takes the name too, and the docs and demos type the name
([API](https://docs.omniglass.hyperscaleav.com/architecture/api/#every-operator-resource-answers-to-its-name)). `TestDocsCarryNoHardCodedUUIDs`
(`internal/docslint`) enforces it on every page, excusing only an id field a response returns and the
generated reference, and `TestDemoScriptsCarryNoHardCodedUUIDs` on every committed
[demo](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/ship-slice/references/demos.md), where no uuid is excused at all.

`TestReferencesCarryBothForms` enforces this over the generated OpenAPI in both directions, so a body
cannot silently reintroduce a uuid-only reference (a `*_id` with no name) nor a name-only catalog
reference. Its exempt list is the whole of the remaining exception (the nameless entities and a
still-slug-keyed taxonomy), and adding to it is a decision: if the target has a name, carry the
name.

## Conventions (AIP-style)

These are the conventions a route follows while you write it; the complete [API
contract](https://docs.omniglass.hyperscaleav.com/architecture/api/) (the error envelope, idempotency, long-running operations,
versioning, and the authorization status mapping) is the architecture of record.

Every operation lives under `/api/v1/*`. The path shape is derivable, not special-cased:

- **Plural collections**, standard CRUD by primary key: `POST` creates (409 on PK
  collision), `GET` reads, `PATCH` updates by PK (AIP-134, partial) but never the `name`,
  `DELETE` removes. No upsert/register shortcuts.
- **`:verb` (not `/verb`) for non-CRUD custom methods**: `/components/{name}:rename`,
  `/components/{name}/commands:issue`, `/auth/me:changePassword`,
  `/auth/me/sessions/{id}:revoke`, `/outposts:claim`, `/users/{id}:disable`.
- **A rename is a custom method, not a field write.** Every renameable collection carries a
  `:rename`, gated `<resource>:rename` and not `<resource>:update`, because moving a name breaks the
  bookmarks, runbooks, and integration config held outside the platform while nothing inside it
  breaks (every reference stores the uuid). That is why `name` is absent from the `PATCH` body of a
  component, a system, a location, and a user group
  ([ADR-0076](https://docs.omniglass.hyperscaleav.com/architecture/decisions/)).
- **Singular kind sub-segments**: `/rules/calc`, `/property-types`,
  `/location-types`, `/types/event`.
- **A derived CLI name must be unique.** The CLI command path is derived from the route
  ([ADR-0059](https://docs.omniglass.hyperscaleav.com/architecture/decisions/)), and when two operations derive one path (an item
  `:test` and a collection `:test` on one resource both give `<resource> test`) `make gen`
  fails naming both operations and the path; give one a distinct custom verb.
- **official / private namespace** on every catalog and rule family (below).
- **Names on the wire: verbs lowerCamelCase, everything else snake_case.** A custom method's
  verb in the URL is lowerCamelCase (`:checkName`, `:renderLabel`, `:rename`, `:changePassword`,
  AIP-136); every query parameter and body field is snake_case (`page_token`,
  `next_page_token`, `validate_only`, `update_mask`, `expected_name`, `include_cleared`). A new
  parameter takes the snake_case spelling, never a camelCase one. The one exception is
  a field in a shape a protocol owns, such as the AG-UI run input an assistant conversation reads
  (`threadId`, `runId`, `forwardedProps`).
- **List conventions** (AIP-132 target): `filter` / `order_by` / `page_size` + `page_token`
  (cursor, never offset) / `fields`. The `filter` runs through the one
  [expression engine](https://docs.omniglass.hyperscaleav.com/architecture/expressions/) (Expr, one dialect, not pluggable), the same
  language across rule scopes, dynamic groups, and list filters. Served today: `page_token`
  with `next_page_token` on the lists that page (alarms, components) and `limit` on the
  bounded ones; the rest of the set is the target, tracked in [the API page](https://docs.omniglass.hyperscaleav.com/architecture/api/).

The API is **self-describing**: the running server serves `GET /api/v1/openapi.json`,
`/openapi.yaml`, and a human reference page.

## The read side is views (backend-for-frontend)

Writes go through resource CRUD (each emitting an `audit_log` row in the same transaction).

Reads no typed route was written for go through the [views binding](https://docs.omniglass.hyperscaleav.com/architecture/views/) at
`POST /views:run`, which answers a binding's typed series or rows so one widget serves every view of
a primitive. It executes through the **scoped Storage Gateway**, the safety boundary that lets the
read side be a public BFF without handing operators raw SQL. Named, saved views are not built
([#2051](https://github.com/hyperscaleav/omniglass/issues/2051)).

## The per-route gate

Every typed route carries a per-route coverage test (an `openapi_coverage_test.go`-style
gate) and the CLI-covers-every-route test, so the generated clients never fall behind the
API. After any route change: `make gen`, add the per-route test, keep the coverage tests
green.
