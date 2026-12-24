---
title: "A contract property that was read stands at the reading, not the default"
date: 2026-12-24
status: Accepted
summary: "A property the contract declares and nobody has set takes the observed value as its `value`, with the observation's `value_origin`, in front of the contract default."
refs: [3343]
---

- **Date:** 2026-12-24 | **Status:** Accepted | **Pages:** [properties](/concepts/telemetry/properties/), [core entities](/concepts/fleet/core-entities/), [entities](/user-guide/fleet-setup/entities/), [catalog properties](/admin-guide/catalog/properties/)
- **Decision:** on a property read, `value` is the declared value, else a calc rule's value, else (for a contract property) what was observed, else the contract default. The row's `value_origin` is then the same as `reconciliation.is_origin`. `is_set`, `default_value` and `want` keep their meaning.
- **Context:** a row showed the contract default and said nothing had reported it, while its own reconciliation block named the poll that had. The other choice, a new origin on the default value, would have named a poll for a value the poll never read. A property no contract declares is unchanged: its reading stays on the reconciliation. A reading whose endpoint was deleted, or whose driver no longer emits the key, is not live on either block, so the row goes back to the default.
