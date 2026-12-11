## null-collector-shared-by-two-publishers (fixed)

- **Cue:** two publishers (the push lane and the server's own collection engine) stored under the same
  "blank" collector, so a reader that keys on the collector (a lane, a boot, an "ended by a later boot"
  check) cannot tell them apart.
- **Failure:** the engine's batches landed with a NULL `telemetry_receipt.outpost`, the push lane's
  column value. The delivery read filed them as the push lane, and `delivery.EndedOf` read a push boot
  and the engine's boot as two boots of one publisher, so each ended the other and its tail read as
  never shipped. That fed the loss gates a figure for the wrong publisher. Found in the #3513 review.
- **Fix:** keep a distinct token for each publisher where the column is plain text with no key
  (`receiptOutpost` stores `storage.ServerToken`, internal/storage/server_collection.go), and give
  the reader its own lane (`LaneServer`, internal/labfootprint/delivery.go) with the same spool hop as an
  outpost's; `TestScaleDeliveryServerLaneIsNeitherPushNorOutpost` has a push boot and a server boot and
  asserts two lanes and neither ended by the other.
