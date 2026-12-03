---
title: "An operator removes a row from one table read, and its alarms with it (#2889)"
date: 2026-11-30
refs: [2889, 2877, 2910]
---

The architect's rulings of 2026-11-30 on the table-instances PR. `DELETE
/components/{name}/instances/{instance}` takes `endpoint` and `poll`, both or neither: with them it
ends only that table read's row and releases only the alarms held on the keys that table emits;
without them it ends the row in every table of the component, as before, for the API and CLI
(`--endpoint`, `--poll`). A table read the component lacks is a 404, one of the pair alone a 422. An
alarm's hold and release now read only the rows of the tables whose polls emit its rule's key, so an
output 3 neither holds nor releases the alarm on an input 3. The console always sends its table's
reads, and its confirm no longer names other lists. A missing row reads *Missing since 14:02. Leaves
the list Dec 6, 02:01 PM unless it returns.*, the expiry said once, in the table's footer.
