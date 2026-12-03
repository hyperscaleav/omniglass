## edge-ref-into-name-only-read (fixed; found building #1434)

- **Cue:** an edge resolver hands a handler a ref that is a name in the common case and a uuid in
  a rare one (`catalogKeyed` in internal/api/catalog_key.go passes a shadowed builtin row's uuid), and
  a storage read or write the handler reaches matches `name = $1` only, or reads
  `<table>_in_effect()` by name, instead of `refRows(table, ref)` with `catalogRefCol(ref)`.
- **Failure:** the common case works and every test that never builds the rare state passes; the
  rare ref reads nothing. A shipped builtin row an operator's local row shadows answered 404 on its
  event rule reads, and a contract line binding one was a not-null violation (500). A resolver that
  reads more rows than the route may address (a personal action rule beside the fleet's) also
  hands a uuid that the name-only read then turns into a different row of the same name.
- **Fix:** every read the edge feeds takes either form (`refRows`, `catalogRefCol`), the resolver
  reads only the rows its route addresses, and a sweep test builds the rare state on every catalog
  (`TestAShadowedOgRowAnswersItsOwnAddressOnEveryCatalog`, `TestAContractLineBindsAShadowedOgKeyExactly`,
  internal/api/catalog_key_e2e_test.go).
