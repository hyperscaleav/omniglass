---
title: "An instance names the row, its observer is its source, and a missing row ends after its table's expiry"
date: 2026-11-28
status: Accepted
summary: "`instance` names which value of a key on one owner a row is (a port, an outlet, a channel, or empty for the owner's own value), and the observer of an observed value is named in `source`, which the property lane now keys on as the metric lane does. Plain driver values move to the empty instance by a one-time backfill. A table row's instance is its declared name, else its row index. A row is live while complete reads see it, missing since T after one complete read without it (a failed or capped read changes nothing and marks the table stale), and ended after its table's expiry (7 days after last observed by default), by an audited operator end, or when its endpoint or table goes away; a returning row resumes its series. An alarm on a missing instance is held and annotated and clears with a reason when the instance ends. Owner-level reads, reconciliation and settlement count live instances only. The row caps, duplicate names, the SNMP name column, command addressing and identity with instance on one poll are current-best. Amends ADR-0456 points 2 and 3 and ADR-1282's source stamp"
refs: [2877, 456, 1282, 1252, 2853, 1386, 2608, 1217]
---

- **Date:** 2026-11-28 | **Status:** Accepted | **Pages:** [metrics and properties](/concepts/telemetry/properties/), [alarms and actions](/concepts/health-and-alarms/alarms-actions/), [commands](/concepts/telemetry/commands/)
- **Decision:** (#2877, the architect's rulings of 2026-11-28 on the research proposal.) Points marked
  *ruled* are the architect's; points marked *current-best* are this record's recommendation, settled
  by the review of this record before any build, and open to change in it. The
  pages carry it behind design fences until the epic's slices land; the observer half of points 1 and
  6 (`source` keyed and read as the observer, the push lane's check on `source`) is built (#2884),
  and so are point 2 with its backfill (#2885), point 4's static instance (#1252), point 3's
JSON table read with the live state of its rows and point 11's refusal (#2886), and point 3's SNMP
walk with point 7's per-read row cap (#2853), and point 4's lifecycle with point 7's per-owner cap
and retention (#2887), and point 5's held alarm and its clear on the instance's end (#2888), and
point 9's declared instance param with its settlement on the named instance from any endpoint
(#2890), with a command on a missing instance settling on live readings alone (decided
2026-11-29 under #2890), and point 10's backfill and retirement of the outlet types (#2891), and
the Consequences' instance read and console instance table (#2889).
  1. **An instance names the row; its observer is its `source`** (ruled). `instance` says which value
     of one key on one owner a row is: a port, an outlet, a channel, a static suffix
     (`fan-speed[intake]`, #1252), or empty for the owner's own value. The observer of an observed
     value is named in `source`, never in `instance`: the endpoint whose task collected it on the node
     lane, `<conduit component>/<endpoint>` for a value a conduit fans out (ADR-1282, now the general
     rule rather than its exception), the endpoint a webhook or a push arrives for. The property lane
     keys an observed series' transition guard and latest read on `source` as well, as the metric
     lane already keys its series rows, so two observers of one row never overwrite each other.
     This amends ADR-0456 point 2 (the observed stamper) and ADR-1282's `source` stamp. *Current-best:*
     a probe key (`icmp-reachable`, `tcp-connect-time`) keeps its endpoint as its instance, since its
     value is about the endpoint rather than observed by it, and the push lane's check that a named
     instance is an endpoint of its owner becomes a check on `source`. **Amended (#2884, as built):** the
     check holds a source that names a transport (one claiming an endpoint of the owner, which an
     endpoint is named by) to an endpoint the owner has, and lets a source naming no transport land:
     a push sender's own name (`webex-cloud`) is how the lane has always named a cloud observer, and
     liveness keeps such a source live, so refusing it would break every such sender for nothing.
     Until #2885 moves plain values to the empty instance, liveness also keeps ADR-0456's test of an
     instance naming a transport, which is what a probe key's endpoint-named instance needs after it,
     and the push lane still refuses an instance naming a transport the owner has no endpoint of, so
     it never lands a row no read shows; any other instance lands.
  2. **Plain driver values move to the empty instance** (ruled). An un-instanced driver emit lands at
     the empty instance with its endpoint in `source`, so the empty instance is the component's value
     everywhere and `source` says who saw it. A one-time data migration rewrites today's
     endpoint-named observed instances, with alarm keys and rules following (Consequences).
     **Amended (#2885, as built, the architect's ruling of 2026-11-29 on #2877):** no production
     installs exist, so the migration (`20261129014821`) carries history and rebuilds derived state
     rather than merging it. Each observed non-probe series a component holds at an instance naming a
     transport is rewritten in place to the empty instance with that endpoint in `source` where its
     source was empty or named an endpoint; a pushed row whose source is the sender's own name
     (`webex-cloud`) keeps it, the sender being its observer (the architect's ruling of 2026-11-29),
     so it stays live and two senders stay two series; metric series
     the rewrite lands on one key fold onto the lowest, their samples, declared rows, trend hours and
     blocks kept. A rule alarm open on a moved series closes with the reason "re-keyed by ADR-2877",
     audited as the platform, its firings and streaks go, and the rule raises afresh on the new key at
     the next sample; closed alarms keep their keys, and the boot recomputes the health a closed alarm
     held. With the move, an instance naming a transport is live only on a probe key, and the push
     lane refuses one on any other key. The rule evaluator gains the `source` binding and judges each
     observer of an instance on its own series, reducing worst-case (any observer firing holds the
     instance firing), so alarms stay keyed by instance as the Consequences have them; a reconciliation
     names its `is`'s observer beside its instance (`is_source`), and the metrics read names its shown
     sample's (`source`). **Amended (#2877, as built):** the reduction alone hid what each observer saw,
     so an endpoint's page lost a value another endpoint of its component read more recently. Where some
     instance has more than one live observer, the metrics read and the reconciliation also list
     `observers`, each live observer's latest of each live instance (`instance`, `source`, `value`,
     `ts`, `endpoint`), newest first; the shown value and `is` stay the reductions.
  3. **A table row's instance is its declared name** (ruled): a declared column of the same row,
     else the row index. *Current-best:* an SNMP driver declares the column (the shipped IF-MIB
     drivers declare `ifName`, never `ifDescr`, which vendors repeat, or `ifAlias`, which is operator
     text and better collected as its own property), and a PDU's outlets are named by their outlet
     index, which is physical, its operator-editable name riding as a property of the instance. A
     name that changes is a new instance: the old one goes missing and the new one is live, with no
     rename inference. A row whose name column is empty falls back to its index, with a fault.
     **Amended (#2886, as built):** a JSON records poll with no identity is a table on its own
     component, its row named by `instance: { jsonpath: <field> }` on the poll, else by its 0-based
     index in the read (a JSON array's own numbering). A declared name that is missing, empty, out of
     an identity value's bounds or a transport's name falls back to the index, one fault counting the
     rows. A complete read is one that reached its records and was not capped; an emit that faults
     on a row, an empty name and a duplicate do not make it incomplete, since the row was still seen.
     The outpost sends a complete read's rows in its task group's `table_read`, and the server keeps
     which rows each table's latest complete read saw (`table_read`, `table_instance`, the reads
     ordered by their arrival, since the outpost lane lands a publisher's batches in order and an
     outpost's clock may run ahead); a row is live while that read saw it and its poll still reads
     records with no identity emitting the key (driverEmitsSQL). A row the read lacks keeps its last
     observed time, which #2887 grows into missing and ended. A listener's records still need an
     identity: a pushed message is no complete read of a table.
     **Amended (#2853, as built):** an snmp poll reads a table by `walk`, the column OIDs of one table,
     each walked by GETBULK to the end of its subtree; a row is named by `instance: { oid: <column> }`,
     a column of the walk, else by its OID index (the suffix after its column), through the one namer
     a JSON table's rows take, so the fallback, the fault and point 8's `<name>#<index>` (the OID
     index) are the same. A complete walk is one that reached the end of every column: a walk past its
     row cap or the poll's timeout, or one the agent refused or erred on, says nothing of which rows
     exist. A `get` beside the `walk` is a second read in the same task, each landing or faulting on its
     own, and one endpoint's walks run one at a time. The walk counts as a table in liveness beside a
     records poll with no identity.
     **Amended (#2892, as built):** the first shipped IF-MIB driver, the PoE switch's, declares
     `ifName` as its name column, walked beside columns of ifTable and the vendor's arc joined by the
     port's index, so a port's instance is `ge3`; the driver contract names each served row by the
     same column, read from the agent apart from the collector.
  4. **Lifecycle** (ruled). A table instance is **live** while complete reads of its table see it. One
     complete read without it makes it **missing since T**, T that read's time; its last observed time
     is the read before. A failed, faulted or capped read changes no instance: it marks the table
     stale under the no-data design (#2608), since not seeing the switch is not port 7 being gone. A
     missing instance **ends** when its table's expiry passes (per table, default 7 days after last
     observed), when an operator ends it early (audited), or when its endpoint or its table goes away
     (the endpoint deleted, or the driver no longer reading the table, #1217's rule carried over). A
     row that returns, missing or ended, resumes its series under the same instance, its history
     continuous. *Current-best:* a static instance (`name[instance]`) is live while its driver's spec
     emits it and ends when the spec stops; it is never missing, and a static OID that answers no
     such instance is a fault on that emit. **Amended (#2887, as built):** missing since is the
     arrival of the first complete read without the row. A failed, faulted or capped read is the
     group that carries its task's collection-failed and no table read; #2608 has built no staleness
     to reuse, so the table carries its own (`table_read.stale_since`, from the first such read until
     the next complete one). The expiry is the table poll's `expiry`, a minute to a year, 7 days when
     absent, and a sweep every minute ends each missing row past it, stamping the expiry's instant
     (a sweep rather than an evaluation on read, since #2888 and retention act on the end), and every
     row of a table its driver no longer reads (`table_gone`). Deleting the endpoint removes its
     tables' rows with it, as #2886 made them; their series' alarms are #2888's to clear on that
     delete. The operator end is `POST /components/{name}/instances/{instance}:end`, ending every row
     of the instance on the component's endpoints, gated by `component:update`, scoped as a property
     write, audited on the component (`end_instance`); ending an ended instance is a no-op, and a
     later complete read that sees the row makes it live again. **Amended (#1252, as built):** the suffix is parsed once at
     the spec's write, one grammar for every emit of every poll and listener (a command binding has
     no emits): it splits at the last `[`, a `]` must end it, the bare name and the instance are
     non-empty and bracket-free, and an instance naming a transport is refused, since an endpoint is
     an observer (point 1). The catalog is held to the bare name, the bake carries the instance, and
     the outpost and the webhook receiver send it in the wire's `instance`. Liveness asks the driver
     about the row's instance: the empty instance is live while the spec emits the bare key, any
     other while it emits `key[instance]`, so a spec emitting only the bare key keeps no suffixed
     instance live. A function with an `identity` refuses a suffix, since its records fan out to each
     owner's own value (point 11's refusal carried to the static case). The webhook receiver had
     still stamped its endpoint as every emit's instance, which liveness reads as no value of a
     non-probe key; it now stamps the authored instance, else the empty one, its endpoint the source.
     An emit that locates nothing (a static OID with no such instance) faults naming the suffixed
     emit (`fan-speed[intake]`), as any emit that does not locate does.
  5. **Alarms on a missing instance** (ruled). An open alarm on an instance that goes missing is held
     and annotated ("instance missing since 14:02"), never resolved by the absence, since an outlet
     that vanished while off is often the fault. When the instance ends, its firings end and the
     alarm clears with a reason: expired, ended by an operator, or its endpoint or table gone.
     **Amended (#2888, as built):** the hold is derived, not stored: an open rule alarm on a named
     instance is held while a row of it on the component's endpoints is missing and none is live, the
     alarm read carrying `instance_missing_since` (the earliest missing time), so it lifts the moment
     the row returns. The timeline's annotation is a `hold` audit row on the alarm from the platform,
     written by the complete read that made it missing, and a `resume` when the row returns; the alarm
     row is not written, so the hold takes no lock a raise or clear contends on. An instance ends
     when every row of it on the component has ended; the expiry sweep then releases each rule held
     there (its firing, its streak, its alarm cleared), the clear's audit row carrying the end's reason
     (`expired`, `operator`, `table_gone`) and the timeline's sentence, and it also catches up a
     release a crash cut off. An operator's `:end` releases its instance after its commit, audited as
     the operator. Deleting an endpoint releases, in its transaction, the series it alone observed
     (a live sample of its, a probe key's instance naming it, or a row of its tables), with the reason
     `endpoint_gone`, its rules taken FOR UPDATE as a rule write takes them; a series another observer
     still speaks for is re-judged by that observer, and a series whose instance is missing elsewhere
     is never released, by this or by the boot heal of a retired series.
  6. **Reads count live instances** (ruled, ADR-0456 point 3 carried forward). An owner-level read,
     reconciliation's `is` and settlement reduce over live instances only; a missing or ended
     instance's series stays readable on its own. Liveness no longer infers the observer from the
     instance: an observed series is live when its `source` names an endpoint the owner still has
     whose driver still emits the key, and, for a table instance, when its row is live. A
     conduit-fanned value (ADR-1282) has a `source` of `<conduit>/<endpoint>`, an endpoint the
     conduit holds, not the owner, so it is tested separately: live while that conduit endpoint
     exists, its driver still emits the key, and the conduit's binding for the owner still exists.
     This amends ADR-0456 point 3.
  7. **Caps** (current-best). A per-read row cap, 10,000 rows by default and 100,000 at most (the
     figures pagination already holds), and a per-owner cap of 4,096 instances per key, live and
     missing together. Each is a named fault, never a silent truncation: the rows read before the cap
     land, and past the per-owner cap a new instance is refused and counted while existing ones keep
     landing. Ended instances stop costing: retention drops an ended instance's series rows once
     their samples are pruned, since nothing deletes a series row today and a churning table would
     otherwise grow without bound. **Amended (#2853, as built):** an snmp walk declares its row cap as
     `max_rows` (the figures above), held per column, so a walk stops reading a column at the cap and
     faults naming it (`max_rows`), the rows read before it landing and no table read made; a JSON
     table's read keeps the cap it had (2048 unpaged, a paged poll's `max_records`).
     **Amended (#2887, as built):** the per-owner cap counts, per key a read's poll emits, the
     instances not ended of every table on the component's endpoints emitting it; a complete read's
     new rows past it are left out before they land (no instance, no series, each sample counted
     `refused-instance`) and the read carries a collection-failed naming `max_instances`, told when
     the refused rows change. Retention is a `table_instance` lane of the existing pass, at the longer
     of the metric and property windows: an ended row goes with its observed property rows and metric
     series once the metric window has pruned their raw samples, their trend hours and blocks going
     with them (the trend window is two years and blocks have no prune, so waiting on either would
     keep an ended row for years or for ever).
  8. **Duplicate row names** (current-best). Two rows sharing a name in one read land as
     `<name>#<index>`, deterministic while the collision lasts, and the read records a fault naming
     the duplicate. The read stays complete, so a permanent collision neither stops rows from ending
     nor hides.
  9. **Commands address an instance through a declared parameter** (current-best). A command type
     declares which parameter carries the instance (the PDU's `outlet`), so `outlet-off` for outlet 3
     opens an intended `outlet-state` at instance `3` and settles against the observed `outlet-state`
     at `3` from whichever endpoint reads it: the PDU is read over snmp and switched over http.
     **Amended (#2890, as built):** the declaration is `command_type.instance_param`, a param the
     type's `params_schema` declares and requires, typed a string or an integer (an instance is one
     name); the create, the merged-row patch and the seed refuse any other. An issue of such a type
     takes its instance from that param alone, an integer as its digits, and refuses an `instance`
     sent beside it, so the command, its caused event and its intended value sit at that instance and
     settlement reads that instance's observed series from any source (the existing named-instance
     path). The seeded `outlet-off` and `outlet-on` declare `outlet`; they stay fire-and-forget until
     #2891 gives them `outlet-state` to settle on. **A command on a missing instance** (the
     architect's ruling of 2026-11-29 under #2890, of the three offered: refuse it, hold it, or issue
     it and judge it on live evidence alone): it is issued and delivered, never refused or held, and
     a named instance counts toward settlement only while it is live (point 6), its newest live
     reading from any observer read through the liveness test the owner-level reads apply, so a
     missing or ended row's last reading settles nothing. Past its window, and at once for a zero
     window, it times out, its reason naming the instance and since when it is missing (the alarm
     hold's spelling, "instance 3 missing since 2026-11-29 14:02 UTC"), or when it ended. Refusing
     would block the switch that may be the remedy (point 5's outlet that vanished while off), and a
     held command could wait on a row that returns only once it runs. **Amended (#4253):** when the
     component refuses the command, it fails at once instead, the reason still naming the absence
     ([ADR-4253](/developer/architecture/decisions/adr-4253/)).
  10. **The PDU's outlets** (ruled). The four `outlet-N-state` types are backfilled to `outlet-state`
      instances and retired. **Amended (#2891, as built):** the PDU driver walks its outlet table's
      state column with no declared name column, so an outlet is named by its OID index, its
      number. #2885 had already moved the outlet series to the empty instance, so the migration
      (`20261129154749`) moves every row of a shipped `outlet-N-state`, of any provenance, to
      `outlet-state` at `N`, its source kept (a row still at an endpoint-named instance #2885 did not
      move takes that endpoint as its source), writing `outlet-state` itself where the old types
      exist (the boot seed runs after the migrations). A rule reading an old type no operator type
      of that name shadows, in any of the three catalogs, reads `outlet-state` with its criteria wrapped as
      `instance == "N" && (...)`, a short form lowered first and one that does not lower left for
      the judge to hold; its open alarms close with point 2's reason, its firings and streaks go.
      Each old type is then deleted where nothing references it, else kept; a calc rule reading one
      keeps it but is not carried over, its input having no instance to hold (superseded by the #2905
      amendment at the end of this point, which carries calc rules over too). **Amended (the
      architect's rulings of 2026-11-29 under #2891, as built):** a command type says where its
      intended value comes from: `value_param`, the param that carries it, or `intended_value`, one
      value every issue opens (a fixed command), exclusive, each needing a target and held to the
      target's schema on every write (a patch on its merged row), and a body value beside either is a
      422. A disruptive type's `disruptive_when` (`{param, in}`) makes it hold only for issues whose
      param is one of the values. `outlet-off` and `outlet-on` are dropped outright for one
      `set-outlet` (`outlet` its instance param, `state` its value param, target `outlet-state`, a
      90 s window, holding on `off` and never on `on`), by a one-time migration (`20261129164424`)
      rewriting every issued command of either to it with the state it switched to, audited, then
      deleting the two types, except where an operator's own driver still binds one, which keeps it
      and its commands; no reconcile-and-delete carve-out. A settle delay
      (`settle_after_seconds`) counts an observation only once a complete table read confirms the
      instance at or after issue plus it (`table_instance.last_observed_at`, stamped on arrival),
      option A of the ruling, since a property is stored only when it changes; it is refused on a
      target no driver reads as a table, where settlement is unchanged. A `value_map` maps a value
      param's value to the value it intends, one it must be seen passing through since issue, and
      its own delay: `set-outlet`'s `reboot` intends `on` through `off` after 10 s (the simulated
      PDU's cycle is 5 s) and holds like `off`. A command with a through value never settles on an
      old matching reading; past its window it times out naming what was missing. The delay and the
      through value an issue takes are stamped on its command. A delay needs an `instance_param`,
      only a read of a table emitting the target confirms it, a through row counts when written
      after the command's intended row (the database's order, not the outpost's clock) or when it is the
      value the instance held at issue (a reboot of an outlet already off, which writes no new off), a driver
      edit or delete that would leave a custom type's delayed target unread as a table is refused,
      and an outlet type kept for an operator's driver becomes theirs (local, not official). **A
      settle watch** (the architect's ruling of 2026-11-29 under #2891): a delivered command with a
      target and a window carries each task that emits its target on the component's endpoints on
      the delivering outpost, which the outpost reads every second (never below the poll's
      `min_interval`, a new optional poll field no slower than its schedule) until issue plus the
      window, beside its own cadence, one watch per task shared by the commands that ask (the later
      end, the faster interval), one due per task so a watch read never doubles a scheduled one; a
      slot that comes while a watch read runs is read as it ends, never skipped, and a held or
      refused poll waits for its gate. The watches of a pull are read in one statement.
      The reads land through the normal batch as complete reads, so confirmation and the through
      check are unchanged and the shipped 30 s walk sees the 5 s reboot's off. The outpost learns
      nothing of settlement, so a watch reads to its end. **Amended (#2905, as built):** a calc
      rule's input may name an `instance`, and then reads that one instance of its key on an owner
      (its newest observed or calculated value, stale after an hour like any other; a windowed
      input, its samples there; on a system, each member's value there). An empty instance is not
      the plain value alone but every instance, as an input always read, so no stored rule changes
      what it computes; a key is read once per instance per rule. A one-time migration
      (`20261202200100`) then rewrites every calc input on a shipped `outlet-N-state` to
      `outlet-state` at `N`, alias and position kept, bumps each rule's version, audits it as the
      platform, rebuilds its state and marks, and deletes each old type nothing else names, so a
      calc rule is carried as an event rule was and no longer keeps an old type alive.
  11. **Identity and instance on one records poll** (current-best). A records poll with an `identity`
      fans out as ADR-1282 has it; one with an `instance` and no identity is a table on its own
      component. A poll carrying both is refused in this epic.
      **Amended (#2865):** a poll carrying both is accepted, as an identified table: each record
      fans out to its owner and lands at its row's instance there, rows named within their owner,
      no complete read accounted (so its rows are not tracked missing or ended and take no expiry:
      a row a read stops listing holds its last value while the poll emits the key and the binding
      stands); an emit's static `name[instance]` suffix on an identified poll stays refused. See
      [ADR-2865](/developer/architecture/decisions/adr-2865/).
- **Context:** ADR-0456 gave `instance` one meaning but stamped an observed value with its observer,
  because nothing yet named a row and the endpoint was the only discriminator in play. So on the node
  lane today `instance` and `source` carry the same fact (`laneInstance` and `laneSource` in
  `internal/bus/consumer.go`), and almost every observed series is instanced `snmp`, `http` or
  `telnet`. The original design in #1 (`fe1434031`, the architecture page that held the instance
  dimension then) had it the other way: `instance` discriminated co-existing values of one key on one
  owner ("three fan speeds on a switch, per-port counters, per-channel audio levels") and a separate
  `source` said which sensor or path produced a value. A table read (#2877) needs the row named, and
  qualifying the row by its endpoint (`snmp/3`) fails on the first real case: the PDU is read over
  snmp and switched over http, so a command for outlet 3 would have to name the transport that
  happens to read it, settlement would look where nothing is observed, and every rule, pin and API
  path naming an instance would rename the day a collector moves from snmp to an http API. Returning
  to the original split, row in `instance` and observer in `source`, keeps one name per row on every
  surface, and keying the property lane on `source` keeps ADR-0456's guarantee that two observers
  never overwrite each other by another column. Liveness had to be restated with it: ADR-0456 judged
  an instance by whether it named a live endpoint, which a row name cannot answer, and age cannot be
  the test because a transition-only property carries an old `ts`. A complete table read is a
  statement of every row that exists, so membership is the test. Last, no path ends a firing when its
  instance stops being live: a firing ends on a clearing sample, a rule disable, delete or selector
  narrow, a component leaving the selection, or the boot heal of a series left with no sample
  (`internal/storage/rule_eval.go`), so a deleted endpoint's open alarm stays open today. Ending an
  instance is that missing path.
- **Prior art:** Zabbix low-level discovery is the model. A discovery rule returns the entities it
  found, and prototypes stamp out one item per entity; an entity a *successful* discovery no longer
  returns becomes a lost resource, while a failed discovery marks nothing lost. A lost resource is
  kept for a configurable period and then removed with its history, and one rediscovered in time is
  the same item again. Missing here is Zabbix's lost, the table's expiry is its removal period, and
  there is no separate disable step because omniglass never polls an item: a missing row is simply
  absent from the next read. Zabbix holds a lost item's problems rather than resolving them, the
  choice point 5 makes. Prometheus marks a series stale the moment a scrape omits it and a failed
  scrape marks the whole target stale, so an alert on a vanished series resolves, the foot-gun point 5
  avoids. LibreNMS keeps a port missing from a successful poll as deleted, with its history, until a
  purge, and lets a device key ports by `ifIndex` or `ifName` because ifIndex renumbers on many
  agents, the reason point 3 prefers a declared column. In the repo, the unbound-identity and
  unclaimed-source inboxes already say what a gone thing costs (a count, first and last heard, a
  bound, an age-out at seven days unheard, and a sentence saying how long it is kept); the instance
  lifecycle reuses that vocabulary and its seven days.
- **Consequences:**
  - **The backfill**, one forward-only data migration: every observed series instanced by an
    endpoint's name moves to the empty instance with that endpoint in `source` (property rows, and on
    the metric lane the narrow `metric_series` dimension rows, not the samples); probe keys stay
    endpoint-instanced. The PDU's `outlet-N-state` series on instance `snmp` move to `outlet-state`
    at instance `N`. Alarm dedup keys, streaks and firings keyed `rule:<uuid>:<endpoint>` follow
    their series (to the empty instance, or to `:N` for the outlets), and rules naming
    `outlet-N-state` are rewritten to `outlet-state` with `instance == "N"`. Two endpoints firing one
    rule on one component today hold two alarms that the move would key alike, so the backfill must
    say which survives; the build slice settles it (#2885: neither, every open alarm on a moved series
    closes and its rule raises afresh, point 2's amendment). Both the retired catalog names and the changed
    meaning of `instance` are a BREAKING CHANGE.
  - **The rule criteria** bind `instance` as which value of the key, no longer the sample's endpoint,
    and gain a `source` binding naming the observer (current-best), so a rule written against
    `instance == "http"` is rewritten to `source == "http"` by the same migration.
  - **The property lane** keys an observed series on `(type, owner, instance, provenance, source)`,
    and readers that reduce across instances reduce across instance and source perspectives with the
    same rules (worst-case for `is`, any-agrees for settlement, newest for display).
  - **The API reads** (current-best names): a current-value read's per-instance entries gain
    `presence` (`live`, `missing`, `ended`), `last_observed_at` and `missing_since`, and the read adds
    `missing_count` beside `instance_count`. An operator ends an instance early through an audited
    `:end` on it, gated as the component's update.
  - **The console** shows a key with more than one instance as an instance table (instance, value,
    presence, last observed, a sparkline), missing rows dimmed at the bottom with the sentence the
    inboxes use ("Missing since 14:02. Ends 7 days after last observed unless it returns."), ended
    rows behind a filter. **Amended (#2889, as built):** the per-instance read is its own route,
    `GET /components/{name}/instances` (`?key=` for one key), gated by `component:read` and scoped as
    the property reads, on both lanes, rather than entries on the property read; it lists each key
    read from a table or declared with static instances (`static`, an emit named `key[instance]`),
    every live and missing instance with its value,
    its observers, `last_observed_at`, `missing_since`, its table's expiry and `ends_at`, and each
    table's `stale_since`. **Ended instances are left out** of the read and the table, not put behind
    a filter (the slice's scope, #2889): an ended row is gone from the component and its history stays
    on the samples reads. The table sits on the component's Overview with a sparkline per row, the
    key leaving the identity and vitals cards and the Metrics charts, and an operator with `component:update` ends a missing
    row from it through a confirm. An alarm rule's editor names one instance of the key on a watched
    component, its criteria stored `instance == "N" && (...)`, point 10's spelling. **Which keys are
    tables** (the architect's ruling of 2026-11-29 under #2889, narrowing "a key with more than one
    instance"): only a key read as a table (a records or walk poll) or declared with static instances
    is drawn as an instance table; a probe key's per-endpoint instances and the self-monitoring
    components' per-route metrics stay in Vitals, spread by endpoint as #1020 built it. **Amended (#2889,
    the architect's rulings of 2026-11-29 on #2910):** the console draws **one table per table read**,
    not one per key: the keys one poll emits (a static key: the poll declaring it) are one table, a row
    per instance and a column per key, each row of a several-column table opening in place to its
    keys' sparklines. A poll may declare `row`, the noun one row is (a lowercase word of at most 20
    letters, on a poll that names rows), exposed on the instance read as each key's `polls[].row`; the
    console names the first column, the counts, the confirm and the rule editor's field by it, and says
    "Instance" when none is declared. The operator action reads **Remove** ("its history stays, and it
    returns if the device reports it again"), and the route is a soft delete, `DELETE
    /components/{name}/instances/{instance}`, following the alarm clear (`DELETE
    /components/{name}/alarms/{id}`, which keeps its row) for consistency with the API's AIP standard
    methods; it replaces `POST .../{instance}:end`, which shipped in no release and goes with no alias.
    The lifecycle keeps its words: the row's presence becomes `ended`, its reason `operator`, audited as
    `end_instance`. **Amended (#2889, the architect's rulings of 2026-11-30 on #2910):**
    operator removal is **per table read**: the delete takes `endpoint` and `poll` (both or neither) and
    with them ends only that table read's row, releasing only the alarms held on the keys that table
    emits; without them it ends the row in every table of the component, as point 4 built it, for the
    API and CLI. The console always sends its table's reads. An alarm's hold and release read only the
    rows of the tables whose polls emit its rule's key, so a row of another table that shares the
    instance's name neither holds nor releases it. A missing row's sentence is "Missing since 14:02.
    Leaves the list <when> unless it returns.", the expiry said once, in the table's footer. A command's instance
    param is checked at issue against the rows its target's table read holds, live or missing (an
    unknown or ended row is a 422 naming the rows; before the first complete read nothing is
    refused), so no params schema bounds an instance by a fixed range: `set-outlet`'s 1 to 4 is gone.
- **Amended (#3357):** the clear of an expired instance writes no audit row. The expiry sweep releases it with
  an empty actor, so only an operator's `:end` is audited, as the operator. The end's reason (`expired`,
  `operator`, `table_gone`) rides the clear event and the alarm's `cleared_reason`
  ([ADR-3357](/developer/architecture/decisions/adr-3357/)). Old rows stay.
- **Amended (#3633):** the conduit's binding in point 6 is now a relationship (manages, or schedules for a
  booking service). A value a service reported through one of its endpoints is live while that endpoint
  exists, its driver still emits the key, and the service has a live relationship to the owner. A record the service
  pushed names no endpoint, so it is live while that relationship is.
