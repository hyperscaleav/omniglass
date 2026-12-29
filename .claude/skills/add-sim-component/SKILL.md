---
name: add-sim-component
description: "Use when asked to simulate a product (\"simulate X\", \"add a sim for Y\", \"new simulated product\", \"the lab needs a Z\"): place it (one package per wire API), seed its product and driver, write the Go family under sim/component test-first (spectest.Conform, its own tests, the driver contract test), then make gen, place it in a lab room, and ship. The run-book from a product name to a merged simulated component."
---

# Add a simulated component

A simulated component is a **Go family**, a package `sim/component/<family>` exporting
`func Spec() spec.Spec`, or a **profile**, one YAML file in `internal/labcatalog/profiles/` that picks Go
blocks for its behavior (ADR-4178). Use a profile when HTTP, SNMP values, a WebSocket and ping cover what it serves and
`sim/profile`'s blocks cover what it does; [sim/README.md](../../../sim/README.md) has how. This skill walks the
Go family; sections 1, 2 and 5 hold for a profile too. The authority is the
[simulation page](../../../docs/src/content/docs/concepts/collection/simulation.mdx) ("What a family is made of",
"Adding a component") and [sim/README.md](../../../sim/README.md); this skill is the order of work and the
traps. Read `sim/component/borealedge` (SNMP, HTTP, a web page, ticks) and one family of one
(`sim/component/ferritepdu`, `sim/component/tessellatecensus`) before writing.

## 1. Place it first

- **One package per wire API**, not per vendor or model. A new size or SKU of an API we serve is a row in
  that family's model table. A different API is a new family. A protocol the simulator lacks goes through
  `/scope-protocol` first; do not start here.
- **Fictional vendor, real shape.** Design to a real product's API, never name it (`internal/seed`'s
  `TestSeedNamesNoRealCompany` and `sim/component`'s `TestCatalogNamesNoRealCompany` refuse a real company).
- A family of one is named for its product: `const Name = "ferrite-pdu-4c"`, its one row carries it.
- Package name is the family run together (`tessellatecensus`); say component, never device, in Go
  identifiers and comments (`internal/build`'s `sim_vocabulary_guard_test.go` walks `sim/`,
  `cmd/familygen`, `cmd/simgen`). A string literal that is the product's own wire text is exempt.

## 2. Seed side first

A family may only name a product the boot seed ships, and the product needs a driver that reads it.
Under `internal/seed/`:

1. `vendors.yaml`: the vendor if new (website a reserved `.example` domain).
2. `products.yaml`: the product (`vendor_id`, `driver_id`, `kind`, `component_type`, copy a neighbor).
3. `component_types.yaml`: only if no existing type fits; its `parent_id` must appear earlier in the list.
4. `drivers.yaml`: a driver per face, shape in
   [driver-spec.md](../../../docs/src/content/docs/developer/integration/driver-spec.md). Reuse one when the API is the
   same (`snmp-generic` reads sysDescr and uptime only). Each emit names a signal that must exist in
   `metric_types.yaml` (numeric, `unit`), `property_types.yaml` (string/bool/json, `validation` enum) or
   `event_types.yaml`; add the type there. The seed validates the spec against the catalogs, so
   `go test ./internal/seed/ -count=1` is the check.
5. A new family lands at its class floor (#1266): the driver reads at least one signal of its class off
   the component's own API, beyond identity and uptime.
6. A driver that polls needs an entry in `sim/simfleet/plan.go`'s `Attach` map (its inputs: host, port)
   **and** one in `AttachSecret` (the platform secret it references, keyed by driver; an SNMP driver takes
   `CommunitySecret`). A product whose second face is another driver goes in `Control` beside it. Without
   the entries the contract test fails ("the simulated fleet has no attach for it").
7. **A table is read as instances (ADR-2877).** A product with a table of like things (ports,
   outlets, channels) collects each row as an instance of one generic type: an snmp poll declares
   `walk: { columns: [...] }` and, where a column names the row, `instance: { oid: <column> }`
   (`gantry-poe-snmp` walks its ports named by ifName, `ferrite-pdu-snmp` its outlets by index); a
   JSON poll declares `instance: { jsonpath: ... }`. One metric or property type per row
   (`port-3-poe-power`) is not the answer: it bloats the catalog. Sizes of one product line differ by
   the rows they serve, not by driver or per-model code.
8. Run `make gen` now, before the seed test: `TestSeedFactsMatchesCommitted` fails until `seed.json` is
   regenerated. The alignment test stays red until the family exists (or an `Unsimulated` entry is added).

If a product is seeded but not simulated yet, `sim/component/coverage.go` (`Accounted`) lists it under
`Unsimulated` with its issue; remove that line when the family lands. A product with no network
interface is `Passive`, with how the fleet watches it, and may not have a driver.

## 3. Test first, in this order

Before the first test run, grep your new files for `device` (case-insensitive): the vocabulary guard
walks `_test.go` files too. It reports every finding in one run (`TestSimulatorSaysComponentNotDevice`).

Write each test before the code it needs; watch it fail for the right reason.

1. **`spectest.Conform(t, Spec())`**, as `func TestFamilyConforms` in the family's `_test.go`. Before the
   family exists the package does not compile, so this cannot fail red: write a stub `Spec()` with no
   models for a real red, or skip the red-first claim for Conform. It holds
   every row: identity reports back through state, every quick set is accepted and a value outside it is
   refused 400 with nothing written, every body-less route answers 200, every OID has a non-nil `Get()` and a non-empty `Path`, is served once, every typed line a commander answers is listed on some interface (`conformListed`), every tick
   writes only the paths it declares and runs with no calendar.
2. **The family's own tests**, with `spectest.NewFake(Spec(), Name)` standing in for the component, so a
   handler, an OID, a command or a tick (`f.Ticks(tickContext)`) is a unit test with no engine. Pin each
   route's document, each control's refusal, a reboot's reset. Engine-level behavior (a room's
   calendar moving the component) goes in package `sim` as `<family>_calendar_test.go`, using
   `shippedEngine(t)`; outside `sim`, `shipped.Engine(t)` or `shipped.Catalog(t)` from
   `sim/simtest/shipped`. A test under `sim/` that imports `internal/seed` may not name a seeded SKU
   (`TestTestsDoNotBorrowTheSeedCatalog`): mint one or add a pin file with a reason.
3. **The driver contract test**, generated, no list to extend:
   `go test ./internal/collection/ -run TestEveryShippedDriverPollResolvesAgainstItsSimulatedFamily -count=1 -v`
   (linux). It starts your family on loopback, runs each poll of the product's driver through the real
   SNMP, HTTP, HTTPS or line client, and requires every declared metric and property to resolve. Read its
   `not polled:` log lines: a product is skipped only when it has no driver, the driver declares no poll
   or is push, or it rides a held websocket. A family you expect covered that appears as skipped is a bug
   in your wiring. It skips a product with no family, so it goes red only once the family exists and
   misses a field the driver reads: fix the family, not the driver, unless the driver is wrong.
4. **Optional: `replayWire`** (`sim/wire_replay_test.go`): a transcript of a real device's capture under
   `sim/testdata/wire/<product>.json` (create the directory), played against the family; see `sim/wire_replay_seam_test.go`.

## 4. Build the family

- **Table.** A typed `Row` (`Product`, `Model`, whatever varies) and `spec.Table(Rows, func(r Row)
  spec.Model {...})`: the model's `Model`, `Summary` and `State` overlay say what it reports of itself.
  A handler reads its row with `spec.Row[Row](d.Model())`.
- **Interfaces** are `wire.Interface` values (protocol, port, auth, `Doc.Summary`, line framing); state is
  `Spec.State` with its defaults, read with `spec.String`, `Int64`, `Float`, `Bool`.
- **HTTP** is `[]spec.HTTPRoute` from Go funcs: `httpapi.Document` for typed JSON, `httpapi.Status` for the
  identity block, `httpapi.Control{...}.Route()` for a body that sets state, `httpapi.Action{...}.Route()`
  for a reboot, `httpapi.Element` for one list element. Every route carries `Summary` (and `Example` for a
  POST) so the console lists it. JSON keys are **pinned with struct tags**.
- **Quick sets** exist only as `httpapi.Choice` and `Switch` fields of a `Control`: a fixed state path and
  a fixed value list, so listing and handler cannot differ.
- **SNMP** is `Spec.Surface` returning `spec.Surface{OIDs: ...}` from `snmp.System`, `snmp.Identity` and
  typed scalars (`surface.Text(oid, get).At(path)`, `surface.Integer`). The OID set is built **once**, when
  the component is built: identity tokens in its state are expanded first, so a sparse table (LLDP rows,
  FDB rows) is built from the resolved start state, and a scalar cannot appear or disappear at runtime.
  `spectest.NewFake` does not expand identity tokens, so a family must treat an unresolved
  `{room-component:...}` as absent. `Conform` requires `Get() != nil` and a non-empty `Path` per OID.
- **A table-shaped surface** is an `snmp.Table` in `Surface.Subtrees` (#2853): the ifTable row pattern,
  each column OID plus the row's index as its suffix (`<column>.<index>`), its `Rows` a function over the
  family's state read as each request arrives, so rows come and go with the state and a walk (GETNEXT or
  GETBULK) sees the rows of its moment. `Conform` holds each subtree's rows at the fake's state to the
  scalars' rules.
- **A line protocol** is `spec.Command` (each names its `Face`) or a `surface.Commander` in
  `Surface.Commanders` with `ListedOn` naming the interface that lists it; the commander also implements
  `surface.Described` so each line carries a summary. `sim/surface/nvp` is the shared NVP surface.
- **A web page** is `html/template` over a typed view struct, template and script `//go:embed`ed in the
  package (`sim/component/tessellatecensus/dashboard.go`); the markup names no state path.
- **Behavior** is `spec.Tick`s: `bind.Drift`, `bind.Wear`, `bind.DriftWhole`, `bind.PowerFollowsRoom` from
  `sim/component/internal/bind`, or a `Run` calling a `sim/behave` primitive (`behave.PeopleCount`,
  `behave.BuildingDay`) against `c.Room`, `c.Hours`, `c.Spans`, `c.ReadBookings()`. A tick lists the paths
  it writes in `Writes`; a room with no calendar is the primitive's fallback, never the family's. If no
  primitive owns the behavior, add one to `sim/behave` first, with its test. A primitive that reads the
  room gets a pinned-room table test and a case in `sim/behave_family_test.go`; one that does not (a
  counter such as a port-error tally) has its own unit test only, and needs neither.
- **Uptime** is `Spec.Elapsed: []spec.Elapsed{{Path: pathUptime, Since: pathBootEpoch}}`; a reboot writes
  the anchor (`d.Now().Unix()`). No goroutine, no timer.
- **Power** (#2915): a product a PDU can feed declares how long it stays dark once power returns,
  `spec.Identity.BootDelay` (a `spec.Model`'s own overrides it); none answers at once. A family that
  powers others declares `Spec.Outlets`, its outlets by id with when each last switched on and off,
  stamped by the switch itself (`sim/component/ferritepdu`). Which outlet feeds what is the platform's
  power dependency, never the family's.
- **Ports and power** (#3831): a product with ports that feed or reach others (a PDU's outlets, a
  switch's ports) declares them as `spec.Ports` (on a model when its port count differs): each port's
  type and protocols in the platform's words, its far end's state path, its inputs, and its `link` and
  `power` as expressions, with what each holds while false. A fault only sets an input (a port's
  `cable`, its `poe`); never write a fault that pins an output the declarations work out. A product
  with no ports of its own declares nothing: the defaults power it while every feed into it (each outlet, each PoE port) delivers.

## 5. Ship it

1. `make gen`: `cmd/familygen` registers the package in `sim/component/families_gen.go`, `cmd/simgen`
   renders the simulation page's family, model and coverage tables into
   `docs/src/generated/simulation.json` (`internal/simfacts` fails a stale file), `cmd/seedgen` the seed
   facts, `cmd/labgen` the driver cost table `docs/src/generated/drivercost.json` (a new driver adds a
   row), and web codegen runs too. Commit what it writes.
2. Then run the alignment and coverage gates: `go test ./sim/ ./sim/component/ ./internal/seed/
   ./internal/devseed/ ./internal/build/ ./internal/simfacts/ ./internal/cli/ ./internal/lab/... -count=1`
   (`TestEveryComponentProfileNamesASeededProduct`; the plan itself refuses a placed product the simulator does not serve unless it is passive).
   The last two are in the list because a corporate manifest change moves the scale-lab preflight numbers.
3. **Place it in a room.** Add the product to a standard's `products:` slot in
   `internal/lab/scenario/manifests/corporate.yaml` (the slot must be one the standard's template in
   `internal/template/catalog/standards.yaml` declares, else validation says `standard "x" declares no
   slot`; `control:` lists slots that also get a second face). Lab layout reference: [lab-manifest.mdx](../../../docs/src/content/docs/developer/contributing/lab/manifest.mdx).
   Prefer a product class an existing slot already accepts. **Placing in a shared standard:** a new slot
   on a shared standard opens a `system-incomplete` Warning on every system of it until it is filled, so also:
   - add the slot to the plan's expectations in `internal/devseed/plan_test.go`;
   - move the lab component counts: `TestLabRunScenarioPlanPreflight` in `internal/cli/lab_test.go` and the
     preflight numbers in `docs/src/content/docs/developer/contributing/lab/running.mdx` and `developer/contributing/lab/scale.mdx`.
4. **Live pass.** `make lab`, find the component in its room, hit each route and command, watch a tick
   move it, read every capture you take before offering the PR. `/assess-ui` applies only if a console
   surface changed. Seed rows move docs shots: `make docs-shots-verify` is the structural check and builds no image; run it
   even with no `web/` diff. `make docs-shots-check` depends on `all` and builds the image: leave it to
   whoever runs the live pass.
5. **Docs with everything.** Advance the simulation page only where it teaches something new, stating
   only what is built (ADR-3115); record a divergence from a page as an ADR (`/record-decision`).
6. `make test`, then `/ship-slice`. PR only; never merge.

## Gotchas this codebase hit

- A room peer is named by **product**, not family: `{room-component:newtron-panel-7}` (`sim/engine.go`
  `roomPeers` keys both). It expands to the peer's **hostname**. `roomPeers`' map is the extension point
  for other peer facts: a prefixed key per fact, as `mac:<product>` is the peer's id-derived MAC, read
  as `{room-component:mac:<product>}` (the PoE switch's LLDP and forwarding rows use it). Room peers
  resolve only where the lab places components in rooms: the dev lab has no world, so its peers are
  fleet-wide.
- A **family of one is named for its product**, or the lab's manifests and pushers cannot resolve it.
- A **binary frame** is listed as a hex command on its own band (`Commands: []wire.Command{{Match: "hex
  AA 01"...}}`), not under the text band; `conformListed` fails an unlisted typed line.
- A **quick set path must be fixed**: a route that picks its path from the body is `httpapi.Element`, which
  lists none; a templated `Path` in a Choice breaks the listing.
- An **untagged struct field** marshals under its Go name, so a rename moves the wire key: tag every field.
- A **test decode struct** matches keys case-insensitively by field name and hides a wrong key: tag it or
  decode into `map[string]any`.
- A path built with `filepath.Join("sim", "profiles")` has no `sim/profiles` for grep: search both forms
  before declaring a path or name gone.
- A **retired-YAML guard** (`internal/build/retired_yaml_guard_test.go`) fails any `.yaml`, `.gotmpl` or
  YAML decoder under `sim/` (the one loader, `sim/profile`, may decode; profiles live in `internal/labcatalog/profiles/`); a web page's markup is `.html.tmpl`.
- `Spec().Name` and each model's `Product` are unique across families; two families may not claim one
  product.
- Never say device: guards cover Go identifiers and comments under `sim/`; the seed's `kind: device` and a
  product's own wire strings are the only exceptions.
