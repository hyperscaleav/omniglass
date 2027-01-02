A correlation rule can now name several events on each side, so one rule covers what took several.
Any event on one side pairs with any event on the other, and a grouped alarm shows which pair matched.
This is for admins who write their own rules.

<!-- omniglass-demo-clip -->
<!-- /omniglass-demo-clip -->

**Needs you:** nothing
**Risk:** medium: changes the rule API and rewrites saved rules on upgrade

BREAKING CHANGE: a correlation rule's `event` and `related_event` are now lists, and `same_port` moves from `relationship` to the entry for the component at the upstream end. Send each as a list, for example `"event": [{"sample_key": "signal-state"}]`. Saved rules are carried over by the upgrade.

Closes #4591

<details><summary>Details for reviewers</summary>

- **Scope:** API, CLI, MCP, storage, migration, the alarm page's "Grouped by" line, docs, ADR-4591. Not in: the rule form (#3759).
- **Surfaces:** create, update and preview take lists; a grouped alarm, a preview move and the `:correlation` answer carry `pair`.
- **Behavior:** shipped and saved rules are lists of one and choose as before. Each rule is unfolded into its pairs as the rules load. One link per event per rule for `related_to`.
- **Upgrade:** saved rules and earlier forms become lists; the audit log is left as written. An open grouped alarm gets a pair only where it matches what the alarm and its cause are about, and a cleared one gets none. Going back keeps the first entry of each list.
- **Limit:** one `when` is asked of every pair and cannot tell which event of a list happened (in the docs).
- **Audit:** the audit log records rule writes, which now hold the lists. It records nothing per grouping, so the issue's line about the audit log naming the pair is met only there.
- **List length:** no limit, which is the architect's decision. Preview time with every registered value on both sides (259 each, 67,081 pairs), on a 4-core machine: 1.7 s without a `when`, 2.5 s with one. 16 a side: about 50 ms. An evaluation round with a saved rule that long was not measured.
- **Speed:** a local benchmark against the base showed no significant change, with noise too wide to settle the 5% line. The long speed test runs separately.
- **Story:** the shipped "Switch port down" rule is switched off in the lab, since it covers the same pair and wins the tie as the older rule. The recorder's setup gained a `patch` verb for this.
- **Review:** a fresh review pass found a wrong pair written to old alarms, a slow walk over long lists, overlapping entries using up the `when` tries, and a docs page with the old shape. All fixed. The overlapping-entries fix has no test of its own: reaching it takes more than 50 candidate alarms.

**Tests**, run on this machine:

- Go shards `storage`, `devseed`, `bus`, `evalbench`: pass in full, unfiltered.
- Shard `rest`: one real failure (`TestRelatedEventsOverHTTP`, old shape), fixed and rerun with the correlation API tests: pass. Also failing here for this machine's reasons: the real-ICMP tests (no raw sockets) and the Dex sign-in test (image blocked).
- `test-web`: 9174 pass, 1 fails (`PollTest`), which also fails on the base branch without this change. `tsc`, `go vet`, migration check, docs lint: pass.
- `test-netadmin`: did not run, module download failed on a certificate error.

![The camera's alarm shows the rule and pair that grouped it](https://raw.githubusercontent.com/hyperscaleav/omniglass/471c9e199eddd2fde60e582d411580bcebe409a9/.github/screenshots/4591/alarm-grouped-by.png)

**check the quiet alarms below a removed relationship**

| | 500 items | 5000 items |
|---|---|---|
| whole path | 71.1 ms | 322.0 ms |
| most locks held | 74 | 74 |
| longest one transaction held its rows | 69.2 ms | 319.7 ms |

| Statement | Calls | Time | Compile time | Rows read (slowest run) | Pages per call | Rows returned | Per item |
|---|---|---|---|---|---|---|---|
| `with t as ( select t.*, o.root as old from unnest($1::uuid[], $2::text[], $3::text[], $4::...` | 1 to 1 | 75.7 ms | 0.0 ms | 10002 | 9946 to 76129 | 5000 |  |
| `with recursive cause(key, protocols, on_port, causes, effect) as (values ($1, array[$2]::t...` | 1 to 1 | 61.0 ms | 0.0 ms | 20139 | 1579 to 15586 | 10001 |  |
| `with recursive port_rule(id) as materialized ( select r.id from component_event_rule r whe...` | 1 to 1 | 58.3 ms | 0.0 ms | 30004 | 1595 to 15881 | 5000 |  |
| `insert into health_recompute_due (component_id) select unnest($1::uuid[])` | 1 to 1 | 8.4 ms | 0.0 ms | 0 | 1234 to 14831 | 5000 |  |
| `select coalesce((select version from correlation_rule_version), $1), coalesce(r.id::text, ...` | 1 to 1 | 0.1 ms | 0.0 ms | under 1 ms | 2 to 2 | 6 |  |
| `with due as ( select ctid as at, component_id, recheck_after is not null as last from alar...` | 1 to 1 | 0.1 ms | 0.0 ms | under 1 ms | 7 to 7 | 1 |  |
| `select events, related_events, "when" from correlation_rule where enabled and type = $1 an...` | 1 to 1 | 0.0 ms | 0.0 ms | under 1 ms | 1 to 1 | 0 |  |

5 more statements, all cheaper or only opening and closing transactions.

**link a new related event on each of many components**

| | 500 items | 5000 items |
|---|---|---|
| whole path | 105.7 ms | 368.8 ms |
| most locks held | 131 | 127 |
| longest one transaction held its rows | 102.7 ms | 138.4 ms |

| Statement | Calls | Time | Compile time | Rows read (slowest run) | Pages per call | Rows returned | Per item |
|---|---|---|---|---|---|---|---|
| `insert into related_candidate (event_id, received_at, event_type, sample_key, effect, inst...` | 1 to 5 | 148.0 ms | 0.0 ms | 2160 | 14798 to 33177 | 5000 |  |
| `insert into correlation_link as l (rule_id, rule_name, event_id, related_event_id, alarm_i...` | 1 to 3 | 113.0 ms | 0.0 ms | 20000 | 12694 to 46616 | 5000 |  |
| `with span as (select min(x.received_at) as lo, max(x.received_at) as hi from related_candi...` | 1 to 3 | 50.7 ms | 0.0 ms | 5000 | 9527 to 8515 | 5000 |  |
| `select coalesce((select version from correlation_rule_version), $1), coalesce((select max(...` | 1 to 5 | 0.3 ms | 0.0 ms | under 1 ms | 6 to 6 | 5 |  |
| `select r.id::text, r.name, coalesce(r.label, $1), r.description, r.events, r.related_event...` | 1 to 5 | 0.2 ms | 0.0 ms | under 1 ms | 1 to 1 | 5 |  |
| `insert into related_state (rules_version, event_id) values ($1, $2) on conflict (only_row)...` | 1 to 5 | 0.2 ms | 0.0 ms | under 1 ms | 4 to 4 | 5 |  |
| `select pg_advisory_xact_lock(hashtext($1))` | 1 to 5 | 0.1 ms | 0.0 ms | under 1 ms | 0 to 0 | 5 |  |
| `select exists (select $1 from correlation_rule where enabled and type = $2), exists (selec...` | 1 to 1 | 0.0 ms | 0.0 ms | under 1 ms | 2 to 2 | 1 |  |
| `select pg_current_xact_id()::text::bigint` | 1 to 1 | 0.0 ms | 0.0 ms | under 1 ms | 0 to 0 | 1 |  |

4 more statements, all cheaper or only opening and closing transactions.

</details>
