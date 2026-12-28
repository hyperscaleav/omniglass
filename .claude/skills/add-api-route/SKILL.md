---
name: add-api-route
description: "Use when adding or changing a Huma API operation (a route, a custom :verb method, or its request/response shape): choosing the method (the removal vocabulary: DELETE soft or hard, :undelete, :purge, declared on every route), the registration and gated(...) permission stamp, the Storage Gateway patterns (scoped-CRUD primitive, all-scope directory, in-transaction audit row), the ADR-0062 name-vs-uuid addressing, the doc-tag pipeline, and the make gen ripple. The middle of the vertical slice, between /storage-schema-change and the UI skills."
---

# Add or change an API route

The API is the source of truth (doctrine 1): the Go operation is written first and
everything else (OpenAPI, CLI, SPA client, CLI reference) is generated from it. Trust the
code paths named here over architecture prose; api.md carries known drift.

## Registration and the permission stamp

- A resource's routes live in `internal/api/<resource>.go` and register with
  `huma.Register(api, a.gated(huma.Operation{...}, "<resource>", "<action>"))`.
- Paths are AIP-style: `/components`, `/components/{name}`, and custom methods as
  `:verb` suffixes (real examples: `/tags/{name}:values`, `/tags/{name}:setPlatform`,
  `.../{name}:listTags` in `internal/api/tags.go`).
- `gated(...)` (`internal/api/auth.go`) is the only door: it joins the tokens into
  the permission, records it in the permission registry, stamps
  `x-omniglass-permission` on the operation, and prepends the `authn` and `require`
  middlewares. A write that lands at the platform tier adds `platformGated(...)` for its
  second permission.
- A permission that changes the whole install, `platform:<action>` or a shared list's own
  (`vendor:update`, `rule:create`), counts only from a grant over everything. `allows` in
  `internal/api/auth.go` decides it for every gate, from the permission alone (ADR-4229). A new
  catalog is covered once its collection is in `catalogCollections` (`internal/api/catalog_key.go`);
  one with no `{namespace}/{name}` address goes in `sharedLists` (`internal/api/shared_lists.go`).
  A handler's second permission asks `allows` too, never `scopeFor(...).All` by hand.
- **Never register a gated route without `gated(...)`.** The spec-contract tests
  (`internal/api/authz_guard_test.go`) fail any operation with no stamp unless it is in
  the deliberate ungated allow-list (authn-only self routes, the public
  `POST /outposts:claim`, and the webhook receiver `/webhooks/{token}`, ADR-1024, whose
  token and declared scheme are the authentication); do not grow that list casually.
- The permission must resolve against the seeded role matrix (`internal/seed/roles.yaml`):
  a stamp no role holds gates nothing and teaches a phantom permission in the Roles view.

## Choosing the method

A standard method does its own job and a custom verb never does one for it (ADR-2916, after
AIP-164 and AIP-165). Create is `POST`, read is `GET`, a partial update is `PATCH`, and removal
is `DELETE`:

- **Soft delete is `DELETE`**: the row is kept, marked removed (a time, a state, a tombstone).
  The precedents are `DELETE /components/{name}/alarms/{id}` (cleared, row kept),
  `DELETE /components/{name}/instances/{instance}` (ended, row kept) and `DELETE /users/{id}`
  (archived, row kept).
- **Restore is `:undelete`**, on a resource whose `DELETE` is soft.
- **Permanent removal is `:purge`**, only on a resource whose `DELETE` is soft (`POST
  /users/{id}:purge`). A resource with nothing to keep has a hard `DELETE` and no `:purge`.
- **An undo that is not a restore of a deleted row has its own name**: discarding a fork of a
  shipped row is `:restoreDefaults` (`/component-types/{id}:restoreDefaults`,
  `/location-types/{id}:restoreDefaults`, `/settings:restoreDefaults`). A bare `:restore` is refused:
  it could mean either.

**Every removal declares its kind at registration**, wrapping the operation literal:
`a.gated(removes(removalHard, huma.Operation{...}), "tag", "delete")` (`internal/api/removal.go`).
The kind is one of `removalSoft`, `removalHard` and `removalPurge`; read what the handler's
Gateway path actually does (a `delete from` is hard, an `update ... set <time>` or an appended
tombstone is soft) before you choose. It lands in OpenAPI as `x-removal` and in the description the
API reference, CLI help and MCP tools print. `TestEveryRemovalFollowsTheVocabulary`
(`internal/api/removal_guard_internal_test.go`) fails the build when:

1. an operation declaring purge is anything but `POST .../{x}:purge`, or anything else removes
   permanently (`DELETE ?force`, `:hardDelete`, `:destroy`, `:erase`);
2. a `:purge` or `:undelete` stands beside a `DELETE` that is not declared soft, or a bare
   `:restore` is anything but a `deprecatedFor` alias;
3. a soft or hard removal is a custom verb rather than the standard `DELETE`, declared or not (an
   undeclared `:end`, `:archive`, `:remove`, `:retire` or `:trash` fails too, unless it is a
   `deprecatedFor` alias);
4. a `DELETE` declares neither soft nor hard.

**List the existing verbs from the generated spec before adding one; never coin a synonym**:

```bash
jq -r '.paths | keys[]' api/openapi.json | grep -o ':[A-Za-z]*$' | sort | uniq -c
```

A verb already on that list means the same thing everywhere it appears. A released route you
replace stays as a working alias: wrap it in `deprecatedFor("<METHOD /path of the replacement>",
huma.Operation{...})`, which marks it `deprecated`, stamps `x-replaced-by` and says so in its
description, and the PR title carries a `!`, with a `BREAKING CHANGE:` line in its text.

## The Storage Gateway (the only DB path)

Pick the read pattern deliberately:

- **Scoped list/get on a tree entity:** use the scoped-CRUD primitive, one
  `<entity>Config` plus `scopedList` / `scopedGet` / `scopedDelete`
  (`ListComponents` in `internal/storage/components.go` is the exemplar). Scope is injected by the
  primitive; do not hand-roll the query.
- **All-scope admin directory:** refuse early without an all read
  (`ListVariables` in `internal/storage/variables.go`: `if !read.All { return nil,
  ErrVariableForbidden }`), then query without per-row filtering.
- **Scoped list over the exclusive owner arc** (a row owned at platform / location /
  system / component): use the arc-scope primitive, `arcScopeCTEs` plus
  `arcScopePredicate` (`internal/storage/scopetree.go`); `ListSecrets` in
  `internal/storage/secrets.go` is the exemplar. One query regardless of row count;
  platform rows ride only with the all scope. Never filter scope per row in Go after
  an unscoped select (the retired `unscoped-gateway-list` anti-pattern, fixed in #458).

Mutations run in one transaction: begin, validate, write, **`writeAuditRes(ctx, tx,
actorID, verb, resource, resourceID, old, new)` in that same transaction**
(`internal/storage/locations.go`; `CreateComponent` in
`internal/storage/components.go` is the exemplar), then commit. A committed privileged
change without its audit row is a red gate (ship-slice gate 10). Auth events on the
no-transaction path go through `WriteAuthEvent` (`internal/storage/audit.go`).

A **new Gateway method** ripples: declare it on the `Gateway` interface
(`internal/storage/storage.go`), implement it on `PG`, and add the
`UnimplementedGateway` stub (`internal/storage/unimplemented.go`), or dependent packages
fail to compile. Not-found wraps `pgx.ErrNoRows`.

## Addressing (ADR-0062)

The uuid is identity; the `name` is the operator-facing address. Routes take `{name}`
(`GetComponent(ctx, name, read)`), responses carry both, and no operator surface renders
or filters by uuid. A `_name`-suffixed field holding a uuid is a defect.

**A route that takes a uuid takes the name too** (ADR-1133). A name unique only inside
something is addressed by that something and its name (`<component>/<endpoint>`,
`<owner>/<name>`); reuse the resolvers in `internal/storage/name_ref.go` (or
`resolveRef` for a tree entity) rather than writing another, resolve inside the write's
transaction, narrow candidates to the caller's read scope before judging ambiguity, and
run the route's existing scope split on the resolved uuid. An unresolved name is
`ErrUnresolvedRef`, which `mapRefErr` turns into a 404 naming it. Give the path param an
`example:` tag holding a real name: the generated CLI shows it in its help. A docs page or
demo that types a uuid fails `TestDocsCarryNoHardCodedUUIDs`.

## Shapes and the doc-tag pipeline

Request/response structs carry `doc:` tags on every field. They flow to OpenAPI, then to
the generated CLI flag help and the typed SPA client, so **a blank `doc:` tag ships blank
operator-facing help** (a shipped regression class). Descriptions are linted docs: keep
them current with behavior and free of retired vocabulary.

## The gen ripple

After the Go changes, run `make gen` and commit everything it touches; the authoritative
artifact list and the pinned protoc versions live in `.github/workflows/gen-drift.yml`
(OpenAPI, the generated cobra tree, the CLI reference, the ERD, the typed SPA client, the
proto wire). CI fails the PR on any stale artifact;
regenerate with the same pins (the SessionStart env check warns on a mismatch).

Docs follow the surfaces (ship-slice gate 4): a route change lands in
`developer/architecture/api.md`; if `internal/cli/api_gen.go` moved, the CLI guide
(`guides/cli.md`) is in scope; a console surface change takes its guide and screenshots.

## RED -> GREEN

Write the behavior test first at the right tier: the authz matrix and guard tests cover
the stamp automatically, so your tests prove the *behavior* (the scoped read excludes the
out-of-scope row; the mutation writes its audit row; the custom method settles the
outcome), integration-tier against real Postgres via testcontainers, e2e driving the
route as the user would. Then the handler, then green, then `make gen`.
