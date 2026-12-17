## skip-fingerprint-reads-less-than-the-rule (fixed; found by the review of #3696)

A pass that skips an owner when a fingerprint of its inputs has not moved, where the fingerprint
reads fewer inputs than the work it stands in for. The owner is marked due, the fingerprint matches,
and the change is thrown away. It looks right on the first run (no fingerprint is kept yet) and
wrong only after a quiet run or two, so a test that changes the input at once passes.

Found in the system rule skip: rules gained `members` and `unslotted`, which read every component
in the system, while the fingerprint still read only the components in slots. A fan in no slot went
from 20 to 40 degrees and `any(unslotted, #["temperature"] > 30)` opened no alarm until the
fingerprint ran out, 45 to 75 minutes later. The same print took the newest value of any
provenance, so a declared value could hide an observed one the rule reads.

Detection cue: a diff that gives a rule, a calc or a report a new thing to read, next to a
fingerprint, hash, version or "nothing changed" check that the diff does not touch. Write down each
input the work reads, and for each one name where the fingerprint holds it, or the durable mark that
turns the skip off.

Fix: read both from the same source (here `system_member`, with each member's slot), and pin every
input with a test that first runs enough quiet ticks to see a skip, then moves that one input and
wants the work done on the next tick. `TestNothingARuleReadsIsPassedOver` is the shape.
