---
title: "Action rules are documented as firing commands ahead of the build"
date: 2026-12-04
status: Accepted
summary: "The docs describe an action rule as sending notifications, issuing commands, or both, although only notifications are built. The architect overrode ADR-3115's built-only rule for this one case, because notifications are not the only action an action rule takes, and command actions are filed as #3189 at High priority. When #3189 ships, the page is simply true"
refs: [3189, 3115, 3177, 1344]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [Basics](/getting-started/the-model/)
- **Decision:** (#3189, a divergence from [ADR-3115](/developer/architecture/decisions/adr-3115/).) The docs say an action rule sends notifications, issues commands, or both. Only notifications are built.
- **Why:** An action rule decides what Omniglass does about an alarm. Describing it as notification-only would teach readers the wrong model of what it is for. Command actions are filed as #3189 at High priority, a single-step first cut ahead of #1344's multi-step flows.
- **Closes when:** #3189 ships. The page then describes what is built, and this divergence ends.
