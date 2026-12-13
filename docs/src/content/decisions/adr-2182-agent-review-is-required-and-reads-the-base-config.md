---
title: "The agent review is a required check and reads the base branch's agent config"
date: 2026-12-13
status: "Accepted"
summary: "Both main rulesets require agent-review, so a PR whose review requests changes cannot merge. The reviewer takes CLAUDE.md, .claude/ and the other agent config from the base branch, never from the PR it reviews, and reads the PR's changes to them as content"
refs: [2182]
---

- **Date:** 2026-12-13 | **Status:** Accepted | **Pages:** [agents in CI](/contributing/agents-in-ci/#review-on-every-pr), [release and CI](/contributing/release-ci/#merging-through-the-queue)
- **Decision:** (#2182.)
  1. **Required.** `agent-review` is a required check in "Protect main" and "main: architect
     approval".
  2. **Base config.** Every review job puts the base branch's `CLAUDE.md`, `.claude/`,
     `.mcp.json` and the like, at any depth, over the PR's checkout before anything reads them.
     The PR's changes to them are reviewed as diff, and the review names the files.
  3. **No empty check.** A run that judges nothing must not report a check called
     `agent-review`, because a skipped required check passes. Thread replies moved to their own
     workflow.
- **Context:** the verdict was advice only, and the one-shot reviewer built its instructions from
  the PR's own skill and catalog, so a PR could steer its own review.
- **Not chosen:** taking the config from the default branch for every PR (a PR stacked on another
  branch is reviewed with that branch's rules, as the action already does); trusting the action's
  own restore (it covers only its own jobs, not the one-shot prompt, the lens dealing or a shadow
  run, and only the top level of the tree).
