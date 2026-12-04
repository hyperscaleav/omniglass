---
title: Explore your fleet
description: "Explore: every location in the fleet as one outline, and the detail view for each system, with its location as context."
sidebar:
  label: Explore the fleet
  order: 2
  badge:
    text: Partial
    variant: note
screenshots:
  # The component is reached the way an operator reaches it: from the
  # degraded Hall's view (the headquarters' auditorium, where the training
  # scene unplugs the DSP) through its Why to the component the alarm names.
  # The dispatch walk, exactly.
  - id: fleet-component
    path: /web/systems/hq-auditorium-1
    steps:
      - action: click
        selector: "[data-testid=alarm-strip] button"
      # The alarm now opens the component's blade (#799); Expand promotes the
      # walk to the component view this shot teaches.
      - action: click
        selector: "aside[data-blade] button[aria-label=Expand]"
    alt: "A component's view: the health with its since-line, why, what it is, the systems it serves with its slot in each, collection, and its dependencies."
    # The since-line and the alarm ages count from the capture's own clock.
    #
    # A mask is painted at the size of what it resolves to, and a since-line
    # or an age changes width with the clock (#773, #1081), so no mask on this
    # page names the text alone. The header row is masked whole
    # (`xpath=ancestor::div[1]`, stretched to its card) because the standard and
    # the size follow the since-line on the same line and move when it does.
    # The alarm's controls follow its age the same way, and their buttons cast
    # a shadow below the row's own box, so the Why card is masked whole: a row
    # mask left that sliver live, moving with the age (#2117). The summary
    # card declares a box instead, since its since line ends its row.
    mask:
      - "[data-testid=since-line] >> xpath=ancestor::div[1]"
      - "[data-testid=leaf-alarms]"
  # The conference room's power conditioner is the world's worked dependency
  # example (#2915): the rack's PDU feeds the room outlet by outlet, and each
  # outlet is a power dependency the seed records on what it feeds. Reached
  # from its system, since the room also holds the sign that shares it.
  - id: fleet-component-dependencies
    path: /web/systems/hq-divisible-conference-1
    steps:
      - action: click
        selector: "button:has([data-label]:text-is('Power Device'))"
      - action: click
        selector: "aside[data-blade] button[aria-label=Expand]"
      - action: wait
        selector: "[data-testid=dep-downstream]"
    alt: "A power conditioner's view with its Dependencies card: nothing upstream, and seven downstream components it powers, each on the outlet that feeds it (the displays, the video bar and the codec on outlet 1, the DSP and the control processor on outlet 2, the amplifier on outlet 3) with its health."
    # The docs lab collects nothing, so the conditioner has no since-line or
    # alarm age, and nothing on the page moves with the clock.
  - id: fleet-configure
    path: /web/systems/hq-huddle-room-1?tab=configure
    alt: "A sole system's Configure tab: the room's own form first (identity, type, parent, properties, tags, its own Edit), then the system's (identity with the label pen and the name precheck, classification, slots, properties, tags)."
    mask:
      - "[data-testid=since-line] >> xpath=ancestor::div[1]"
  - id: fleet-system
    path: /web/systems/hq-huddle-room-1
    alt: "A system's view: the location as a card of context, the system's header (health, since, standard, size), then Overview: its components as rows naming each one's slot, slots grouped only where they say something."
    # The since-line ages with the capture. Overview ends with the Uptime card
    # and its 30-day strip (#3097), which count from the lab's own clock.
    mask:
      - "[data-testid=since-line] >> xpath=ancestor::div[1]"
      - "[data-testid=uptime-section]"
  # The training room's standard declares the richest layout: displays,
  # speakers, ceiling microphones and cameras. The map sits below its
  # components, so the hover brings it into the frame.
  - id: fleet-map
    path: /web/systems/hq-training-room-1
    steps:
      - action: hover
        selector: "[data-testid=system-map]"
    alt: "The map inside Overview: the standard's declared layout rendered top-down, one marker per slot position, each the type icon of the component holding it, in its health colour, with its label under it."
    # The header's since-line ages with the capture.
    mask:
      - "[data-testid=since-line] >> xpath=ancestor::div[1]"
      - "[data-testid=uptime-section]"
  # The Hall (the headquarters' auditorium) carries the fleet's live
  # high-severity alarm, so the Timeline has something real to say. Its
  # room holds that one system, so the room's address lands on it.
  - id: fleet-history
    path: /web/locations/hq-tower-1-01
    steps:
      - action: click
        selector: "role=tab[name='Timeline']"
      - action: wait
        selector: "[data-testid=timeline-health-row]"
    alt: "A system's Timeline: its health across the range, a Members group folded under it, every alarm raised as its own bar, and the picked lanes, events, log lines and commands on the one axis."
    # Every lane's marks sit at their share of the range, which runs to the
    # capture's own now, so the lanes are masked whole.
    mask:
      - "[data-testid=since-line] >> xpath=ancestor::div[1]"
      - "[data-testid=timeline-tab]"
  - id: fleet-data
    path: /web/systems/hq-training-room-1?tab=telemetry
    # The training scene lands the training room's worked series on its
    # members with no outpost (its people counter's count, its control
    # processor's temperature), and the room rules compute the room's own
    # from them, so the list holds a value once the server's first calc tick
    # has run.
    steps:
      - action: wait
        selector: "[data-testid=telemetry-tab] [data-testid^=key-row-]"
        message: the training room system holds no value of its own
    alt: "A system's Telemetry tab: every value the system holds itself in one list, each with its kind, name and unit, its current value and when it was last observed; its row menu offers the source and the history, and no alarm."
    # The since-line ages with the capture, and so does each value's age.
    mask:
      - "[data-testid=since-line] >> xpath=ancestor::div[1]"
      - "[data-testid=telemetry-tab] table"
  - id: fleet-location
    path: /web/locations/hq
    alt: "A campus holding no system of its own: its card with its type, health, since-when and tags, its tabs, and the outline of what is beneath it, counted by systems."
    # The header's since line ages with the capture (#2423): its box is
    # declared and pinned, as the blade's is (#2827), so the clock never moves
    # the baseline and the tag pill after it holds still.
    mask:
      - selector: "[data-testid=since-line]"
        width: 240
        pin: true
  # A room holding two systems keeps a view of its own: a brief card per
  # system. The headquarters' divisible conference room holds its AV system
  # and the wayfinding sign that shares it (ds55's shares_room_with).
  - id: fleet-location-systems
    path: /web/locations/hq-tower-12-01
    alt: "A room holding two systems, the conference room's AV and the sign that shares it: its card, then a brief card per system with its health, standard and size, each opening that system's view."
    # Each card's since line ages with the capture. The mask DECLARES its
    # box (`width`): painted at the since span's top-left, as tall as the span
    # and 208px wide, whatever the line reads. A mask on the span alone is the
    # size of its text, and the text moves with the clock (`fmtTime` prints
    # a short absolute, "Nov 23, 01:56 PM", whose width follows the month name and
    # the day's digits; the age reads 9s or 17s; the Time component's relative
    # "4m ago" counts the same way), so the box moved with it (#1081). The card's header row holds still (the grid
    # track pins its width, and the since line always wraps to its second
    # line) but also holds the system's name and health, which the baseline
    # keeps gating. The widest line a capture renders ("since May 28, 12:59 AM
    # · 59m") is 186px in the console's face; a line wider than 208px fails
    # the capture by name.
    mask:
      - selector: "[data-testid=since-line]"
        width: 240
        pin: true
      - selector: "[data-testid=summary-since]"
        width: 208
  # Opened down to one room so the shot shows every rule at once: folded
  # chains, contents lines, health counts, and a location wearing its system
  # with the components beneath it.
  - id: fleet
    path: /web/explore
    steps:
      # The branch office holds one building, and each of its floors one
      # room, so both chains fold to a row.
      - action: click
        selector: "role=button[name='Expand Main in Branch Office 01']"
      - action: click
        selector: "role=button[name=/^Expand Huddle( in .*)?$/]"
    alt: "Explore: the outline of locations, Branch Office 01 and its one building, Main, folded into one row and opened down to Floor 1 / Huddle, the huddle room folded with its floor, which wears its system with the components beneath it; every collapsed location says what it holds and counts its systems by health."
walkthroughs:
  - id: find-and-fix-a-location
  - id: add-a-dependency
---

The fleet has one door in the sidebar: **Explore**. It is an outline of every location you
can read, nested the way your own tree is nested, with each system on the location where it
sits and each component beneath its system. From any row you open a side panel, and from
the panel the **detail view** at the entity's own address. The old `/fleet`, `/locations`,
`/systems` and `/components` addresses all land on Explore.

## Explore

::screenshot{#fleet}

Explore opens with only the top-level locations showing, every row collapsed, so the first
screen is the whole fleet in a handful of lines. You open what you want to look into.

**A location wears its system.** An operator thinks of a location that holds one system as that
system, so a location where one system sits shows that system on its own row: the **Standard** column names the
[standard](/admin/standards/) it conforms to, and **Health** its health. Open it and
the system's components are directly beneath, each with its product and health, and a
component's active alarm reads in the **Detail** column. A location holding two systems lists a
row per system, with its components under each, and counts them in its own **Detail** (**2 systems, 4 components**), never in the Standard column. A component two systems share appears under
both, marked **also in** the other; a component in no system sits directly under its location.

**A collapsed row says what it holds.** The Detail column counts what is inside in your
catalog's own words (**2 buildings, 1 floor**, **19 components**, **Empty**), and the Health
column counts the systems beneath it by health, each with its count and packed to the left in
that order (healthy, incomplete, degraded, outage), so a lone warning is the first thing in the
column, never a gap and then a glyph. A row whose system has nothing in its slots reads **no components yet**, never Empty: **Empty** means no system lives there, and a system whose last component was deleted stays on its row (a row holding several systems lists it under its own header with the same words). Opening that system, in its page or its drawer, shows what a system and a slot are and offers **Add component** (the create form with this system filled in) and **Start from a standard** (the Configure tab, where the standard is chosen). A long Detail wraps to a second line and carries a
tooltip with the whole of it. Healthy is a muted green and each kind of trouble wears its full colour, so a
red count stands out down the page without being read. The counts include everything beneath the row, so a
collapsed branch cannot hide an outage. They are counts rather than one worst-case colour
because at any real failure rate almost every large location holds one fault somewhere, and a
worst-wins light would be red everywhere and say nothing.

**A chain of one folds.** A location whose only content is one child location folds into it:
**Branch Office 01 / Main** (the branch office and its one building) is one row rather than two levels to click through, and so is **Floor 1 / Huddle** (a floor and its one room). Its
**+** offers each location it joins, so adding a sibling under the outer one is the same click
as adding a child under the inner one.

None of this knows the shipped type names. The shipped location types are defaults,
and a fleet of plots, sectors and coordinates, or any hierarchy your
[location types](/admin/location-types/) allow, nests, folds and counts by the same
rules and is described in its own words.

**Placed nowhere you can see** collects what has no location on the page: a system at a
location your grants do not reach, and a component created with no system and no location.
Nothing disappears because its location is out of view. The one exception is the reserved
**platform** system that holds Omniglass's own parts (its servers and outposts): it is placed
nowhere by design and cannot be moved, so Explore leaves it out rather than list it as a system
nobody placed. Its health is on the Platform page.

### Moving around

- A row's chevron opens it, and **Alt**-click opens its whole branch. Clicking the row itself
  opens its side panel: a location holding one system opens that system, any other place the
  location, a component itself. The panel's **Expand** opens the detail view.
- From the keyboard, the arrows move up and down, Right opens a row and Left closes it or
  moves to its parent, `*` opens the whole branch, Enter or Space opens the side panel, and
  `+` opens the row's add menu.
- What you have opened is remembered in this browser, so coming back lands where you left off.
- On a narrow window the columns give way in order, **Standard or product**, then **Type**,
  then **Detail**, so the name and its health always fit. A folded row's outer path shortens
  before the location's own name does, and at the narrowest it steps aside (hover the name for
  the whole path).

### Finding one thing

The bar above the outline is a **chip filter**. Type a field name, then an operator, then a
value; each commit becomes a chip.

- Within one chip, several values are **OR** (match any); across chips, the filters are
  **AND** (match all). Click a chip's operator to cycle it, its value to re-edit it, and the
  **x** to remove it.
- A bare term matches a name, or any fragment of the path above it, so typing a location's
  name finds everything in it. `health:`, `type:`, `standard:`, `product:` and
  `path:` narrow precisely.
- Every [tag](/architecture/tags/) in use is a field too: choose the tag's key, then a value,
  to match its **effective** value (a component matches a tag it inherits from its system or
  location, not only one set on it directly). **is set** and **is absent** take no value and
  find the rows that carry the tag at all, or lack it.

The list narrows **as you type**, before Enter; **Enter** pins what you typed as a chip.
While a filter is on, the outline becomes a flat list of matches, each with the path above
it. On a match, **Enter** shows it in the tree, opened down to it and selected, with the filter
cleared; **Space** or a click opens its side panel. The counts line's **need attention** is
itself the filter: it keeps what is in outage, degraded or incomplete, and it is the same
health chip the bar shows. Its words are what it counts (**2 systems, 3 components need
attention**) and its number is the number of rows pressing it leaves, from one count that
Home's **Need attention** card reads too, so the two cannot disagree. The chip keeps its amber
dot while pressed.

What the filter bar does **not** offer is a location facet. Filtering on live state (a
health, a standard, a type, a name) is exploring; naming the part of your fleet to include
is choosing a scope, which is a different job.

The address carries what you were looking at. `?chips=` carries the filter, so a link hands
somebody exactly the matches you saw, and `?node=` reveals one row: a location, system or
component by its id, or by a name that names exactly one thing, so `?node=hq-huddle-room-1`
lands on the system Huddle 1 at the headquarters, opened down to it and selected.

**Create where you stand.** A row's **+**, or **New** above the outline, offers a location,
a system or a component: the same create [form](/operator/entities/), with the
placement already filled in, or the same thing [from a template](/operator/templates/). It offers a location only where your location types let one
sit, and only what you hold the create permission for.

Everything on the page is already filtered to [your scope](#scope). Health values here are a
glance; monitoring lives on the detail views.

:::design[Target design, tracked in #1833 and #1830]
A **dashboard** owns a chosen part of the fleet: a grid of widgets you drag and resize (#1833), each
reading through one scoped binding that streams its live tail (#1830). Choosing a scope is the
dashboard's job, which is why the outline's filter has no location facet.
:::

## One view per system

Omniglass monitors **systems**. A location is a folder and its facts; a component is a piece of
a system. So the fleet has one detail view per system, and a location does not have a second,
thinner view of its own: a location holding exactly one system (most of them) opens **as
that system**. Its address lands there, and so does the panel's Expand.

::screenshot{#fleet-system}

The view reads top-down:

- **The location card**: where the system sits, as context. It names the location's type in your
  catalog's words and its tags, and **Location details** opens the location's own panel (its
  form, its Edit) without leaving the view. The view is titled by the location, so the card
  does not name it again, and the breadcrumb ends at the location's parent: the location is named
  once. The breadcrumb's **Explore** goes back up to where you were: the outline, opened down
  to this row and selected.
- **The system card**: the health and **since when** (the last recorded change and its
  age), the standard it is built to, how many components it holds, and slot arithmetic only
  while hardware is missing. Each fact is said once; there is no counts line above it.
- **Four tabs**, the same four a component has. **Overview** is the system itself, with its **Uptime**.
  **Telemetry** lists the values the system holds itself. **Timeline** is what happened to it, in order.
  **Configure** is the [form](/operator/entities/) that edits it in place. An old link to the retired
  **Activity** tab (or to its history, events or logs) opens the Timeline, and one to the old data tab opens
  Telemetry.

A location holding a system and locations beneath it lists those locations under the system, as the
outline rooted there.

The system's view refreshes on its own while it is open, every 5 seconds: its health, **Why**,
the slots and who is staffing them, each component's health light and its Uptime, and on **Telemetry**
and **Timeline** what they list. A component going down shows up as the system's new
health and the alarm in Why without a reload, and every age on the page (since when, how long an
alarm has been raised) keeps counting. It reads only this system and its members, never the whole
fleet, and stops while the browser tab is hidden.

A system's label is its location's by default, so a location and its one system read as one name. A location
holding several systems names each one's kind ("Lobby Meeting", "Lobby Signage"),
and a system with no location reads its kind. Type your own label and it stays yours.

## A location's own view

A location holding no system (one that only holds other locations) or more than one keeps a view of
its own. Its card is the subject, with its own **Overview** and **Configure** tabs.

::screenshot{#fleet-location}

Overview lists what is beneath the location as the outline rooted there: the same columns,
contents lines, health counts, chip filter, **need attention** and **+** as Explore, counted
over this subtree. A location holding two or more systems shows a brief card per system first
(health, since when, standard, size, why), each opening that system's view.

::screenshot{#fleet-location-systems}

A location holding one system has no view of its own even to be configured: its location is
configured on the system's **Configure** tab, in a **Location** section with its own Edit, so the
location and its system are one page. An address asking to configure such a location lands there (`?edit=1` on the
location becomes `?tab=configure&edit=location` on its system).

## Overview: why, then the components

Cause before arithmetic:

- **Why** leads, worst first: severity, message, the down component (click it to open its
  panel), the slot it impairs, and how long it has been raised.
- **Components** follow, as rows in the outline's idiom: the component, the **slot** it
  fills, its product, the alarm behind a red light, and its health (healthy a muted green,
  trouble in its own colour). Click a row to open its panel.
- **Slot chrome appears only where it says something a column cannot.** A slot that wants
  more than one occupant, is short, or is unstaffed heads a group with its arithmetic ("1
  of 2, 1 spare") and its occupants beneath; a seat nobody staffs draws as an **empty
  slot**. A down occupant still holds its seat: that is a failure the alarms explain, not a
  gap.
- **A deployed system fills every slot**, so slot arithmetic appears only while hardware is
  missing. An unstaffed slot reads **incomplete** (a commissioning gap); a short staffed
  slot reads the impact it declared. Same arithmetic, different cause.
- The build a system did not choose never renders; choices are the standard editor's
  vocabulary, not an operator's.
- A shared component is marked **also in** the other system; a member filling no slot reads
  **not in a slot**, a normal state, and the system names those members with the way to place them.
  Its open alarms are on the **Why** strip with every other member's, marked **not in a slot**, and
  they do not move the system's health: only a slot does.

## Overview: the map and the data

A standard may declare the system's physical layout (a meeting space, a stage, a vehicle, whatever
the system occupies): where each slot position sits, top-down. Every
system built to that standard draws the **map** inside Overview, under the components:
one marker per declared position. A staffed position shows the component's type icon in
its health colour (green, amber, red, as in the Health column) with the component's label
under it; hover or focus a marker for its slot, product, health and any alarm, and click it to
open its panel. A dashed ring is a position nobody staffs, labelled with its slot.

The map is cropped to the positions the system holds (#2465): a system with a few members shows a
small map around them rather than the whole room with most of it empty, and a system spread across
the room shows the whole room.

The map redraws to the width it has. A label never runs past the edge of the map: a marker
near a side hangs its label inward, one near the bottom puts it above its icon, and a phone
anchors sooner than a desktop because the same position is fewer pixels from the edge. Where
two labels would overprint, the later one moves to the other side of its icon, and when
nothing is clear it collapses to the icon alone; hover or focus it for the same label, slot
and health as any other marker.

::screenshot{#fleet-map}

## Telemetry: the values the system holds

**Telemetry** lists every value the system holds itself, in the same list a component's Telemetry
uses: a property (a state it is in) or a metric (a measurement, such as a room's temperature a rule
computes from its members), each with its unit, its current value and when it was last observed.
Group it by key, by instance or by kind, filter it by kind or by name, and open a row's menu for its
**Source** (where the value came from) or its **History**, which opens the
[value's drawer](#a-values-drawer), as clicking the row does. A system's menu
offers no **Alarm on this**: an alarm is raised on a component. A system's Telemetry holds only its own values; its members'
values are on each member's page.

::screenshot{#fleet-data}

The **time range** at the end of the tab rail sets one window for every section of every tab
except Configure and Overview's Uptime: the last 1 hour, 6 hours, 24 hours, 7 days or
30 days, each sliding to now, or a custom range with a fixed start and end in your local time. With
no range picked, every tab opens on the last 24 hours, so switching tabs never changes the window;
the picker shows the window the tab reads. Pick a range on any tab and it holds on every tab. The range is part of the
address (`?range=7d`, or `?from=` and `?to=` for a custom range), so a link you copy opens on
the same window for whoever follows it, and an address with a range it cannot read opens on the
default rather than failing. A custom range is read through the [views](/architecture/views/)
read, so it is offered only to a caller who holds `view:read`; a preset needs only the
system's own read. A link carrying a custom range, opened by someone without `view:read`, shows each
tab's default and says why. A system's panel over another page keeps a range of its own: it opens on
the page's, and a pick in the panel leaves the page's address alone.

## Uptime

**Uptime** sits at the end of Overview: the availability KPI, the number a status page leads with,
beside the strip of recorded health changes it is measured from. It keeps its own fixed window, the
healthy share of the last 30 days, never of time the system did not exist for, so it does **not**
follow the page's time range. A system younger than that reads over its own life and the card says so
("since Nov 23, 01:56 PM"); with no health recorded yet it says so instead of showing a percentage.
The same record, over the page's range, is the Timeline's **Health** lane below.

## Timeline: what happened, in order

**Timeline** lays everything a system or a component recorded over the page's time range on one
axis, so the order of events reads straight off it: a property or metric moves, a rule raises an
alarm, health degrades, someone sends a command, the alarm clears. Lanes stack top down, each
collapsible:

- **Health**: the health in force across the range, one span per recorded change, so a range in
  which nothing changed is one span of the health that held. A system adds a **Members** group, folded
  by default, with one row per member component by its label.
- **Alarms**: every alarm raised during the range on its own row, from raise to clear (or to now
  while still raised), in its severity's color, the bar labeled with how long it was raised. An
  alarm raised before the range and still open in it starts at the range's left edge but keeps its
  whole duration. Hover one for when it was raised, when it cleared, how long, the rule that raised
  it and whether anyone acknowledged it; click it to open its own history below.
- **Properties** and **Metrics**: the properties and metrics you pick (**Pick** on the lane). A lane
  starts on the keys the driver stars, and shows only its header and a count of 0 until there are
  some. **Pick** offers what changed in the range ("12 changed in this range"): one click adds each,
  and **Add all changed** adds them all. A change is a value that differs from the one before it, so a
  value's first reading in the range is never a change. Your picks are kept in the page's address, so
  a shared link opens on the same lanes (a blade keeps its own). A property's
  bands draw in the same colours as its Telemetry trend and value drawer, so a value is one colour in all three
  (the Timeline draws a steady value in its colour too; only the Telemetry list greys it).
- **Events**, **Logs** and **Commands**: a marker each at its time. Markers too close to tell
  apart become one counted marker; click any marker to list its rows, and a command's row opens in place to its arc, with a link to it.
  A lane with nothing in range folds to its header and a count; its chevron opens it. Logs show lines at the severity you choose and worse.

Hover anywhere on the lanes (or focus them and use the arrow keys) and the cursor crosses every
lane; the line on the Health header reads them at that instant (the health, how many alarms were
raised, each property's value and each metric's reading). The time range on the tab rail governs every lane, and
changing it reads them all again. A read that stops at its cap says so on its lane rather than
dropping rows silently.

## Configure

Editing lives on the detail view (#800): the **Configure** tab carries its actions at the right end of the tab rail (**Edit** and a **⋯** menu holding **Delete**, or **Cancel** and **Save** while editing), so the action is reachable without scrolling past the sections. It renders for anyone holding an
edit verb on the entity, and inside it the sections gate one by one. **Identity** carries
the label (with the platform's pen) and the name with its advisory precheck; renaming
breaks bookmarks and integrations by design, so the check and the consequence line sit
beside the field. **Classification** is the standard and type selects (a component's
product is fixed at creation). **Placement** moves a location under a new parent, its own
permission and its own audit verb; a component's and a system's edit face carries **Move to...** (see [Work with an entity](/operator/entities/)).
A component's **Effective values** list what applies to it; secrets that win from the platform band sit behind **Show platform values**, closed by default. **Tags** edit in place. One save model everywhere: Edit stages drafts, Save commits them
together (the rename last, so a refusal leaves the rest saved), Cancel reverts. A
`?edit=1` address lands already editing. A sole system's Configure also carries its location's
form, in its own section with its own Edit (`?edit=location` opens that one). A location's and a
component's views carry the same tab. A blade opened from Explore carries this same Configure
tab, panels, Edit and Delete included: it is the detail view in a side panel (ADR-2423).

::screenshot{#fleet-configure}

Finding a location and fixing its label runs the whole path: Explore down to the location, its system's
view, the location's own section under Configure, and the new label read everywhere the location appears.

::walkthrough{#find-and-fix-a-location}

## A component

A component is a piece of a system, so its view opens with its **location card** too, saying
whether the location is the component's own (**set here**) or its system's standing in for one
it does not have (**from its system**). A component placed somewhere you cannot read shows no
location card at all, rather than its system's in its place. Then the component card: the health and since when
(a component has no recorded edges, so since-when is what took it down: the worst active
alarm and its age), its product, and its four tabs: **Overview**, **Telemetry**, **Timeline** and
**Configure**.

Overview reads **why** (severity, message, age, and whether anyone has acknowledged it; a
cleared alarm is history, not a state), **what it is** (product, vendor, driver, and every
property the contract resolved to a value: model, serial, firmware, the RMA facts), the
**systems it serves**, each with the slot it fills there and the primary marked when there
is more than one, and how it is collected (below). Each section's explainer is on its label's
tooltip. Overview shows no value twice: every value the component holds is on Telemetry, and
its charts are metric lines on the Timeline.

::screenshot{#fleet-component}

### Telemetry: every value, in one list

**Telemetry** lists every value the component holds now, one quiet row each: a kind icon (a
**property** is a state it is in, a **metric** a measurement), the name with its unit, the
current value, **Last observed**, when collection last saw it, and its **Trend** over the page's time
range. Each value carries its unit (an
uptime reads `306 s`, a poll duration `0.15 ms`, a ratio as a percent: `4%`); a decimal is rounded
for reading, and pointing at it shows the exact value. A reachability probe's result is a state,
not a measurement, so it is listed as a property beside the timings it explains: **ICMP
Reachable** (`up` or `down`) and **TCP Port Open** (`open` or `closed`) for each endpoint that is
probed.

Freshness shows only by exception, and every marker follows its value. A fresh value carries
nothing. A value collection has not seen for three of its poll's intervals (the interval its
driver declares; ten minutes where none is known) shows its age in the warning colour with a
clock after it, and pointing at it says how long and how often its poll runs. A value the
component never reported, where its contract's **default** stands in, carries a muted default tag.
Last observed is when collection last delivered the value, not when it last changed: a property
is stored only when it changes, so a firmware unchanged for days still reads as seen seconds ago
while its poll keeps reading it, and a probe's result as of its last run. Where a read says only when
a value was stored (a table row's property that no complete read has stamped yet), the age is muted,
says so on hover and never reads stale; a value nothing observes (one a calc rule writes, a default
standing in) shows a dash.

**Group by** sets how the list is laid out, and it is part of the address (`?group=`), as are the
**kind** filter (all, properties or metrics: `?kind=`) and the text filter (`?q=`), so a link
opens on the same list:

- **Key** (the default): a row per key. A key read from a table (a switch's ports, a PDU's
  outlets) shows its instances as one line of chips fading off at the column's edge; point at them,
  or press Enter on them, for a panel listing every instance and its value, and the arrow keys move
  between them. The chevron opens a row per instance under the key. A metric more than one endpoint
  measures (a connect time both the http and the tcp endpoint measure) is listed the same way, by
  endpoint, so each endpoint's latest reads side by side; an endpoint you deleted is left out.
- **Instance**: the component's own values, then each kind of instance its driver declares
  (**Ports**, then **Port ge1** and its keys). Instances are named by the row noun their poll
  declares and its id, so the same port read by two polls is one instance and a port is never
  merged with an outlet. An instance holding only one key folds into one row (**Outlet 1**, Outlet
  State, `on`).
- **Kind**: properties, then metrics, each row naming its instance.
- **None**: one flat list, with an **Instance** column.

An instance a complete read of its table no longer sees is **missing**: its value dims, and a
missing tag after its age says since when and when it leaves the list unless it returns.

**Trend** takes the row's spare width and draws how the value moved over the page's time range (the
picker at the end of the tab rail), every kind in the same 16px box so the column reads evenly:

- A **metric** draws its sparkline, each point a bucket's average at the range's step.
- A **property** draws a state strip: a segment per stretch of one value, a hairline at each change,
  nothing before its first observation. A value keeps one colour everywhere, its position in the
  catalog's declared values (a video input's hdmi1, hdmi2, hdmi3, dp1, usbc), so hdmi2 is the same
  colour in every row, view and range. The colours carry no health meaning: up and down are two
  states, not green and red. A property that held one value the whole range draws quiet grey, and
  one that changed more often than the width can show draws one patterned band.
- A **metric key with instances**, collapsed, draws its envelope: a faint band from the lowest to the
  highest instance at each moment, its median the strong line over it.
- A **property key with instances** draws its share over time: at each moment, how many instances
  held each value (three outlets on and one off), stacked in the same colours.

Point at any trend and a hairline stands at the same instant in every row, with a dot where a line
crosses it; the row under the pointer reads that instant in a tooltip (`20% at 06:00:14 PM`, or a
key's median and range, or its count per value, across every instance), and the Trend header names
the time. The Value column stays current. A trend is reachable by keyboard: focus it, and the left
and right arrows move the instant a hundredth of the range, Home and End jump to its ends, and Escape
clears it. Trends read through the [views](/architecture/views/) read, so a viewer without
`view:read` sees the list without the Trend column.

Each row ends in a **⋯** menu, quiet until you point at or focus the row, offering only what you
may do with that value. **Source** says in one sentence where the value came from (which driver,
poll and endpoint read it, or which rule computed it), and a computed value leads on to its
**calc rule** or **event rule**. **History** opens the value's drawer, below. **Alarm on this** opens a new
rule already reading that key on this component, for a viewer who may create rules. On a missing
instance, a viewer who may update the component finds **Remove**, which takes it out of the list
now (after a confirm) rather than at its table's expiry: its history stays, and it returns if a
read reports it again. Choose an instance in the chips' panel and the row's menu acts on that
instance, its heading naming it, until the menu closes. A probe's result is a property like any
other: its **Source** says the outpost probed it over that endpoint, and it has its **History** and
**Alarm on this**.

### A value's drawer

Click a row (anywhere but its own controls), or choose its menu's **History**, and the value opens in
a drawer beside the list. The drawer is in the page's address, `?value=cpu-utilization` for a key or
`?value=outlet-state:4` for one of its instances (a probe's result by its endpoint,
`?value=icmp-reachable:snmp`), so a link lands on it. Escape or the close button closes it and
returns you to the row you came from.

- **Its header** reads the value now with its kind icon and unit in the drawer's title, when it was
  last observed (with the same stale and default marks as the list), where it came from (the
  **Source** sentence), **Alarm on this** for a viewer who may create rules, and **Show on
  Timeline**. The drawer has its own time range, the page's to start; changing it leaves the page's
  alone.
- **Its chart** has a time axis, and a metric a value axis on round steps (0%, 10%, 20%). Point at
  or drag across it and the cursor snaps to the nearest sample of a metric, or to the nearest change
  of a property, and its label on the time axis says the exact time and names the change
  (`05:59:42 PM · Outlet 4: off → on`). Every chart in the drawer shares the cursor. Focus the chart
  and the left and right arrows step sample by sample or change by change, Home and End jump to
  the range's ends, and Escape clears it.
- **A property with instances** draws a swimlane per instance under an **All** row of how many held
  each value, the instances down the side; its legend says how long each value held in all.
  **A metric with instances** draws its **Range** (the median over the lowest to the highest
  instance) or **Each** instance's line. Pointing at an instance's line, lane or row highlights it
  in the chart and both tables and dims the rest.
- **Its tables**: a key with instances lists them first (choose one to focus the drawer on it, and
  **All** to go back), then its **History**, newest first, fifty rows at a time. A metric's history
  reads each sample's time, value and change from the sample before; a property's reads each
  change's time, what it changed from and to, and how long it held. A stretch carried in from
  before the range reads **range start**.

A metric's samples are its raw readings, every one in the range: the drawer pages the series route
back from the range's end to its start, so a busy metric and a range older than 30 days read in
full, within the metric's retention. A property's changes read through the
[views](/architecture/views/) read, so a viewer without `view:read` is told so in place of its chart
and history.

**Collection** shows each endpoint with its reachability ladder (the ping answers the path, the
transport answers the service, the login answers the credential; each rung teaches itself on
hover), a held session's state where the endpoint holds one, with why and **Retry** when it was
rejected, and both keys with **Trust this key** when what changed was the component's host key
([held sessions](/operator/collection/#held-sessions)), the outpost, its state, and when
it was last seen: when the server last
received anything the endpoint's task delivered, not its last up/down change (hours old on an
endpoint that never stopped answering) and not a time the outpost wrote on a sample. Every
endpoint whose transport can probe has a reachability, a driver's included: an SNMP
endpoint's is its standard get answered, and a udp endpoint's its driver's request answered (a bare
udp or snmp endpoint has nothing to send, so it needs a driver). A stale sample under a
healthy outpost points at the component or the network path, not at collection. An offline outpost
says nothing about the component. This card is the one place an outpost appears on these pages.

**Identities** appears only on a component that speaks for many owners, a **conduit** (a cloud
service reporting every meeting space it runs, a controller fronting many components). Each value it reports
names an identity, a match key and its value (`ucc-room-id` `hq-mr86-1`), and an identity
binding ties that identity to the system or component it is about, so its values land there and
not on the conduit
([shared-API collection](/architecture/collection/#shared-api-collection-one-component-many-owners)).
The card lists the two halves, with a count of each beside its label. **Fans out to** is every
binding: the key, the value, and the owner as a link to its page; an owner you cannot read is
counted (**and 2 more you cannot see**) and never named. **Heard, not bound** is every identity the
conduit reported that no binding places, with how many times it was heard, when it was last heard
and the keys its values carried. Those values land on no owner until a binding is made (the raw log
line of a webhook post still lands on the conduit), and the list keeps an identity for seven days
after it was last heard.

**Bind** on an unbound row opens a picker in place: choose the system or component its values land
on and confirm, and the row moves up to Fans out to; the next value naming it lands on that owner,
observed, with the conduit named as its source. The picker offers only owners you may update, and
the button shows only when you may update the conduit, because a binding writes onto both of its
ends and costs update on both. When the server refuses, the row says why in plain words: **Not
allowed** (a permission one end lacks, named), **Not found** (the owner is gone, or outside what you
can see) or **Not a valid binding** (the rules refuse it, such as a location or an outpost as the owner).
The X on a bound row unbinds it after a confirm, and its next value waits under Heard, not bound
again. The CLI does the same with `omniglass component identity-binding` (`list`, `update`, `delete`) and `omniglass component unbound-identity list`.

**Dependencies** says what this component needs and what needs it, apart from where it sits. A
dependency edge is one of four kinds: **power** (fed from an outlet of the upstream, a PDU),
**host** (hosted by the upstream, a codec and the peripheral it reboots), **path** (reached
through the upstream, a gateway or a switch) or **signal** (its function depends on the upstream, a
decoder on a video server, a speaker on an amplifier, read with its role: media, audio or control).
A signal edge holds nothing; it says whose outage explains this component's alarms. **Upstream** lists what this component depends on,
each linked, with its kind (and the outlet, on a power edge, the port, on a path edge to a switch, or the role, on a signal edge), its health, **port ge2 down** when
the switch reports that port down (no link and no PoE through it, which explains this component being
dark), **ge2: no link reported** when the switch reports no link on that port (not read yet, or not
a port it has: check the spelling), and **holding this** when
that upstream's gate is closed on this component's endpoints right now, so they are held until it
opens; when the holder is further up a chain (a core switch behind the switch this one depends on), it is named under the list as **Held through**, or, when it is a component you cannot open, the hold is stated without naming it. **Downstream** lists what depends on this component, one row for each (with its port, and the
same **port down** or **no link reported** mark, on a switch's card), with every kind it
depends by: when this one goes down it holds them, so "the switch is down, which holds these six
devices" reads off the switch's page. A component outside your read is counted (**and 2 more you
cannot see**), never named. A component with no edges says so in one line.

::screenshot{#fleet-component-dependencies}

**Add upstream** (with update on this component) opens a form in place: filter the fleet by label,
name or product, pick the component it depends on (never the component itself), choose the kind,
and for a power edge name the outlet that feeds it, for a path edge to a switch, optionally, the
port it is plugged into, as the switch names it (`ge2`), or for a signal edge its role. The server stays the authority and says why in
the form when it refuses: an edge that would close a cycle (the upstream already depends on this
component through edges of the same kind), a repeat of an edge already recorded, or a power edge
with no outlet. The X on an upstream row removes that edge after a confirm. A downstream row is the
other component's own fact, so it is edited from that component's page; without update on this
component, the card is read-only. The CLI does the same with `omniglass component dependency`
(`list`, `create`, `delete`).

::walkthrough{#add-a-dependency}

**Proposed** lists, under the card's lists, the edges discovery found evidence for and nobody has
decided yet: today, a component plugged into a network switch's port, read from the switch's LLDP
neighbor table (the neighbor's own name and MAC address) and its forwarding table (the MAC addresses
it learned on each port). Each proposal names the component, the switch and the port, and lists its
evidence in words (*LLDP neighbor: the neighbor on ge1 names itself boi-17c-300-bar*, *Forwarding
table: learned this component's MAC address on ge1*); when the tables put it on different ports, the
row says so. **Accept** records the edge (or moves the existing one to the proposed port), and the
row moves into Upstream on the component's page and Downstream on the switch's. **Dismiss** turns it
down, and the same edge is not proposed again. Adding an upstream by hand that a proposal already
names takes that proposal off the list at once. Nothing is recorded until someone accepts it. A switch's
page lists every proposal on its ports; a component's page lists its own. The CLI does the same with
`omniglass dependency-proposal` (`list`, `accept`, `dismiss`).

The component's view refreshes on its own while it is open: its Collection, its values, and its alarms
with the health they make every 5 seconds, the outpost behind Collection every 10, so an endpoint you
just added, or a component going down, shows up without a reload. It reads only this component and
its outpost, never the whole fleet, and stops while the browser tab is hidden.

## Scope

The page shows only what you can read. Without system read access you see the location
tree with no contents; with no fleet access at all you see an empty page, not an error.
An out-of-scope root is absent.
