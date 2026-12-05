---
title: "A driver stars the values that matter, and Overview opens At a glance on them"
date: 2026-12-04
status: Accepted
summary: "Accepted: a driver spec stars whole keys it emits on the metric or property lane, and the driver read resolves each to its key, lane and namespace. A component's Overview shows its running drivers' starred values in an At a glance section below Why, as Telemetry rows with their trends, and the same keys open the Timeline's Properties and Metrics lanes; a system's Overview shows a card per slot-bound member. Overview repeats the starred values on purpose, amending ADR-3097's no-chart rule for this one section."
refs: [3069, 3159, 3160, 3161, 3162, 3163, 3097, 3061]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [the driver spec](/developer/integration/driver-spec/#stars), [drivers](/admin-guide/catalog/drivers/), [explore your fleet](/user-guide/basics/fleet/#at-a-glance)
- **Decision:** (#3069, the architect's rulings of 2026-12-04.)
  1. **The star is the driver's.** A spec's `stars` lists whole keys, each spelled as its emits spell it,
     with no lane of its own (metrics, properties and events share one name space) and no cap. The write
     refuses a key the spec never emits, an event key, one instance of a key, and a key listed twice.
     There is no operator override per product, component or person.
  2. **The read resolves them.** The driver list and get reads carry `stars: [{key, lane, namespace}]`,
     derived from the spec on every read along the search path (a local key shadows a builtin one,
     ADR-0318), never stored twice.
  3. **A component's stars are what it runs.** They are the stars of the drivers its endpoints were
     attached with (#2901), in endpoint order then star order, each key once; never its product's
     suggested driver.
  4. **At a glance sits below Why.** It is the Telemetry list in a glance mode, the same rows, markers,
     trends and menu, so a value reads the same on both tabs, and one section (`AtAGlance`) that a
     dashboard widget (#1826) can register unchanged. A system groups its slot-bound members' cards in
     the Components order and adds nothing across them (#3070).
  5. **The lanes default to the stars.** With no pick, the Timeline's Properties and Metrics lanes show
     the starred keys the component holds; a system's lanes start empty, since its own keys are never
     starred.
- **Context:** #3061 asked where a component's headline values live and ruled that the driver should
  declare them. ADR-3097 retired Overview's metrics grid because the same values in two renderings was
  the audit's finding; At a glance brings a few values back to Overview with their trends, chosen by
  the driver rather than listing every value, so the first screen answers "is it doing what it
  should" without a tab change.
- **Amends:** ADR-3097 point 4 (Overview draws no chart): Overview's At a glance draws each starred
  value's Telemetry trend. ADR-3097 point 5: a cold open of the system page also reads the endpoint
  list, for what each member runs.
- **Amended by [ADR-3069.2](/developer/architecture/decisions/adr-3069-2/):** a value is starred by the driver that produced it, read from its provenance on the server, and each owner's glance is one view read; points 3 and 5's empty system lanes no longer hold, and the client no longer joins the endpoint list and the driver catalog.
