---
title: "agent-review reviews a large PR in parts (#3134)"
date: 2026-12-04
refs: [3134, 3061, 2250]
---

The one-shot reviewer fed a PR's whole diff to one call, so the #3061 rollup (386 files) passed the
model's context limit and the check failed with no review. `plan` now builds the diff from the
checkout, leaves out generated files (the `.gitattributes` `linguist-generated` lines), media and
lockfiles and names them in the review, sizes the rest against a 600,000 token budget, and splits an
oversized diff by area into parts that each run as their own `oneshot` job. One review merges the
parts. A part whose call returns nothing is named in the review as not read and the check stays red,
so a silent "no review" cannot recur. `TestAgentReviewSplitRoutesAnOversizedDiffToParts` and
`TestAgentReviewEachPartsPromptFitsTheBudget` pin the routing; the workflow itself is proven by CI on
the PR.
