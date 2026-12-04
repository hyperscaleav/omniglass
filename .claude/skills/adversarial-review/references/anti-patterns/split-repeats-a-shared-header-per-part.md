## split-repeats-a-shared-header-per-part (fixed; found by the #3129 review)

- **Cue:** a splitter that cuts a message into parts under a size budget and copies a shared
  header into every part (a table read, a manifest, a context block), filling each part to the
  budget minus the header, with no floor on what a part leaves for its own items.
- **Failure:** a header near or past the budget leaves no room, so every item starts a part of its
  own carrying the whole header: a 600 KiB table read over 5,000 samples becomes 5,000 parts and
  about 3 GiB, which overflows the spool's 16 MiB cap and drops what the split was meant to keep.
- **Fix:** give each part a floor of item room (half the budget) and let a part with a large header
  run over the budget by the header, riding alone (`splitGroup`, internal/outpost/spool.go;
  `TestSplitGroupBoundsAReadLargerThanHalfTheBudget`).
