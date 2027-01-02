An outlet that is switched off now raises one alarm on the PDU when a component is plugged into it. A component on that outlet that stops answering is shown under that alarm. An operator sees the outlet as the cause instead of a list of lost components. A component on a battery is grouped only once the battery ran out.

<!-- omniglass-demo-clip -->
<!-- /omniglass-demo-clip -->

**Needs you:** publish the story video
**Risk:** medium, a new shipped rule runs on every outlet reading and can be switched off

Closes #4175

<details><summary>Details for reviewers</summary>

- **Scope:** one shipped event rule (outlet switched off) and two shipped correlation rules (no battery, within 10 minutes; battery at 10% or less, within 24 hours). One rule could not cover both, since the time limits differ. The "Also covers" item (stop polling behind an outlet that is off) is left out.
- **Choices:** the outlet alarm is average, like port link down, so a notification rule that asks for high only is told of neither the outlet alarm nor the high alarm it caused (#3108). A component with two supplies is still grouped in the 10 minutes after one of its outlets is switched off (#3637). Asking what else powers it would delay grouping until after people were told, so it is not asked.
- **Limits found in review:** a component behind a UPS that still runs is grouped under the switched off outlet feeding the UPS if it fails within the time limit. A component with two battery packs is never grouped by either outlet rule. Before the review fix, a two pack battery would have stopped the server starting.
- **Power cycles:** a cycle sent from Omniglass raises no outlet alarm while its hold runs. An outlet switched off from Omniglass raises the outlet alarm at once; the components behind it alarm after the 5 minute hold and are grouped then.
- **Cost per outlet reading:** the rule is evaluated on each one. No new statement: the read of which ports are connected now returns power cords too. The estimator puts component rule visits about 50% higher for the divisible conference standard, which the bench did not count (the test leaves this rule out of that comparison).
- **Cost at the moment of an alarm:** one read of commands sent to that outlet, as the outlet alarm is about to open. A shipped rule now reads battery charge, so each lost reachability alarm has its values saved as it opens, which was true before only with a user's own rule, and leaves one shared row lock on that alarm.
- **Proof:** storage tests for each acceptance criterion, including the 90 day case with a second supply; the lab test runs the first case end to end and passes.
- **Docs:** rules, alarms and actions, alarms page, ADR-4175, amendments to ADR-4411 and ADR-2927.
- **Screenshots:** the power cord hint, now naming a switched off outlet. ![power cord hint](https://raw.githubusercontent.com/hyperscaleav/omniglass/af9358dc221a8ea6fd2aeded2ab4a4f815d01c07/.github/screenshots/4175/power-cord-hint.png)
- **Docs screenshots:** the check fails on this machine for all 38 shots, sign in included, so it shows nothing about this change.

query-cost: none (the port read uses the same index for one more protocol; the command read uses the component and time indexes and runs only as an outlet alarm is about to open)

</details>
