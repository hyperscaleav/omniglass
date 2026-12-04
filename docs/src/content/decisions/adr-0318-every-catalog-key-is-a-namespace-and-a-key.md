---
title: "Every catalog key is a namespace and a key"
date: 2026-10-29
status: "Folded into [Storage](/developer/architecture/storage/)"
summary: "Every catalog that carries `official` keys its rows by `(namespace, name)`. `builtin` is the platform's namespace and only the boot seed writes it; `local` is the operator's default; any other namespace is the operator's to use. A bare name resolves `local`, then `builtin`, so an operator's key shadows a shipped one of the same name and a release can never write an operator's row. The pair is two columns (nothing parses a joined key); `namespace/name` is only its rendering, and a URL carries it as two path segments."
refs: [318, 1431, 1432, 1433, 1434, 1307, 144, 1447]
---

- **Date:** 2026-10-29 | **Status:** Folded into [Storage](/developer/architecture/storage/) | **Pages:** [storage](/developer/architecture/storage/), [properties](/concepts/telemetry/properties/), [API](/developer/architecture/api/),
  [alarms and actions](/concepts/health-and-alarms/alarms-actions/)
- **Decision:** (#318, approved 2026-10-29; amends [ADR-0144](/developer/architecture/decisions/adr-0144/)'s clash rule.)
  1. **The identity is the pair.** The 18 catalogs carrying `official` (the signal vocabulary, the
     types, the alarm and notification registries, the catalog, and roles) gain a `namespace`
     column beside `name`. A namespace is one kebab segment, like a name.
  2. **`builtin` is the platform's, and only the seed writes it.** A shipped row lands in `builtin`, an `builtin`
     row is always official (a CHECK holds it), and the seed's conflict update applies only to an
     `builtin` row, so a release never writes an operator's row. An operator's row is `local` unless they
     name another namespace. `official` stays its own column: the namespace says who named a key,
     `official` who stands behind it.
  3. **A bare name resolves `local`, then `builtin`** (the search path, #1432), in every reader, and
     across catalogs: an operator's key shadows a shipped one of the same name, and the shipped one
     stays reachable by its qualified name. It generalizes [ADR-1307](/developer/architecture/decisions/adr-1307/)'s
     rule rather than adding a second.
  4. **Nothing parses a key.** Storage, the telemetry wire (#1433) and API bodies carry the pair as
     two fields. `namespace/name` is the rendering for display, the CLI and docs, and a URL carries
     the pair as exactly two path segments (#1434), so a key never collides with a child route and
     nothing is escaped.
- **Context:** the seed upserted every catalog by name, authoritative on conflict. Of 16 such
  upserts, 14 took an operator's row of a shipped name over (a custom role's permissions replaced
  under its holders among them), and two refused and stopped the boot. #1307 answered the
  cross-catalog half; a namespace answers both, and gives community and partner publishers
  (`crestron/`) a place to ship without colliding with the platform's vocabulary.
- **Not chosen:**
  - **A separator in the stored name.** `:` and `::` break the API's `:verb` routes (chi ends a path
    parameter at the first colon); `@` and `+` do not survive the console client's escaping; `.` is
    the dotted address's. The pair in columns needs no separator at all.
  - **A namespace segment that defaults to the platform's.** A bare create lands in `local`, so a
    namespace called `default` would name the wrong side.
- **Built so far:**
  - **The columns** (#1431): `namespace` on the 18 catalogs, backfilled from `official`; the seed writes
    only `builtin`.
  - **The search path** (#1432). Uniqueness is `(namespace, name)` on every catalog but
    `severity_level`, and the seed upserts on it, so a shipped name an operator holds lands beside
    theirs. `<table>_in_effect()` is what a bare name reaches (local, then the builtin rows local does not
    shadow, across the three signal catalogs for those), and every by-name read in the storage
    package goes through it, `refRows` (by uuid any row, by name the search path) or `catalogRows`
    (one namespace), held by `TestNoByNameLookupSkipsTheSearchPath`, a scan of the package's SQL. A
    shipped row's references (a product's vendor, driver and type, a child type's parent, a command's
    target, a rule's key and events, a product's contract) resolve inside `builtin`, and a shipped driver
    validates against `builtin`.
  - **The wire's namespace** (#1433): a telemetry sample and a push item carry `namespace`, read
    in that namespace only when set. A sample onto the row its bare name already reaches is judged
    as a bare one (written in its namespace since #1457, below); one onto any other row lands there,
    held to that row's writer class, and is judged by no event rule, marks no calc rule and settles no
    command, since each reads a key by its bare name. A driver emit naming its namespace is #1456.
  - **Rulings (#318, 2026-10-29):** a role refuses ambiguity rather than shadow (a name both `local`
    and `builtin` hold reaches neither, so its holders lose the role, never gain the wrong one; operators
    have no role-create path yet, and exact role references come with one), and severity levels are
    overridden, never shadowed, keeping names and ranks unique install-wide.
  - **Divergences, logged:** part one refused a grant naming an ambiguous role as an unknown role
    (422) rather than the ruling's 409 naming both, since operators cannot create a role yet (#1434
    builds the 409, below); a shipped
    rule or command type is validated against `builtin` at seed, but at run time follows the search path
    like every reader, so a rule on a shadowed key judges the operator's series; and which command types
    target a key matches any row of its name, since a shipped command type's target is pinned in
    `builtin`.
  - **A reserved key is never shadowed, in SQL too** (#1447): the three signal catalogs'
    `<table>_in_effect()` return neither tier's row of a reserved key both `local` and `builtin` hold, as
    `ResolveNameLane` resolves it for the registry, so no reader serves an operator's frozen values
    of a name a later release reserved. The reserved names live in `reserved_key`, which the boot seed
    reconciles to `writerclass.ReservedNames()` on every start.
  - **An operator's own create or rename never takes a name `builtin` holds** (a trigger raises the
    name's unique violation, as before): a shadow arises only from a release.
  - **Every catalog route addresses a key as `{namespace}/{key}`** (#1434, slice 4, with #1433 and
    #1457 in one rollup): every catalog's item, child and custom-method routes take the namespace as
    its own segment (`/metric-types/builtin/icmp-rtt-avg`, `/products/local/panel/metrics/builtin/rtt`,
    `/calc-rules/local/mean:rename`), so `builtin/x` and `local/x` each answer their own URL and the
    single-segment item route is gone (roles and secret types are listed whole and have no item
    route). The API edge resolves each pair once (`catalogKeyed`, attached
    by `gated` after the permission check, through `ResolveCatalogKey`) into the ref that reaches
    exactly that row: its name where the search path reaches it, else its uuid, so the handlers and
    storage never parse a joined string. A uuid in the key segment answers only under its row's
    namespace (404 under another), keeping ADR-0062's uuid addressing. A missing parent key is a 404;
    a missing child key (the metric a contract line names) stays the 422 it was. Every catalog read
    body carries `namespace`, and the generated CLI takes one positional per pair, `ns/key` or a bare
    name it resolves along the search path (local, then builtin) by one lookup.
  - **A catalog create lands in `local` and refuses `builtin`** (#1434): the create bodies carry an optional
    `namespace`; absent or `local` creates, `builtin` is a 422. Divergence: the epic left any other
    namespace the operator's to use, but no catalog create can yet land a row outside `local`, so one
    is refused with a 422 rather than silently written to `local`; opening the other namespaces is
    follow-up work.
  - **A qualified sample is written in its namespace exactly** (#1457): the consumer always names the
    namespace and flags `BareInEffect` where that row is also the bare name's, which the rule marks,
    the evaluator and command settlement read; a row deleted after the kept catalog was read refuses
    the sample rather than the search path landing it elsewhere. The landing transaction holds the
    flag to the catalog as it reads it, so a kept catalog that predates the operator's shadowing row
    can never have a sample of the shipped row judged by the rules that now read the operator's.
  - **A grant names its role exactly** (#1434): a grant naming a bare role both `local` and `builtin`
    hold is a 409 naming both rows and their uuids, on a user and a group alike, closing part one's
    422 divergence; the exact reference is the role's uuid. The escalation guard measures the row a
    uuid names (its permissions and what it inherits), the same row the write reads, where it had
    measured a uuid as the empty set.
  - **The console renders and opens a catalog row as `namespace/key`** (#1434): every catalog list
    prints a row's identifier as its address and its blade names it the same way, a list opens a row
    by that address, and a link naming only the bare key reads it along the search path, local
    before builtin. A contract line reaches the row it binds by uuid.
  - **Amended (#1434, 2026-12-03): the platform's namespace is `builtin`, not `og`.** The architect
    renamed it before the `{namespace}/{key}` routes first shipped, so the URL scheme ships once:
    `builtin` says what the rows are beside `local`, where `og` was opaque, and Omniglass is a
    learning tool. `official` stays the separate column for who stands behind a key. A forward
    migration moves every `og` row to `builtin` in place (its uuid kept, so every sample, rule input,
    contract line and audit row that names it keeps its meaning), moves the rule that only the seed
    writes the platform's namespace to `builtin`, and rewrites the search path and the local-name
    guard; an install whose operator already used `builtin` as a namespace is refused by name rather
    than merged. A hard cut with the `BREAKING CHANGE` footer: a push still naming `og` is refused,
    never mapped, its reason naming the retirement and the `builtin/<key>` to write instead, and an
    `og/<key>` route answers 404. `og` as a namespace is retired vocabulary in the docs lint.
