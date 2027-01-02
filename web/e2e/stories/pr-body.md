When several components stop answering, Omniglass now says their upstream component lost power only when other connected components show it. When in doubt, the reason is Upstream down. Anyone writing a correlation rule can now ask what is upstream and downstream of a component, up to two steps out.

<!-- omniglass-demo-clip -->
[![A correlation rule reads what is connected](https://raw.githubusercontent.com/hyperscaleav/omniglass/7f58f44f1dfeba9aff3514431c8d6357eabb5464/web/e2e/stories/out/correlation-upstream/preview.webp)](https://raw.githubusercontent.com/hyperscaleav/omniglass/7f58f44f1dfeba9aff3514431c8d6357eabb5464/web/e2e/stories/out/correlation-upstream/correlation-upstream.mp4)

44 seconds. Click for the full video.
<!-- /omniglass-demo-clip -->

**Needs you:** run the long speed test against main before merging
**Risk:** medium, it changes which reason an alarm shows; a revert undoes it, with no migration

Closes #4578

<details><summary>Details for reviewers</summary>

- **Verdict:** ready-pending-your-call (the speed test).
- **What a rule can read:** each event's component has upstream and downstream, and under each what the connection carries (the connection catalog's names, plus power for AC and PoE). An entry has down, answers, has, and upstream and downstream once more. Reference and examples: the rules page and ADR 4578.
- **Shipped rules:** upstream-power-lost now needs what the cause powers to be down and another component on its network to answer. The new upstream-down is the fallback.
- **Tried and dropped:** two lists made only for the shipped rules (nothing else could be asked); "nothing it powers is up" (failed seven scenarios); "answers" without asking whether it stopped since (failed power coming back); a fallback with no condition (claimed a display that failed alone); power only when two or more are fed (failed three cases); rules bound to a PDU product (the issue rules it out).
- **Scope:** values of connected components are #4596; other renames are #4604.
- **Limits:** listed in ADR 4578. The main one: a PDU that powers one component, with a peer answering, reads that component's own failure as lost power if the PDU's network port goes dark at once.
- **Surfaces:** API and CLI accept the new names in a rule's condition; no route, field or command changes, and no console change.
- **Docs:** rules, alarms and actions, and expressions pages; glossary terms power, down, answers; ADR 4578, with notes on ADR 4174 and 4197.
- **Review:** an independent review found that putting connected components into a map hid the read, so a rule could claim on an unread list. Such a condition is now refused, with tests. No leak to a scoped reader was found.
- **Also changed:** the scoped reader's check no longer compiles its query (1.9 s to 0.19 s at 5,000 alarms). Two sentences from the review of #4607 are plainer.
- **Dev seed:** n/a, no new entity. **Audit:** no new mutation.
- **Tests:** vet, migration check and type check clean. Storage (three parts), API, correlate, rules, seed and web ran in full. Failures seen, none from this change: TestPruningADeletedEndpointsInstanceDropsItsLoss failed once and passed on rerun (#4611); TestSSOSignsInThroughARealDexProvider cannot pull its image here; one web test in PollTest failed (9175 passed), in a file this PR does not touch. Two ping tests and the net-admin tier cannot run here.

```
$ storage (3 parts, the failing part rerun)
ok   github.com/hyperscaleav/omniglass/internal/storage 861.167s
ok   github.com/hyperscaleav/omniglass/internal/storage/storagetest 23.890s
ok   github.com/hyperscaleav/omniglass/internal/storage/storagetest/accesspath 4.415s
ok   github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost 18.530s
ok   github.com/hyperscaleav/omniglass/internal/storage 793.302s
ok   github.com/hyperscaleav/omniglass/internal/storage 794.641s
$ web
Test Files  1 failed | 483 passed (484)
Tests  1 failed | 9175 passed | 4 skipped (9180)
```

Speed, a switch with 600 components and 40 PDUs going down (BenchmarkASwitchGoesDown, 6 alternating rounds on a shared container, medians):

| | main | this PR | paired change, median (range) |
|---|---|---|---|
| alarms open | 17.9 s | 19.3 s | +1.6% (-7 to +17) |
| alarms clear | 17.1 s | 18.6 s | +1.3% (-5 to +18) |
| first sweep | 12.0 ms | 15.1 ms | +23% (-7 to +45) |
| standing sweep | 11.3 ms | 14.2 ms | +18% (-7 to +45) |

The spread on this machine is too wide to prove a 5% limit either way. The sweeps cost about 3 ms more, which is the reasons being checked again.

**say which reasons a scoped reader is not told**

| | 500 items | 5000 items |
|---|---|---|
| whole path | 132.8 ms | 200.4 ms |
| most locks held | 28 | 28 |
| longest one transaction held its rows | 0.0 ms | 0.0 ms |

| Statement | Calls | Time | Compile time | Rows read (slowest run) | Pages per call | Rows returned | Per item |
|---|---|---|---|---|---|---|---|
| `with recursive vis(id) as ( select id from component where id = any($7::uuid[]) union all ...` | 1 to 1 | 137.7 ms | 0.0 ms | 60009 | 3616 to 35882 | 0 |  |
| `select coalesce(array_agg(name), '{}') from metric_type_in_effect() metric_type` | 2 to 2 | 0.3 ms | 0.0 ms | under 1 ms | 9 to 9 | 2 |  |
| `select name, data_type from property_type_in_effect() property_type` | 2 to 2 | 0.2 ms | 0.0 ms | under 1 ms | 7 to 7 | 162 |  |
| `with asked as (select correlation_rule_id as id from alarm where id = any($1::uuid[]) and ...` | 1 to 1 | 0.1 ms | 0.0 ms | under 1 ms | 1 to 1 | 2 |  |
3 more statements, all cheaper or only opening and closing transactions.

**check again the reasons of the alarms under one strip**

| | 500 items | 5000 items |
|---|---|---|
| whole path | 72.0 ms | 368.8 ms |
| most locks held | 137 | 137 |
| longest one transaction held its rows | 0.0 ms | 0.0 ms |

| Statement | Calls | Time | Compile time | Rows read (slowest run) | Pages per call | Rows returned | Per item |
|---|---|---|---|---|---|---|---|
| `with recursive cause(key, protocols, on_port, causes, effect) as (values ($1, array[$2]::t...` | 1 to 1 | 157.0 ms | 0.0 ms | 305120 | 4086 to 40639 | 10002 |  |
| `with path as materialized ( select * from unnest($1::bool[], $2::text[], $3::bool[], $4::t...` | 1 to 1 | 43.7 ms | 0.0 ms | 15019 | 3018 to 30069 | 5000 |  |
| `select a.id::text from unnest($1::uuid[], $2::interval[]) as r(id, within) join alarm a on...` | 1 to 1 | 8.4 ms | 0.0 ms | 10004 | 61 to 563 | 5000 |  |
| `select coalesce(array_agg(name), '{}') from metric_type_in_effect() metric_type` | 1 to 1 | 0.1 ms | 0.0 ms | under 1 ms | 9 to 9 | 1 |  |
| `select coalesce((select version from correlation_rule_version), $1), coalesce(r.id::text, ...` | 1 to 1 | 0.1 ms | 0.0 ms | under 1 ms | 2 to 2 | 7 |  |
| `select name, data_type from property_type_in_effect() property_type` | 1 to 1 | 0.1 ms | 0.0 ms | under 1 ms | 7 to 7 | 81 |  |
| `select set_config($1, current_setting($2), $3)` | 4 to 4 | 0.0 ms | 0.0 ms | under 1 ms | 0 to 0 | 4 |  |
| `select events, related_events, "when" from correlation_rule where enabled and type = $1 an...` | 1 to 1 | 0.0 ms | 0.0 ms | under 1 ms | 1 to 1 | 0 |  |
6 more statements, all cheaper or only opening and closing transactions.

</details>
