---
title: "Rules are evaluated in set-based batches per rule per tick"
date: 2026-12-07
status: Accepted
summary: "Rule evaluation moves to set-based batches per rule per tick with a fingerprint skip, an in-memory eval-key map, inputs carried in the wake-up for component event rules, durable due marks and synchronous commit; per-mark-parallel, set-batch-async and the watermark are rejected on measurement and deleted in the pipeline PR"
refs: [3359, 3249, 3340, 3341, 3309, 3356]
---

- **Date:** 2026-12-07 | **Status:** Accepted | **Pages:** [what rule evaluation costs](/developer/architecture/scaling/#what-rule-evaluation-costs)
- **Decision:** rule evaluation takes the evaluation bench's best mix (architect, 2026-12-07), each part
  for its measured reason (figures at 3,000 systems, 30 s cadence; the scaling page is the source).
  1. **Set-based batches with the fingerprint skip.** A system calc evaluation falls from 7.8 ms and 15
     statements to 0.23 ms and 1.2, and flat-out throughput from 115 to 1,107 evaluations a second.
  2. **An in-memory eval-key map.** A further cut to 0.13 ms and 0.2 statements per evaluation.
  3. **Inputs carried in the wake-up for component event rules.** It skips 91% of component event
     evaluations, and a dropped wake-up is recovered from its due mark.
  4. **Durable due marks, not a watermark.** Same cost, and the due mark loses no work on a restart.
  5. **Synchronous commit.** Async commit gains under 10% once batched, and costs durability.
  6. **The batch boundary is per rule per tick**, as measured. Per-owner batching is measured later only
     if a rule-heavy owner appears.

  The build keeps these constraints: the 12 h calc output refresh still runs under the skip; the due-mark
  table is a migration; a failed evaluation leaves its mark, so it is retried, not dropped (#3341); the
  lock order in `internal/storage/system_event_rule_eval.go` holds. The pipeline retires the per-mark calc
  drain, the 5 s system-rule sweep (#3356) and ingest-time evaluation of event rules (#3309). The losing
  candidates, `per-mark-parallel`, `set-batch-async` and `watermark`, and any candidate that is not part
  of the shape, are deleted in the pipeline PR.

  System event rules (#3356) take the same shape with one addition: a pending streak stores the time its
  sustain runs out (`system_event_rule_state.due_at`, written with the streak and rewritten when a
  sustain edit moves it), so the tick reads the streaks that have come due from an index rather than
  re-sweeping every system, and a hold that ends between samples fires within the hold plus one tick. The
  fingerprint skip extends to a system whose streak is pending and not yet due. The tick reads the
  inputs of a batch of systems once each (standards, bindings, held firings, slots, values, streaks)
  and takes the systems' evaluating locks and the rules' in one sorted statement each, in the order
  `evaluateSystemRules` documents; a rule a binding added after the locks is evaluated on the next tick.
- **Context:** today a calc outcome takes 25 s at p50 and 71 s at p99, because the per-mark drain
  covers about 65% of the work, and every evaluation costs 15 statements. The bench (#3340) measured nine
  candidates under one load, each matching today's evaluator's outcome digest. Rejected: parallel workers
  cost the same per evaluation and make ingest 2.5x slower; async commit gains under 10% for a durability
  cost; the watermark costs the same as due marks and loses work on a restart.

- **Amendment:** the figures above for the removed candidates (7.8 ms and 0.13 ms among them) are in the
  #3361 bench report, kept in git history (PR #3361). The scaling page now compares `production` with the
  per-mark-serial reference only.
