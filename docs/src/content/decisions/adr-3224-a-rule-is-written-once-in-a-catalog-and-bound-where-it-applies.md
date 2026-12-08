---
title: "A rule is written once in a catalog and bound where it applies"
date: 2026-12-06
status: Accepted
summary: "One rule model at every tier: four namespaced catalogs (component and system, event and calc), every rule a catalog entry that applies only where a binding reaches it (a product, component or transport; a standard or system), overridden field by field with the most specific binding winning, checked to fit at bind time, revision-ready; official rules are overridden, never edited; criteria read cascaded variables under one re-evaluation rule; the sweep and the calc drain ask EvaluationHolder by evaluation key; the console reads its hints from views. Retires selectors, standard-owned rules and `/standards/{namespace}/{id}/rules`"
refs: [3224, 3251, 3252, 3253, 3254, 3255, 3256, 3257, 3258, 3311, 3249, 3309, 2977]
---

- **Date:** 2026-12-06 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/#where-a-rule-applies-bindings), [calculations](/concepts/rules/calculations/#bindings-where-a-rule-computes), [expressions](/concepts/rules/expressions/#reading-a-variable), [rules](/admin-guide/automation/rules/#bind-a-rule), [calc rules](/admin-guide/automation/calc-rules/), [standards](/admin-guide/catalog/standards/#system-event-rules), [state placement](/developer/architecture/state-placement/)
- **Decision:** rules follow one shape at every level (epic #3224, ruled by the architect 2026-12-05:
  one rule evaluation model, no special cases).
  1. **Four catalogs, by tier.** `component_event_rule`, `system_event_rule`, `component_calc_rule` and
     `system_calc_rule`, each with its satellites named head noun last (`_binding`, `_state`, `_firing`,
     `_read`, `_input`). An event rule at either tier names a required fire event type, an optional clear
     event type and an optional severity: with a severity it opens its owner's alarm, without one it
     writes events alone. A calc rule writes a calculated metric or property on its owner. The catalog a
     rule is written in is its tier; a calc rule carries no owner kind.
  2. **Every rule is a namespaced catalog entry.** An owner has a rule only by a binding to a catalog
     rule; there is no owner-local rule outside the catalog.
  3. **Bindings to points.** A component rule binds to a product (every component built from it), a
     component, or, for a component event rule, a transport (every endpoint on it); a system rule binds
     to a standard (every system built to it) or a system. There is no fleet-wide binding: a rule fans
     out by being bound on each point it should cover, and the boot seed binds each official rule to the
     shipped products that report its key and a probe rule to every transport whose probe lands it. A
     transport is a point like the others, for any rule whose key its probe lands (#3258); a calc rule
     takes no transport, since it writes one value per component and a transport reaches endpoints.
     A product an operator adds is bound to no official rule until the operator binds one: nothing binds
     on its own when a product is created or its contract changes (architect, 2026-12-06). The bind
     picker lists the products a rule fits, so binding a shipped rule is one choice.
  4. **Overrides, field by field.** A binding may override the fields its rule kind allows (an event
     rule's enabled, severity, criteria and sustains; a calc rule's enabled and reduce). The most specific
     binding wins per field: component over product or transport, system over standard, either over the
     rule. An override replaces a field whole. An owner reached by several bindings evaluates once and
     raises one alarm. The rule's own enabled stays the global switch.
  5. **Revision-ready.** Every binding carries a rule revision column, NULL following the rule's current
     version, so #2977's revisions slot in without reshaping the bindings.
  6. **Fit at bind time.** A component point must report the rule's keys, by one definition of what a
     product reports (its contract, its driver's emits, a component calc rule's output, a probe that lands
     the key on its endpoints, and the platform products' keys read as data from the writer classes); a
     transport must probe the key; a standard must declare every slot the criteria read. A misfit is a
     422 naming the key or slot, and an edit to a bound rule is held to its bindings the same way.
  7. **Official rules: overridden, never edited.** A shipped rule is read-only and updates with
     Omniglass; its shipped bindings are disabled by an override, never deleted.
  8. **Criteria read cascaded variables.** `var["<name>"]` resolves down the cascade for the owner being
     evaluated, checked at save where the criteria evaluate. One rule re-evaluates: anything that changes
     what an owner resolves (a variable write, a move, a slot staffed, an owner deleted with its
     variables) reaches exactly the affected owners, in the same transaction. A component event rule
     evaluates them again there; a system event rule and a calc rule are marked durably there and evaluated
     on their next tick (the sweep, the calc drain), until one pipeline evaluates every rule kind the tick
     its inputs change (#3249).
  9. **Evaluation by evaluation key.** The system event rule sweep and the calc drain ask one
     `EvaluationHolder` per evaluation key (a system is its own key; a component takes its primary system's,
     else its location's, else the fleet's), and spend only the work of the keys they hold
     ([ADR-0148](/developer/architecture/decisions/adr-0148/)'s amendment). A component event rule is
     evaluated on the pipeline's tick by the replica that holds the component's evaluation key (#3309), not in
     the landing's transaction.
  10. **The console reads hints from views.** The public routes stay plain resource reads and writes. The
      console reads bindings, effective rules and bind options through views built on the same Gateway
      reads, each row carrying the actions the server computed by the checks its writes take, so it never
      computes a permission or a fit.
  11. **Retired.** The selector on event and calc rules (its upgrade turns each into bindings), the
      standard-owned rule (`standard_rule`, now `system_event_rule` bound to its standard), and the route
      `/standards/{namespace}/{id}/rules` (now `/system-event-rules` and its bindings), each a breaking
      change. The component tier's routes keep the spellings `/event-rules` and `/calc-rules` beside
      `/system-event-rules` and `/system-calc-rules`, a divergence from the definition's
      `/component-event-rules` and `/component-calc-rules`.
- **Amended (#3356, #3249):** points 8 and 9 name a system event rule sweep. System event rules now run in
  the pipeline's `SystemTick` inside the 1 s tick, beside the calc evaluation and the component event rules,
  so one tick serves every rule kind ([ADR-3359](/developer/architecture/decisions/adr-3359/)). Read "the
  sweep, the calc drain" as that one tick.
- **Context:** selectors, standard-owned rules and per-kind special paths had grown three ways to say
  where a rule applies, each with its own reach, permissions and console. A selector matched fleet-wide
  and could not be overridden on one owner; a standard's rule could not be shared by two standards; a
  probe rule bound to a transport only if it shipped. Alternatives rejected: owner-local rules outside
  the catalog (two places to look, no sharing), a fleet-wide binding (low value, a hidden reach),
  patching part of an expression in an override (no one can read the result), and editable official
  rules (an upgrade could not update them). One model is simpler to support and to teach. Evaluation
  through one pipeline for every rule kind is #3249; this decision is the model it evaluates.
