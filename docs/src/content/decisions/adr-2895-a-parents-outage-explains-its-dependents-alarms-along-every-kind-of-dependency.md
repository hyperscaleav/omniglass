---
title: "A parent's outage explains its dependents' alarms, along every kind of dependency"
date: 2026-12-03
status: Accepted
summary: "A fourth dependency kind, signal, says a component's function depends on its upstream (a decoder on a video server, a speaker on an amplifier, a touch panel on a control processor), with a role (media, audio, control) that words the explanation; it holds nothing."
refs: [2895, 3099, 1648, 1652, 2875]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [core entities](/architecture/core-entities/#dependency-edges-what-a-component-needs-apart-from-where-it-sits)
- **Decision:** (#2895, the architect's rulings of 2026-12-03)
  1. **A signal kind beside power, host and path.** Each kind is defined by what it propagates
     ([ADR-1648](/architecture/decisions/#adr-1648-a-disruptive-commands-hold-set-follows-dependency-edges)).
     `path` is the management path: Omniglass reaches the component through the upstream, so the
     upstream's closed gate holds the dependent's polls
     ([ADR-1652](/architecture/decisions/#adr-1652-a-path-upstream-holds-its-dependents-on-the-node)).
     A `signal` edge says the component's function depends on the upstream, and holds nothing: the
     dependent stays reachable and its "no signal" is worth seeing. It carries a `role`, `media`,
     `audio` or `control`, required on this kind and refused on the others (a CHECK and a 422), for
     the explanation's wording only; every role behaves the same. One pair may carry several kinds,
     and the cycle check stays per kind.
- **Divergences and follow-ups:** discovery proposes `path` edges only
  ([ADR-2875](/architecture/decisions/#adr-2875-a-switch-port-is-a-path-dependency-and-discovery-proposes-edges-an-operator-decides));
  proposing `signal` edges from routing data (a decoder's subscribed stream, a DSP's channel map)
  is the declared discovery rules of #3087, so `dependency_proposal` keeps its three kinds until then.
- **Rejected:** `function` or `service` as the kind's name (`signal` is AV's word for what flows);
  a role that changes behavior (one rule for every role keeps the correlation one function).
