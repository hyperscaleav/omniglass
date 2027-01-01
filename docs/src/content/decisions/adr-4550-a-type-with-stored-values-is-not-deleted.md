---
title: "A metric or property type with stored values is not deleted"
date: 2027-01-01
status: Accepted
summary: "Deleting a custom metric or property type is refused while any value of it is stored, or an alarm from a rule that reads it is open. The database holds the first part with its foreign keys"
refs: [4550, 4411]
---

- **Date:** 2027-01-01 | **Status:** Accepted | **Pages:** [metric types](/admin-guide/catalog/metrics/#delete-a-metric-type), [property types](/admin-guide/catalog/properties/#delete-a-property-type)
- **Decision:** a custom metric or property type with stored values cannot be deleted (architect, 2026-12-31).
  A value counts in any form it is kept in: a reading, a rolled-up hour, a calculated or intended value,
  or a record a service reported that the type names or describes. A type whose values have all aged out
  can be deleted, and for a metric that includes its hourly rollups. A command's intended value never ages
  out, so a metric type that has one stays while its component does. A property always keeps its newest
  value, so a property type that has been used does not become deletable just by waiting. It is also kept while an alarm is open from a rule that reads it, since an alarm can
  outlive the values that opened it. The refusal names the type and nothing else.
- **Context:** the delete took each metric series with it, so the stored samples could no longer be read,
  and it deleted property values outright. History is always kept. The foreign keys from stored values to
  their type now refuse a delete instead of cascading. A metric sample names its series with no foreign key,
  so a metric type delete also locks the series table against writes while it checks and removes the empty
  series; reads go on. It waits at most 5 seconds for each lock,
  then answers that values are being stored, so landing values are not held up behind someone else's lock. A component's own delete still takes its values with it, so they do not hold a type.
  Rejected: retiring a type, which would leave it out of the lists and stop collecting it (not chosen by the
  architect); a foreign key from every sample to its series, which the owner's delete depends on not having;
  and locking each series on every ingest, which puts a row write on the hot path for a rare action.
