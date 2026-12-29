# Visualization survey

This is the survey behind the dashboard canvas ([epic #1826](https://github.com/hyperscaleav/omniglass/issues/1826),
issue #1827): what the console draws today, so each surface can be rebuilt as a widget on the canvas
and nothing is left behind. It is a **point-in-time, hand-written survey** of `web/src/` at commit
`e953d9bf` (2026-11-15). It restates facts the code knows, so it goes stale as the console changes;
the widget library that epic #1826 builds replaces it, and until then a surface added after that
commit is not in it. Paths are relative to `web/src/`.

## How to read it

An **entry** is one place the console draws a visualization: one component mounted by one surface
(a page, or a blade that several pages host). Each carries six facts:

| Field | Meaning |
|---|---|
| Component | The component or function that draws it, with its file. |
| Pages | Every console route that shows it (SPA routes, not API routes, so a path parameter is written `<id>`). Blades (the stacked detail panels) are hosted by `Explore`, `LocationZoom`, `SystemZoom` and `ComponentLeaf` through `fleetRegistry`, so a blade entry lists those four routes. |
| Primitive | What it shows: `metric`, `property`, `event`, `log`, or `derived` (a count or health the server computed from those: the fleet view, the health read, the alarm read). |
| Source | The API read or helper that feeds it. |
| Live behavior | `poll N s` is a `refetchInterval`; `mount+focus` is `useRead`'s default (fetch on mount and again when the tab comes back into view, no interval); `static` is read once with focus refetch off; `live` refetches when the tab's one stream names a topic the read shows (`liveRead`, ADR-2731); `follows parent` means it draws what its host already fetched. |
| Widget | The widget in epic #1826's vocabulary (metric chart, sparkline row, metric card, property distribution, property timeline, event list, log list, timeline), or `new: <name>` where the vocabulary has nothing that fits. |

The poll constants, for reference: `LEAF_POLL_MS` 5 s and `LEAF_OUTPOST_POLL_MS` 10 s
(`lib/component_leaf.ts`), `SERIES_POLL_MS` 30 s (`lib/series.ts`), `ALARM_TIMELINE_POLL_MS` 5 s
(`lib/alarms.ts`), `INBOX_POLL_MS` 30 s (`lib/inbox.ts`), `SIDEBAR_POLL_MS` 10 s and
`PAGE_POLL_MS` 1 s (`lib/simulation.ts`), and 10 s in `RecentNotifications` and the three rule lists.

### What counts

Included: anything that shows a **state or a measurement** of a monitored thing, or a list of what
happened to it: charts, sparklines, figures and counts, health, severity, liveness and simulation
pills, state-over-time strips, tables whose cells carry those, and event, alarm, notification, audit
and log lists.

Excluded, because they state a fact about configuration, not about the fleet: origin chips
(`official` / `custom` / `overridden`), type and kind chips, tag and slot chips, `enabled` /
`disabled` and `active` / `paused` flags on rules, targets and subscriptions, tier and provenance
badges (`ProvenanceDot`, the Properties panel), the lab banner, and credential lists
(`SessionsList`). These recur on most admin pages; they are checked in the [page list](#every-page)
and not given entries.

## Charts and sparklines

`TimeseriesChart` (`components/TimeseriesChart.tsx`) is the only chart in the console, drawn from the
pure geometry in `lib/chart.ts`. Full mode is 640 by 170 with axes, crosshair and a min/max band over
the average line; spark mode is 160 by 36 with no chrome. Two pages draw it (below). The metric widgets (`components/widgets/`, #1831) use it too, with several series on one plot; no page places a widget yet.

| ID | Component | Pages | Primitive | Source | Live behavior | Widget |
|---|---|---|---|---|---|---|
| V01 | `TimeseriesChart spark` in the server panel `Row` (`pages/PlatformHealth.tsx`) | `/platform` | metric | `metricBuckets("components", server, key, 1 h, 60 s)` via `panelSeriesRequest` (`lib/platformhealth.ts`, `lib/series.ts`) | poll 30 s, only while the server's disclosure is open and the key is reported | sparkline row |
| V02 | `TimeseriesChart` full, the expanded panel row (`pages/PlatformHealth.tsx`) | `/platform` | metric | the same series query as V01 | poll 30 s, shares V01's query | metric chart |
| V03 | `MetricsGrid` card per metric, retired and deleted (#3098): the system Overview's grid moved into Telemetry (#3097), the component's with it (#3093), and a metric's chart is the Telemetry Trend (V08a) and the value drawer (V08b) | none | metric | none; `lib/metrics_grid.ts` keeps `gridWindow`, which the Trend's read uses | none | metric chart |

## Metric cards and figures

| ID | Component | Pages | Primitive | Source | Live behavior | Widget |
|---|---|---|---|---|---|---|
| V05 | `Header` `Fact` cards: platform health, version, up for (`pages/PlatformHealth.tsx`) | `/platform` | derived | `platformView` (`lib/platformhealth.ts`, `GET /views/platform`) | poll 5 s | metric card |
| V06 | `Stat` tiles: locations, open alarms, systems, collectors, platform health (`pages/Home.tsx`) | `/` | derived | `fleetView`, `listLocations`, `listOutposts`, `platformView` | mount+focus | metric card |
| V07 | `uptime-kpi` card, the availability KPI over a fixed rolling 30 days whatever the picker holds (`components/SystemDetail.tsx`, `lib/uptime.ts`) | `/systems/<id>`, its blade | derived | the current, unranged `systemHealth` read: its 30-day transitions and `carried_in` (`lib/health.ts`) | live: refetches on the `system:<id>` topic (ADR-2731) | metric card |
| V08 | `telemetry-tab` list on `FlatTable`, every value the component holds (own properties and metrics, each table or endpoint instance, each probe's state) with Last observed, grouped by key, instance, kind or none (`components/TelemetryTab.tsx`, `lib/telemetry.ts`, `lib/last_observed.ts`) | `/components/<id>?tab=telemetry` and `/systems/<id>?tab=telemetry` (a system's own values, #3097), their blades | metric, property | `effectiveProperties`, `effectiveMetrics`, `componentInstances` (the detail body's polled queries), and on a system `ownerProperties` and `systemMetrics`; `getReachability` through `probeRows` for the probe rows; `listDrivers` for each key's poll interval | on a component, poll 5 s through the body's queries; on a system, live: refetches on the `system:<id>` topic (ADR-2731) | metric card |
| V08a | the Telemetry list's Trend cell in a 16px box on the shared cursor: a metric's synced fluid `TimeseriesChart` sparkline, a property's `StateStrip` in `lib/state_palette` colours (steady grey, a busy band), a metric key's envelope, a property key's share over time; a hairline in every row, the hovered row's readout tooltip, the header's instant (`components/TelemetryTrend.tsx`, `lib/trends.ts`, `lib/telemetry_trends.ts`) | `/components/<id>?tab=telemetry`, its blade | metric, property | one `/views:run` over the page range: a metric binding at the range's step, a property binding of changes, for every key the list holds | live: refetches on the `component:<id>` topic (ADR-2731) | sparkline, timeline |
| V08b | the value drawer's `DrawerPlot`, opened from a Telemetry row or its History: a metric's line (or each instance's, or a median over a band) on a nice-step value axis, a property's strip, a property key's swimlanes under an All share row; a time axis, a snapping cursor shared by the drawer's charts, an instance highlight, and paged history tables (`components/ValueDrawer.tsx`, `components/DrawerPlot.tsx`, `lib/axis.ts`, `lib/plot_cursor.ts`, `lib/value_drawer.ts`) | `/components/<id>?tab=telemetry&value=<key>`, `/systems/<id>?tab=telemetry&value=<key>`, their blades | metric, property | a metric's raw samples on the series route (`metricSeriesRange`, paged by cursor to the range's start); a property's changes through one `/views:run` property binding over the drawer's range | live: refetches on the owner's topic (ADR-2731) | metric chart, timeline |
| V09 | `Count` per catalog row (`pages/CatalogOverview.tsx`) | `/catalog` | derived | each catalog's own list read, on the list page's query key | mount+focus | metric card |
| V10 | `explore-counts` line and the "need attention" chip, worded and counted by `lib/attention` over the rows its filter leaves, the same count Home's Need attention card reads (`components/OutlineWorkspace.tsx`) | `/explore`, `/locations/<id>`, `/systems/<id>` | derived | `fleetView`, plus `systemHealth` per troubled system (stale 30 s) | mount+focus | metric card |
| V11 | `InboxIndicator` unread count on the top bar (`components/InboxIndicator.tsx`) | every page in the shell | event | `useUnreadCount` (`lib/inbox.ts`) | poll 30 s, and at once when an entry is marked read | metric card |
| V12 | `RuleLive` tallies: firing, open, pending (`pages/Rules.tsx`) | `/event-rules` | derived | `listEventRules` | poll 10 s | metric card |
| V13 | `CalcLive` tallies: computed, pending, without inputs, failing (`pages/CalcRules.tsx`) | `/calc-rules` | derived | `listCalcRules` | poll 10 s | metric card |

## Status pills and health indicators

Every health surface wears a distinct hue and a glyph, so a state never rides on color alone.
`HealthBadge`, `SeverityBadge`, `SimStatusBadge`, `SessionPill` and `NotificationStatusPill` are the
component set; the surfaces below are where they are mounted.

| ID | Component | Pages | Primitive | Source | Live behavior | Widget |
|---|---|---|---|---|---|---|
| V14 | `HealthBadge` sm, header (`components/HealthBadge.tsx`, in `components/SystemDetail.tsx`) | `/systems/<id>`, its blade | derived | `systemHealth` | live: refetches on the `system:<id>` topic (ADR-2731) | new: health badge |
| V15 | `HealthBadge` sm, header (`components/ComponentDetail.tsx`) | `/components/<id>`, its blade | derived | the fleet view's recorded health | mount+focus | new: health badge |
| V16 | `HealthBadge` md, outpost rows xs, per-server disclosure with an "N open" badge (`pages/PlatformHealth.tsx`) | `/platform` | derived | `platformView` | poll 5 s | new: health badge |
| V17 | `HealthBadge` in the system, component and location detail bodies, page and blade alike (`components/SystemDetail.tsx`, `ComponentDetail.tsx`, `LocationDetail.tsx`, ADR-2423) | `/explore`, `/locations/<id>`, `/systems/<id>`, `/components/<id>` | derived | `fleetView`, `systemHealth`, `locationHealth` | mount+focus (health reads refetch off on focus when standalone) | new: health badge |
| V18 | `SystemSummary` card: health, since-line, why rows, slot text (`components/SystemSummary.tsx`) | `/locations/<id>` | derived | `fleetView`, `systemHealth` (stale 30 s) | mount+focus | new: system summary card |
| V19 | `HealthGlyph` and `HealthSlots`, the health counts on each outline row, packed left in severity order with no blank slots (`components/Outline.tsx`, `components/OutlineWorkspace.tsx`) | `/explore`, `/locations/<id>`, `/systems/<id>` | derived | `fleetView`, the health values the server recorded | mount+focus | new: health slots |
| V20 | `MemberRows` glyph and alarm text per member (`components/MemberRows.tsx`) | `/systems/<id>` | derived | `systemMembers` | live: refetches on the `system:<id>` topic (ADR-2731) | new: health badge |
| V21 | `OutpostTable`: liveness pill, `HealthBadge` xs, tinted figure cells, row tone (`pages/PlatformHealth.tsx`) | `/platform` | derived | `platformView` | poll 5 s | new: status table |
| V22 | `StatusPill` up / down / never, in the list and the outpost blade (`pages/Outposts.tsx`) | `/outposts` | derived | `listOutposts`, `nodeStatus` from `last_heartbeat_at` against the down window | mount+focus (the age is computed client-side) | new: status pill |
| V23 | `SimStatusBadge` and hit counters per row, plus `OutpostCard` connected and impairment pills (`pages/Simulation.tsx`, `components/SimStatusBadge.tsx`) | `/simulation` | derived | `getSimulation` (`lib/simulation.ts`) | poll 1 s | new: simulator status table |
| V24 | `SimulationSection` and `SimComponentDrawer` with `SimStatusBadge` (`components/SimulationSection.tsx`, `components/SimComponentDrawer.tsx`) | `/components/<id>`; `/simulation` (drawer) | derived | `getComponentSim` | poll 5 s (section), poll 2 s (drawer) | new: simulator status table |
| V25 | `PlatformSimulation` gap, protocol and device tables with reading and state badges (`pages/PlatformSimulation.tsx`) | `/platform` | derived | `platformSimulation`, `getSimulation` | poll 5 s, and the sidebar cadence for the fleet read | new: simulator status table |
| V26 | `ReachabilityPanel` row: `ReachLadder`, `SessionPill` and the responding / down / stale / unknown pill (`components/ReachabilityPanel.tsx`) | `/components/<id>` (Configure tab), blades on the four fleet routes | derived | `getReachability` (`lib/reachability.ts`) | mount+focus, refreshed by the host's poll of the same key | new: reachability ladder |
| V27 | `ReachLadder` and `SessionPill` in the Collection section (`components/ComponentDetail.tsx`) | `/components/<id>`, its blade | derived | `getReachability`; `getOutpost` per outpost | poll 5 s (reach), poll 10 s (outposts) | new: reachability ladder |
| V28 | `ReachLadder` and `SessionPill` in the endpoint blade (`components/endpointBlades.tsx`) | `/explore`, `/locations/<id>`, `/systems/<id>`, `/components/<id>` | derived | `getReachability` | poll 5 s | new: reachability ladder |
| V29 | `SlotsPanel` staffing badges: understaffed, short, spare, optional, down chips (`components/SlotsPanel.tsx`) | `/systems/<id>` (Configure tab), system blades | derived | `systemSlots`, `systemHealth` | mount+focus (focus refetch off) | new: slot staffing badges |
| V30 | `ReconciliationPanel` drift badge (`components/ReconciliationPanel.tsx`) | `/systems/<id>` and `/components/<id>` (Configure tab), blades | property | `ownerProperties` (`lib/properties.ts`) | mount+focus (focus refetch off) | new: drift badge |

## Timelines and state-over-time strips

`StateStrip` (`components/StateStrip.tsx`) over `lib/timeline` spans is the one state-over-time idiom.
A property's values draw in `lib/state_palette`: a value's colour is its position in the catalog's
declared values, three hues with no health meaning validated as a set on the dark surface, a fourth
value on at a quieter step, a steady value grey.

| ID | Component | Pages | Primitive | Source | Live behavior | Widget |
|---|---|---|---|---|---|---|
| V31 | `HealthHistory compact` beside the Uptime card, the 30-day strip of recorded transitions (`components/HealthHistory.tsx`, in `components/SystemDetail.tsx`; the stretch list and `alarm-marker-*` triangles retired with the Activity tab, #3097) | `/systems/<id>`, its blade (Overview) | event (recorded health transitions) | the current `systemHealth` transitions over a fixed 30 days, opened at its start with `carried_in` | live: refetches on the `system:<id>` topic (ADR-2731); the clock ticks every 5 s | timeline |
| V32 | `AvailabilityStrip`, up / down segments with an uptime figure (`components/ReachabilityPanel.tsx`) | `/components/<id>` (Configure tab), blades on the four fleet routes | event (reachability transitions) | `getReachability` history | mount+focus | timeline |
| V33 | `AlarmTimeline`, one alarm's lifecycle with kind chips and `NotificationStatusPill` (`components/AlarmTimeline.tsx`) | `/systems/<id>`, `/components/<id>`, `/event-rules`, blades and the Alarms panel on the four fleet routes | event | `alarmTimeline` (`lib/alarms.ts`) | poll 5 s, focus refetch off, only while expanded | timeline |
| V33a | `TimelineOverlay`: health spans (a folded Members group on a system, a labelled row per member), one span per alarm with its duration, picked property bands and metric lines, clustered event, log and command markers whose click opens the rows they stand for (a command as a `CommandItem`), on the shared cursor (`components/TimelineOverlay.tsx`, `lib/timeline_lanes.ts`, `lib/timeline_reads.ts`) | `/systems/<id>` and `/components/<id>`, their blades (Timeline tab) | event, property, metric | health `since`/`until` with `carried_in`, alarm lists `since`/`until`, `/views:run` events, logs and properties with `from`/`to`, commands `since`/`until`, `metricBucketsBetween` | a preset re-reads every 60 s; an absolute range reads once | timeline |

## Alarm, event and log lists

| ID | Component | Pages | Primitive | Source | Live behavior | Widget |
|---|---|---|---|---|---|---|
| V34 | `AlarmsBox` "Alarms": one line an alarm, what it caused folded under it (`AlarmRows`), the rest in a side panel (`AlarmDetail`: `AlarmActions`, `AlarmTimeline`) (`components/AlarmsBox.tsx`, on `components/SystemDetail.tsx`) | `/systems/<id>`, its blade | event | `systemHealth`, read through `alarmRows` (`lib/system_zoom.ts`) | live: refetches on the `system:<id>` topic (ADR-2731) | new: alarm list |
| V35 | `stretch-list` and "Other alarms" (`components/SystemDetail.tsx`), retired with the Activity tab (#3097): the Timeline's Alarms lane lists every alarm in the range | `/systems/<id>`, its blade (Timeline) | event | `systemHealth` | live: refetches on the `system:<id>` topic (ADR-2731) | new: alarm list |
| V36 | `AlarmsBox` "Alarms": one line an alarm, what it caused folded under it (`AlarmRows`), the rest in a side panel (`AlarmDetail`: `AlarmActions`, `AlarmTimeline`) (`components/AlarmsBox.tsx`, on `components/ComponentDetail.tsx`) | `/components/<id>`, its blade | event | `componentAlarmsRead` (`lib/alarms.ts`) | poll 5 s | new: alarm list |
| V37 | `AlarmsPanel`: grouped by severity, unacknowledged badge, `AlarmTimeline` (`components/AlarmsPanel.tsx`) | `/components/<id>` (Configure tab), component blades | event | `componentAlarms` | mount+focus (focus refetch off) | new: alarm list |
| V38 | Rule detail "Open alarms" and "Firing" lists with `SeverityBadge` and `AlarmTimeline` (`pages/Rules.tsx`) | `/event-rules` (blade) | event | `getRuleState` | poll 5 s | new: alarm list |
| V41 | `OccurrenceList` logs and events on a system, each row's source column naming the member that wrote it (retired from `components/SystemDetail.tsx` with the Activity tab, #3097: they are Timeline lanes) | `/systems/<id>`, its blade (Timeline) | log, event | `systemLogs`, `systemEvents` | poll 5 s, only while the tab is open | log list, event list |
| V43 | `OccurrenceList` "Self-logs", unfiltered (`pages/Outposts.tsx`) | `/outposts` (outpost blade) | log | `getOutpostLogs` | mount+focus | log list |
| V44 | Inbox list with the raised / cleared transition pill (`pages/Inbox.tsx`) | `/inbox` | event | `listInbox` (`lib/inbox.ts`) | mount+focus; the top-bar count (V11) polls 30 s | event list |
| V45 | `RecentNotifications` with `NotificationStatusPill` (`components/RecentNotifications.tsx`) | `/action-rules`, `/notification-targets` (blades) | event | `listRecentNotifications` | poll 10 s | event list |
| V46 | Audit log table with the verb badge and a before / after diff drawer (`pages/Audit.tsx`) | `/audit` | event | `listAuditLog` (`lib/audit.ts`), paged by cursor | mount+focus; loads older pages on demand | new: audit list |

## Other

| ID | Component | Pages | Primitive | Source | Live behavior | Widget |
|---|---|---|---|---|---|---|
| V48 | `PipelineFlow`, the "where work is lost" hop flow with a lane tab group and a per-hop loss figure (`components/PipelineFlow.tsx`) | `/platform` | derived (counts of metric, property, event and log samples per hop) | `view.pipeline` from `platformView` | follows parent (poll 5 s) | new: pipeline flow |
| V49 | `SystemMap`, the top-down room map with health-coloured markers (`components/SystemMap.tsx`, `lib/system_map.ts`) | `/systems/<id>` | derived | `systemMembers`, `layoutMarkers` | live: refetches on the `system:<id>` topic (ADR-2731) | new: floor map |
| V50 | The alarm queue: one line an alarm, what it caused folded under it (`AlarmRows`), with the component, its system or location, raised, cleared and lasted, ack (by whom) and snooze state, the rest in a side panel (`AlarmDetail`), with an Open, Cleared and All state read (`pages/Alarms.tsx`) | `/alarms` | event | `fleetAlarms` (`lib/alarms.ts`), the state read, paged by `page_token` | poll 5 s (the leaf cadence); an open alarm's duration ticks each second (`AlarmDuration`) | new: alarm queue |
| V51 | `RelationshipTree`: one tree of what a component or a system is joined to, or could be: pending links, unmatched records, what it is connected to, then each system with its linked components folded under it, with one Connection and one Status column and filter chips (`components/RelationshipTree.tsx`, `components/RelationshipsPanel.tsx`, `lib/relationship_tree.ts`) | `/components/<id>`, `/systems/<id>` | derived | `listSubjectRelationships` (`lib/relationships.ts`), `listDependencies` and `listProposals` (`lib/dependencies.ts`), `listApprovalsOn` (`lib/approvals.ts`), `listUnmatchedRecords` (`lib/service_records.ts`), the fleet view's health, `getReachability` | poll 5 s; relationships 30 s past 1,000 | new: relationship tree |

## Every page

Each of the 52 files under `pages/` is either a surface with entries or checked and without one.
The four fleet routes (`/explore`, `/locations/<id>`, `/systems/<id>`, `/components/<id>`) also host the
blade entries V17, V26, V28, V29, V30, V32, V33 and V37 through `fleetRegistry`; the rows below list
what each page draws itself.
"Config chips only" means the page shows only the excluded attribute chips described above.

| Page | Route | Result |
|---|---|---|
| `ActionRules.tsx` | `/action-rules` | V45 (the rule list's enabled flag is a config chip) |
| `Alarms.tsx` | `/alarms` | V50 |
| `Audit.tsx` | `/audit` | V46 |
| `CalcRules.tsx` | `/calc-rules` | V13 |
| `CatalogOverview.tsx` | `/catalog` | V09 |
| `CommandTypes.tsx` | `/command-types` | none checked: config chips only |
| `ComponentLeaf.tsx` (the body is `components/ComponentDetail.tsx`, also the component blade) | `/components/<id>` (via `Components.tsx`) | V08, V15, V24, V26, V27, V32, V33, V36, V37, V51 |
| `ComponentTypes.tsx` | `/component-types` | none checked: config chips only |
| `Components.tsx` | `/components/<id>` | wrapper: mounts `ComponentLeaf`, the add-a-component flow for `components/add`, or the create form for the create route (`components/create`, no leading slash) |
| `Drivers.tsx` | `/drivers` | none checked: config chips only |
| `EventTypes.tsx` | `/event-types` | none checked: config chips only |
| `Explore.tsx` | `/explore` | V10, V19 (blades only otherwise) |
| `Files.tsx` | `/files`, `/files/<id>` | none checked: config chips only (`Sensitive`, content type) |
| `FleetRedirect.tsx` | `/fleet`, `/locations`, `/systems`, `/components` | none checked: redirects to `/explore` |
| `GroupDetail.tsx` | `/user-groups` (blade) | none checked: member list with kind chips |
| `Groups.tsx` | `/user-groups` | none checked |
| `Home.tsx` | `/` | V06 |
| `Inbox.tsx` | `/inbox` | V44 |
| `LocationTypes.tsx` | `/location-types` | none checked: config chips only |
| `LocationZoom.tsx` (the body is `components/LocationDetail.tsx`, also the location blade) | `/locations/<id>` (via `Locations.tsx`) | V10, V18, V19 |
| `Locations.tsx` | `/locations/<id>` | wrapper: mounts `LocationZoom` |
| `Login.tsx` | `/login` | none checked: a form |
| `Metrics.tsx` | `/metrics` | none checked: config chips only (data type, origin) |
| `NotFound.tsx` | `*` | none checked: static page |
| `NotificationTargets.tsx` | `/notification-targets` | V45 (enabled flag and channels are config chips) |
| `Notifications.tsx` | `/notifications` | none checked: config chips only |
| `Outposts.tsx` | `/outposts` | V22, V43 |
| `PlatformHealth.tsx` | `/platform` | V01, V02, V05, V16, V21, V25, V48 |
| `PlatformSimulation.tsx` | embedded in `/platform` | V25 |
| `Products.tsx` | `/products` | none checked: config chips only |
| `Profile.tsx` | `/profile` | none checked: credential lists and permission chips |
| `Properties.tsx` | `/properties` | none checked: config chips only (data type, origin) |
| `RoleDetail.tsx` | `/roles` (blade) | none checked: permission list |
| `Roles.tsx` | `/roles` | none checked |
| `Rules.tsx` | `/event-rules` | V12, V33, V38 |
| `SecretTypes.tsx` | `/secret-types` | none checked: config chips only |
| `Secrets.tsx` | `/secrets` | none checked: config chips only |
| `Settings.tsx` | `/settings` | none checked: effective and lock chips are config |
| `SeverityLevels.tsx` | `/severity-levels` | none checked: `SeverityBadge` here previews a configured level's look, not an alarm's state |
| `Simulation.tsx` | `/simulation` | V23, V24 (drawer) |
| `Standards.tsx` | `/standards` | none checked: config chips only |
| `Subscriptions.tsx` | `/profile/subscriptions` | none checked: `SeverityBadge` on the preview of what a draft subscription would match, and the active / paused flag, are config |
| `SystemTypes.tsx` | `/system-types` | none checked: config chips only |
| `SystemZoom.tsx` (the body is `components/SystemDetail.tsx`, also the system blade) | `/systems/<id>` (via `Systems.tsx`) | V03, V07, V14, V20, V29, V30, V31, V33, V34, V35, V39, V41, V49 |
| `Systems.tsx` | `/systems/<id>` | wrapper: mounts `SystemZoom` |
| `Tags.tsx` | `/tags` | none checked: config chips only |
| `Templates.tsx` | `/templates` | none checked: config chips only |
| `UserDetail.tsx` | `/users` (blade) | none checked: user kind chips and grants |
| `Users.tsx` | `/users` | none checked: config chips only |
| `Variables.tsx` | `/variables` | none checked: config chips only |
| `Vendors.tsx` | `/vendors` | none checked: config chips only |

## What the survey shows

- **One chart, two pages.** `TimeseriesChart` backs every chart and sparkline, on `/platform` and
  `/systems/<id>` only, and only for `metric` buckets. `lib/series.ts` also exports `metricSeries`
  (raw samples), `propertySeries` and `propertyBuckets`, and no page calls them: the property
  distribution and property timeline widgets have **no existing call site** to migrate, and the
  `step` mode the chart supports for them is unused today.
- **A component has no history.** `/components/<id>` shows the latest value of each metric (V08) and
  never a chart or sparkline, though the series endpoints take `components` as an owner (V01 already
  charts a component's metrics on `/platform`).
- **Liveness is uneven.** Entries on `/platform` poll every 5 s and their series every 30 s; on
  `/systems/<id>` the health, slots, members and alarms follow the tab's live stream (ADR-2731) while
  its series still poll every 30 s and its events and logs every 5 s. The Home tiles (V06), the outline counts
  (V10, V19) and the Inbox list (V44) read on mount and on focus only, so they go stale on a wall
  display. A widget library that owns its refresh cadence closes this gap.
- **Health surfaces are the long tail.** Fourteen entries are a health, severity or liveness pill in
  a different frame (V14 to V22, V26 to V30); they share `HealthBadge`, `SeverityBadge` and the
  `VERDICT_HUE` glyph vocabulary, so the new widgets they need are one family, not fourteen.

## Widget types

Deduplicated by widget, with the number of call sites (entries above; the 51 entries sum to 51). A `new:` row is a widget the
epic's vocabulary does not yet name; the count says how much of the console it would carry.

| Widget | Call sites | Entries |
|---|---|---|
| metric card | 9 | V05, V06, V07, V08, V09, V10, V11, V12, V13 |
| event list | 3 | V41, V44, V45 |
| log list | 2 | V41, V43 |
| timeline | 4 | V31, V32, V33, V33a |
| sparkline row | 1 | V01 |
| metric chart | 2 | V02, V03 |
| property distribution | 0 | none (`propertyBuckets` exists and is unused) |
| property timeline | 0 | none (`propertySeries` exists and is unused) |
| new: health badge | 5 | V14, V15, V16, V17, V20 |
| new: alarm list | 5 | V34, V35, V36, V37, V38 |
| new: reachability ladder | 3 | V26, V27, V28 |
| new: simulator status table | 3 | V23, V24, V25 |
| new: status table | 1 | V21 |
| new: status pill | 1 | V22 |
| new: system summary card | 1 | V18 |
| new: health slots | 1 | V19 |
| new: slot staffing badges | 1 | V29 |
| new: drift badge | 1 | V30 |
| new: audit list | 1 | V46 |
| new: pipeline flow | 1 | V48 |
| new: floor map | 1 | V49 |
| new: alarm queue | 1 | V50 |
| new: relationship tree | 1 | V51 |
