---
title: "A system page has a component's four tabs, and Uptime moves to Overview"
date: 2026-12-03
status: Accepted
summary: "Accepted: a system page has Overview, Telemetry, Timeline and Configure, the component page's four. Activity retires: its events and logs are Timeline lanes, its health history is the Timeline's Health lane, and Uptime with its 30-day strip moves to Overview, where a figure that ignores the range picker does not sit on a tab the picker governs. Overview's metrics grid retires into Telemetry, which lists the system's own values and offers no Alarm on this, since an alarm needs a component. The lab's system page load loses the metrics and samples reads Overview no longer makes."
refs: [3097, 3061, 3093, 3096, 2741, 1632]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [explore your fleet](/user-guide/basics/fleet/), [the visualization inventory](/contributing/visualization-inventory/)
- **Decision:** (#3097, the #3061 design.)
  1. **Four tabs.** A system page has Overview, Telemetry, Timeline and Configure, as a component page does
     (#3093). Activity is retired. The tab addresses `activity`, `history`, `events` and `logs` resolve
     to the Timeline and `data` to Telemetry (one map, `SYSTEM_LEGACY_TABS`), so an old link lands on
     the content that absorbed it.
  2. **Uptime is Overview's.** Uptime is the availability KPI over a fixed rolling 30 days (#2607), so it
     does not follow the range picker; it sits on Overview beside the strip of recorded edges it is
     measured from, both read from the current report the page already polls. The same record over the
     page's range is the Timeline's Health lane, which already carries the members and the alarms as
     lanes. The Activity tab's stretch list, its raise markers and its "other alarms" list retire with
     it: the Timeline's Alarms lane lists every alarm in the range and opens its history.
  3. **Telemetry lists the system's own values, and only those.** The component page's list on the
     system's metrics and properties reads (`owner="systems"`), with Last observed from `observed_at`
     (#3091). Aggregating the members' values is #3070. A system's row menu offers Source and History
     and never **Alarm on this**: an alarm is raised on a component.
  4. **Overview draws no chart.** The metrics grid retires as it did on a component (#3093): the same
     values in two renderings was the audit's finding. Telemetry lists them and the Timeline draws
     them as metric lanes.
  5. **The lab's system page load follows the page.** A cold open of the system page is Overview, which
     no longer reads the system's metrics or a samples read for each, so `SystemPageReads` (#1632)
     drops those three reads and `lab measure`'s system page figures cover the lighter page. A series
     of `system_page_ms` taken before this reads a heavier page than one taken after.
- **Context:** The Activity tab was the one system surface the range governed that a component does not
  have, and its history, events and logs each duplicated a lane the Timeline gained in #3096. Keeping
  Uptime on a tab the picker governs made a fixed 30-day number sit beside a ranged strip (ADR-2741
  split them with an amendment); on Overview the KPI and its record share one window.
- **Amends:** ADR-2741 (a system's Activity follows the page's range): Activity no longer exists, and the
  range governs the Timeline, Telemetry's picker and every tab but Configure; Uptime stays fixed.
- **Amended by [ADR-3069](/developer/architecture/decisions/adr-3069/):** decision 4 no longer holds for Overview's At a glance, which draws each starred value's Telemetry trend; and a cold open of the system page also reads the system's glance view (decision 5, as [ADR-3069.2](/developer/architecture/decisions/adr-3069-2/) has it).
- **Amended by [ADR-4036](/developer/architecture/decisions/adr-4036/):** a component has a fifth tab, Relationships. A system keeps the four.
