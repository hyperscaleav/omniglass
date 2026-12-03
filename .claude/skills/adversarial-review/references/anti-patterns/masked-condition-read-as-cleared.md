## masked-condition-read-as-cleared (fixed; found reviewing #2865)

- **Cue:** a derived list in which one condition replaces the others (a room offline standing in
  for every issue it had), read downstream by a diff of successive lists that posts a clear, or
  by an extract where absence means healthy.
- **Failure:** the masking condition arrives, the masked members vanish from the list, and the
  diff posts each of them as cleared and the absence-reading extract reads them healthy, though
  nothing about them changed. When the mask lifts they are raised again: the event history and
  the state both claim a recovery that never happened.
- **Fix:** carry the masked members through the mask (the masking condition leads, the rest
  stay), or skip clears while the mask holds. The simulated UCC platform's room issues do the
  first (`roomsFrom` in sim/component/uccplatform/lists.go, pinned by
  `TestAnOfflineRoomKeepsTheIssuesItHad`).
