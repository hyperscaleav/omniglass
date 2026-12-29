---
title: "The evaluation forecast is a range priced from the install's catalog at the bench's rate bounds"
date: 2026-12-28
status: Accepted
summary: "The rule evaluation queue's forecast prices the install's own standards, rules and products with per-phase costs fitted on the standards campaign, at the lowest and the highest rates the bench saw for each kind of key. It is a range (`forecast_utilization_low` and `_high`), and every figure that sizes or warns reads its high end, until the install measures its own rates (#3954)"
refs: [3619, 3612, 3618, 3621, 3954]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [capacity](/concepts/platform/capacity/), [Capacity](/user-guide/platform/capacity/), [scaling](/developer/architecture/scaling/)
- **Context:** The old evaluation forecast was the bench's evaluations a second per system times one
  mean cost per evaluation. A review found it can be 3 to 5 times wrong on a small fleet
  ([ADR-3613](/developer/architecture/decisions/adr-3613/)), because what one system costs depends on
  its standard: how many members it has, which rules read which keys, and how often those keys change
  and fault. The standards campaign (#3618) benched each reference standard on its own, so the cost of
  the pipeline's work could be fitted per pass rather than per evaluation.
- **Decision:**
  - **Price each pass from work an install can count.** The event pass, the calc drain and the system
    pass each cost an idle time per pass plus a cost per unit of work (keys visited, members visited,
    batches filled, alarm changes), fitted on the campaign's runs. One standard is never fitted, and
    each standard is checked by fitting on the others and forecasting it (the held-out check).
  - **Price the install's own catalog.** The server reads its standards, the systems built to each,
    the rules bound to them and to their products and transports, and the keys each product's driver
    reports. A component rule counts only on the products and transports it is bound to.
  - **Rates come from the bench until the install has its own.** A product declares no rates, so each
    key is priced at the lowest and the highest rate the benched catalog showed for its kind (its lane,
    and whether a rule reads its value). The forecast is the range between the two.
  - **Read the high end.** The single `forecast_utilization`, the headroom, the scale action, where the
    queue fills and falls late, the plan's gap and the bottleneck all read the high end: the busiest the
    install may be at the rates the bench saw.
  - **Narrow it with measured rates.** Per-standard rates measured on the install (#3954) replace the
    bounds as they arrive, so the range narrows with data. The range is broad until then.
- **Rejected:**
  - One figure at the bench's average rates: an install whose devices change more often than the lab's
    would be told it has room it does not have.
  - Rates declared on each product: no product carries them, and a typed-in rate is a guess the forecast
    would then present as a fact.
  - Pricing a rule switched on or off for a single component: the snapshot prices products, so such a
    rule is priced as its product's binding.
