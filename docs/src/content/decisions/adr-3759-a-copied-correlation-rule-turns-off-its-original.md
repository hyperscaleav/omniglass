---
title: "A copied correlation rule remembers its original and can turn it off in the same write"
date: 2027-01-01
status: Accepted
summary: "A correlation rule keeps which shipped rule it was copied from, and one update can switch the copy on and the original off. The console names an event by the event rules that read its value."
refs: [3759, 4174, 4197]
---

- **Date:** 2027-01-01 | **Status:** Accepted | **Pages:** [rules and severity](/admin-guide/automation/rules/#correlation-rules)
- **Decision:** A rule created from a shipped one records it (`copy_of`). An update of that copy, and its preview, take `turn_off_original`: the copy's change and the original's switch are one transaction, one preview and one mark. The console offers it ticked when a copy is switched on. In the console an event is named by the event rules that raise an alarm on the value, with the value under the name; a rule still matches on the value.
- **Context:** A shipped rule takes no change but its switch, so changing what it says means copying it. Two separate writes can fail between them and leave both on, which groups by the old rule too, or both off, which groups nothing. Matching on names was rejected: two event rules can read one value, and a correlation rule is about the value. Guessing the original from the copy's name was rejected: a name is a person's to choose.
