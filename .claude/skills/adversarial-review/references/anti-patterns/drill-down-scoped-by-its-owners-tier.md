## drill-down-scoped-by-its-owners-tier (live; fixed for location health #2487, system health #3021, the slot, member and membership reads #3032, a system's member alarms, events and log lines #3040; found building #2487)

- **Cue:** a read resolved on one tier's scope (a location's health, a system's report, a system's
  slots or members) that names rows of another tier beside it (the systems beneath the location, the
  components in a slot), or a read that gives a related row's id (a component's memberships), with no
  read scope of that other tier passed to the query that fetches them.
- **Failure:** the owner is in scope while the rows it names are not: a `self` location grant read
  annex's health naming `av` while `GET /systems` listed nothing and `GET /systems/av` was a 404, a
  name and a verdict disclosed through the one read that never asked the system tier.
- **Fix:** pass the named tier's own read scope into the gateway method and inject it into the
  query with that tier's read filter (`newReadFilter`, internal/storage/scopetree.go), as
  `subtreeSystemHealth` (#2487), `systemMembersOf` (#458), `EffectiveSlots` and `ListMembers`
  (#3032) and `ListSystemAlarms`, `ListSystemEvents` and `ListSystemLogs` (#3040) do. `ComponentMemberships` uses the
  filter to pick each system's id, since every system is named (ADR-3869). A fold or count over every row (the owner's own verdict, a slot's assigned count) may
  stay unscoped when it selects the folded value alone, never an id or a name.
