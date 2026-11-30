---
title: "Every DELETE says whether it keeps the row; users gain DELETE, :undelete and :purge (#2916)"
date: 2026-11-30
refs: [2916, 2910]
---

The removal vocabulary of [ADR-2916](/architecture/decisions/#adr-2916-one-removal-vocabulary-delete-soft-or-hard-undelete-and-purge-declared-on-every-route).
Every route that removes declares its kind where it is registered, and the generated spec carries it
as `x-removal` and in the operation's description, so the API reference, the CLI help and the MCP
tools all say whether a `DELETE` keeps the row. Of the 53 `DELETE` routes, six are soft (an alarm
clear, an instance end, the three property clears, which append a tombstone, and the new user delete)
and 47 hard. A guard fails any `DELETE` that declares neither and any second spelling of a permanent
removal. `DELETE /users/{id}` archives a user and `POST /users/{id}:undelete` brings one back, beside
`:purge`; the component-type and location-type fork undo is `:restoreDefaults`, and a bare
`:restore` is refused. The released `:archive`, `:restore` and both types' `:restore` keep working as
deprecated aliases. The console moved to the new routes;
its buttons still read Archive and Restore.
