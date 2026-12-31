---
title: Fleet explorer
description: "Explore: every location in the fleet as one outline, and the detail views for each system, location and component."
sidebar:
  order: 103
---

The fleet has one door in the sidebar: **Explore**. It is an outline of your locations,
nested the way your own tree is nested, with each system on the location where it
sits and each component beneath its system. From any row you open a side panel, and from
the panel the **detail view** at the entity's own address. The old `/fleet`, `/locations`,
`/systems` and `/components` addresses all land on Explore.

## Explore

::screenshot{#fleet}

Explore opens with only the top-level locations showing, every row collapsed, so the first
screen is the whole fleet in a handful of lines. You open what you want to look into.

**A location wears its system.** An operator thinks of a location that holds one system as that
system, so a location where one system sits shows that system on its own row: the **Standard** column names the
[standard](/admin-guide/catalog/standards/) it conforms to, and **Health** its health. Open it and
the system's components are directly beneath, each with its product and health, and a
component's active alarm reads in the **Detail** column. A location holding two systems lists a
row per system, with its components under each, and counts them in its own **Detail** (**2 systems, 4 components**), never in the Standard column. A component two systems share appears under
both, marked **also in** the other; a component in no system sits directly under its location.

A component can be placed in one location while its system is somewhere else. It is listed under
the location it is placed in, marked **in system** and the system's name, and under the system too.
It is one component: the filter and **need attention** count it once, and each location counts it
only for itself. If you may not open the system, you see its name and nothing more.

**A collapsed row says what it holds.** The Detail column counts what is inside in your
catalog's own words (**2 buildings, 1 floor**, **19 components**, **Empty**), and the Health
column counts the systems beneath it by health, each with its count and packed to the left in
that order (healthy, degraded, outage), so a lone fault is the first thing in the
column, never a gap and then a glyph. A row whose system has nothing in its slots reads **no components yet**, never Empty: **Empty** means no system lives there and no component is placed there, and a system whose last component was deleted stays on its row (a row holding several systems lists it under its own header with the same words). Both words are only for someone who could see what is there. Explore says **no components yet** only to someone who may read components everywhere, and **Empty** only to someone who may read every location, system and component. The **0 systems** count and a location's **Nothing here yet.** follow the same rule. A system's page and the card for it on a location's page leave out **0 components** and the **No components yet** heading the same way. Anyone else may have something hidden from them, so nothing is said, even when there is nothing there. Opening that system, in its page or its drawer, shows what a system and a slot are and offers **Add component** (the create form with this system filled in) and **Start from a standard** (the Configure tab, where the standard is chosen). A long Detail wraps to a second line and carries a
tooltip with the whole of it. Healthy is a muted green and each kind of trouble wears its full colour, so a
red count stands out down the page without being read. The counts include everything beneath the row, so a
collapsed branch cannot hide an outage. They are counts rather than one worst-case colour
because at any real failure rate almost every large location holds one fault somewhere, and a
worst-wins light would be red everywhere and say nothing.

**A number is only given when it is whole.** Unless you may read everything a number counts, you do
not get it, since something could be left out. The **Detail** column leaves its counts out, the
**Health** column shows each health's mark with no number, the line above the outline has no system
count, and the need-attention button reads **Needs attention**. A location's page leaves out **Holds**
if you may not read every location. Home's **Need attention** card shows
**-** and **Something needs attention in your scope**. A system's card and header leave out how many
components and systems it holds, its **Alarms** heading has no number, and the line naming components
that are not in a slot does not say how many there are. The same holds for a rule's **Bound to** list, the
**Members** and **Alarms** rows of a system's timeline, the **pending** and **not healthy** marks on a
system under **Relationships**, the **Relationships** tab (which reads **(pending)**), and the **+** that
stands for **also in** on a narrow screen. You can still open every row you may see.

**A chain of one folds.** A location whose only content is one child location folds into it:
**Floor 1 / Huddle** (a floor and its one room) is one row rather than two levels to click through. The row's
**+** offers each location it joins, so adding a sibling under the outer one is the same click
as adding a child under the inner one. A location that also holds a system or a component of its own,
such as a service on a branch office, does not fold.

None of this knows the shipped type names. The shipped location types are defaults,
and a fleet of plots, sectors and coordinates, or any hierarchy your
[location types](/admin-guide/catalog/location-types/) allow, nests, folds and counts by the same
rules and is described in its own words.

**You always see where a thing is.** If you can open a system, a component or a location, Explore shows
it at its real spot, with every location above it up to the top. Your access may not reach some of
those locations. Each of those is plain, muted text: its name and nothing else. It has no health and no
counts, it opens no panel, and it does not say what else is in it. A system there has a row of its own
beneath it. These rows start open each time you come, and clicking one closes or opens it. To find what
sits in such a location, filter by `path:` with its name.

**A system inside another shows where the outer one is.** Give a system a parent system and no location
of its own, and Explore lists it at its parent's location, or at the nearest one above that has a
location. When the outer system moves, it moves too. Its page marks that location **from the system it
is in**. If your access reaches only the inner system, you still see the locations above it by name, and
nothing new about the outer one.

**A component inside another shows where the outer one is.** A card in a rack, with no location of its own,
is listed at the rack's location, or at the nearest one above that has a location. If your access reaches
only the card, you still see the locations above it by name, and nothing new about the rack.

**Not placed** collects what has no location at all: a system or a component created without one. A
system or a component inside another is here only when none of the ones above it has a location. The
one exception is the reserved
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
- The address keeps your view: the side panel you opened and the locations you opened. A reload,
  **Back** or a link to someone else shows the same thing, and **Back** closes the side panel.
  A panel you opened from inside another panel is not in the address. This browser also
  remembers the opened locations, so coming back from the sidebar lands where you left off. Past
  200 opened locations the address leaves them out and only this browser remembers them.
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
- Every [tag](/concepts/values/tags/) in use is a field too: choose the tag's key, then a value,
  to match its **effective** value (a component matches a tag it inherits from its system or
  location, not only one set on it directly). **is set** and **is absent** take no value and
  find the rows that carry the tag at all, or lack it.

The list narrows **as you type**, before Enter; **Enter** pins what you typed as a chip.
While a filter is on, the outline becomes a flat list of matches, each with the path above
it. On a match, **Enter** shows it in the tree, opened down to it and selected, with the filter
cleared; **Space** or a click opens its side panel. The counts line's **need attention** is
itself the filter: it keeps what is in outage or degraded, and it is the same
health chip the bar shows. Its words are what it counts (**2 systems, 3 components need
attention**) and its number is the number of rows pressing it leaves, from one count that
Home's **Need attention** card reads too, so the two cannot disagree (someone who may not read every system and component gets [no number](#explore)). The chip keeps its amber
dot while pressed. When nothing does, both say **Nothing needs attention**, and add **in your
scope** for someone who may not read every system and component.

What the filter bar does **not** offer is a location facet. Filtering on live state (a
health, a standard, a type, a name) is exploring; naming the part of your fleet to include
is choosing a scope, which is a different job.

The address carries what you were looking at. `?chips=` carries the filter, so a link hands
somebody exactly the matches you saw, and `?node=` reveals one row: a location, system or
component by its id, or by a name that names exactly one thing, so `?node=hq-huddle-room-1`
lands on the system Huddle 1 at the headquarters, opened down to it and selected.

**Create where you stand.** A row's **+**, or **New** above the outline, offers a location,
a system or a component: the same create [form](/user-guide/fleet-setup/entities/), with the
placement already filled in, and for a system [from a standard](/user-guide/fleet-setup/templates/#a-system-from-a-standard) too. It offers a location only where your location types let one
sit, and only what you hold the create permission for.

Everything on the page is already filtered to [your scope](#scope). Health values here are a
glance; monitoring lives on the detail views.

## A system's view

Omniglass monitors **systems**, so this is where you find out how one is doing. A location has
[a view of its own](#a-locations-view), which says what is in the location. Each has its own address,
and adding a second system to a location does not change what either address opens.

::screenshot{#fleet-system}

The view reads top-down:

- **The location card**: where the system sits, as context. It names the location's type in your
  catalog's words and its tags. The location's name opens the location's view, and **Location details** opens
  it in a panel without leaving this one. When the system is the only one at its location, the title
  carries the location and the breadcrumb ends at its parent. The breadcrumb's **Explore** goes back up to where you were: the outline, opened down
  to this row and selected. A location you may not open is named here as plain text, with no link.
- **The system card**: the health, the standard it is built to, and how many components and
  systems it holds (only for someone who may read them all). The header states facts and never grows: what is wrong, on which slot and what
  caused it are rows in **Alarms**, and how long it has lasted is each alarm's age and the History
  strip. A seat nobody has filled shows in the Components list, and so does a component you may not
  open, by its name alone, with nothing to open.
- **Five tabs**, the same five a component has. **Overview** is the system itself, with its **Uptime**.
  **Telemetry** lists the values the system holds itself. **Timeline** is what happened to it, in order.
  **Relationships** is [what manages or schedules it](#relationships).
  **Configure** is the [form](/user-guide/fleet-setup/entities/) that edits it in place. An old link to the retired
  **Activity** tab (or to its history, events or logs) opens the Timeline, and one to the old data tab opens
  Telemetry.

The system's view refreshes on its own while it is open, every 5 seconds: its health, its **Alarms**,
the slots and who is staffing them, each component's health light and its Uptime, and on **Telemetry**
and **Timeline** what they list. A component going down shows up as the system's new
health and as an alarm in **Alarms** without a reload, and every age on the page (how long an
alarm has been raised) keeps counting. It reads only this system and its members, never the whole
fleet, and stops while the browser tab is hidden.

A system's label is its location's by default, so a location and its one system read as one name. A location
holding several systems names each one's kind ("Lobby Meeting", "Lobby Signage"),
and a system with no location reads its kind. Type your own label and it stays yours.

## A location's view

When you want to know what is in a location, open the location. It lists the systems there and
everything else physically there, however many systems it holds. It is also where you configure the
location. Its card has its own **Overview** and **Configure** tabs.

::screenshot{#fleet-location}

Overview shows a brief card per system at the location (health, since when, standard, size, why),
each opening that system's view. Below them, the outline shows what is beneath the location: the
same columns, contents lines, health counts, chip filter, **need attention** and **+** as Explore,
counted over this subtree.

A component in the location that is in no system is listed too, below the smaller locations.
So is one whose system is somewhere else, marked **in system** and the system's name.
Click it to open it. Where the location has systems and no smaller location, the list sits under
the system cards, headed **Beneath**.

::screenshot{#fleet-location-systems}

## Overview: why, then the components

Cause before arithmetic:

- The top of the page gives the health and the facts: the standard and how many components and
  systems it holds, for someone who may read them all. It reads the same whatever the health is. What is wrong is in **Alarms**.
- **[Uptime](#uptime)** comes first: whether the system has been up over the last 30 days, before anything else.
- **Alarms** comes next, worst first, one line each: severity, message, the component it is on and the slot's label (click the component to open
  its panel), and how long ago it was raised. What an alarm caused is folded under it. An alarm
  caused by one that is not in the list says **caused by** and the cause's component, as plain text. Click a line to
  open the [alarm in a side panel](/user-guide/daily-work/alarms/), which names the slot it impairs. The box
  is there only while something is alarming, shows up to four lines in full, and scrolls past that; the
  count beside its name holds every alarm, the folded ones too. What is below it moves when an alarm opens or clears
  ([ADR-3203](/developer/architecture/decisions/adr-3203/)). A component's page has the same box.
- **At a glance** comes next, its values picked the way [a component's](#at-a-glance) are. The
  system's own starred values lead, straight under the heading with no title of their own: a meeting platform's driver that
  stars a system's status and call state shows them on the system it fanned them out to. Then each
  member filling a slot that holds a starred value gets a card under its name, in the order the components
  list below them; **Open** opens the member's panel, and on the page a value's **Show on
  Timeline** opens the member's Timeline (in a panel, **Open** is the way there). The cards are one
  read of the system, and re-read when the system's health is recomputed, not on each new value
  (see [Limits today](#limits-today)). A member you cannot read has no card, a member holding
  no starred value has no card, and the section is absent when no card is left. Nothing adds
  members' values together here.
- **Components** follow, as rows in the outline's idiom: the component, the **slot** it
  fills, its product, the alarm behind a red light, and its health (healthy a muted green,
  trouble in its own colour). Click a row to open its panel. When a slot holds systems the list
  is **Components and systems**, and a system's row opens that system's panel. A service
  that fills a slot, such as a meeting platform, also gets a row, though it is not a member
  ([how a service fills a slot](/concepts/fleet/relationships/#how-a-service-fills-a-slot)).
- **Slot chrome appears only where it says something a column cannot.** A slot that wants
  more than one occupant, is short, or is unstaffed heads a group with its arithmetic ("1
  of 2, 1 spare") and its occupants beneath; a seat nobody staffs draws as an **empty
  slot**. A down occupant still holds its seat: that is a failure the alarms explain, not a
  gap. A slot with quorum 0 reads **Optional**.
- **A deployed system fills every slot**, so slot arithmetic appears only while hardware is
  missing. An unstaffed slot opens a Warning on the system, which changes no health; a staffed slot
  with a failing member raises an alarm on the system only when the slot has fewer working members
  than its quorum. Same arithmetic, different cause.
- The build a system did not choose never renders; choices are the standard editor's
  vocabulary, not an operator's.
- What manages or schedules the system is on its **Relationships** tab, with any link that is pending. One you
  cannot open shows as its name alone. See
  [relationships](/concepts/fleet/relationships/#the-relationships-tab).
- **Event rules** and **Calc rules** follow the components: the rules evaluated on the system, each
  reaching it through its standard or bound to the system itself, read and overridden field by field
  on this system alone with update on it, the same editor a
  [component's rules](#a-component) use.
- A shared component is marked **also in** the other system; a member filling no slot reads
  **not in a slot**, a normal state, and the system names those members with the way to place them.
  Its open alarms are in **Alarms** with every other member's, and their side panel says **not in a slot**. Nothing
  covers for it, so an alarm on it that means outage or degraded raises an alarm on the system.

## Overview: the map and the data

A standard may declare the system's physical layout (a meeting space, a stage, a vehicle, whatever
the system occupies): where each slot position sits, top-down. Every
system built to that standard draws the **map** inside Overview, under the components:
one marker per declared position. A staffed position shows the component's type icon in
its health colour (green, amber, red, as in the Health column) with the component's label
under it; hover or focus a marker for its slot, product, health and any alarm, and click it to
open its panel. A dashed ring is a position with no member shown, labelled with its slot. Its tip says nobody staffs it, unless the slot holds a member you cannot see, which could be there.

The map is cropped to the positions the system holds (#2465): a system with a few members shows a
small map around them rather than the whole map with most of it empty, and a system spread across
the map shows the whole map.

The map redraws to the width it has. A label never runs past the edge of the map: a marker
near a side hangs its label inward, one near the bottom puts it above its icon, and a phone
anchors sooner than a desktop because the same position is fewer pixels from the edge. Where
two labels would overprint, the later one moves to the other side of its icon, and when
nothing is clear it collapses to the icon alone; hover or focus it for the same label, slot
and health as any other marker.

::screenshot{#fleet-map}

## Telemetry: the values the system holds

**Telemetry** lists every value the system holds itself, in the same list a component's Telemetry
uses: a property (a state it is in) or a metric (a measurement, such as a system's temperature a rule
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
default rather than failing. A custom range is read through the [views](/developer/architecture/views/)
read, so it is offered only to a caller who holds `view:read`; a preset needs only the
system's own read. A link carrying a custom range, opened by someone without `view:read`, shows each
tab's default and says why. A system's panel over another page keeps a range of its own: it opens on
the page's, and a pick in the panel leaves the page's address alone.

## Uptime

**Uptime** is the first thing on Overview, so you see whether the system is up before anything else: the availability KPI, the number a status page leads with,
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
  starts on the owner's starred keys (the ones [At a glance](#at-a-glance) shows: on a system, its
  own, not its members'); a pick replaces them, and picking none (`-` in the address) keeps the lane
  empty. A lane with nothing to show (nothing starred held) shows only its header and a count of 0. **Pick** offers what changed in the range ("12 changed in this range"): one click adds each,
  and **Add all changed** adds them all. A change is a value that differs from the one before it, so a
  value's first reading in the range is never a change. Your picks are kept in the page's address, so
  a shared link opens on the same lanes (a blade keeps its own). A property's
  bands draw in the same colours as its Telemetry trend and value drawer, so a value is one colour in all three.
- **Events**, **Logs** and **Commands**: a marker each at its time. Markers too close to tell
  apart become one counted marker; click any marker to list its rows, and a command's row opens in place to its arc, with a link to it.
  A lane with nothing in range folds to its header and a count; its chevron opens it. Logs show lines at the severity you choose and worse.

Hover anywhere on the lanes (or focus them and use the arrow keys) and the cursor crosses every
lane; the line on the Health header reads them at that instant (the health, how many alarms were
raised, each property's value and each metric's reading). The time range on the tab rail governs every lane, and
changing it reads them all again. A read that stops at its cap says so on its lane rather than
dropping rows silently.

When the owner was first recorded after the range opens (a new lab on a 24-hour range), the time
before that is shaded with stripes on every lane, ending in a line. The stripes mean nothing was
recorded yet, not that data went missing. Hover the stripes to see when history begins, and the
readout under the cursor says "before this system's history began". A member lane marks its own first record, so
a component added later shows its own start inside an older system. A range that opens after the first
record draws no stripes.

## Configure

Editing lives on the detail view (#800): the **Configure** tab carries its actions at the right end of the tab rail (**Edit** and a **⋯** menu holding **Delete**, or **Cancel** and **Save** while editing), so the action is reachable without scrolling past the sections. It renders for anyone holding an
edit verb on the entity, and inside it the sections gate one by one. **Identity** carries
the label (with the platform's pen) and the name with its advisory precheck; renaming
breaks bookmarks and integrations by design, so the check and the consequence line sit
beside the field. **Classification** is the standard and type selects (a component's
product is fixed at creation). **Placement** moves a location under a new parent, its own
permission and its own audit verb; a component's and a system's edit face carries **Move to...** (see [Work with an entity](/user-guide/fleet-setup/entities/)).
A component's **Effective values** list what applies to it; secrets that win from the platform band sit behind **Show platform values**, closed by default. **Tags** edit in place. One save model everywhere: Edit stages drafts, Save commits them
together (a new name goes before the label, so a refused name leaves the label as it was), Cancel reverts. A
`?edit=1` address lands already editing. A location's and a component's views carry the same
tab. A blade opened from Explore carries this same Configure
tab, panels, Edit and Delete included: it is the detail view in a side panel (ADR-2423).

::screenshot{#fleet-configure}

Finding a location and fixing its label runs the whole path: Explore down to the location, its
system's panel, the location's own view, its Configure tab, and the new label read everywhere the
location appears.

::walkthrough{#find-and-fix-a-location}

## A component

A component's view has the same shape every time. It opens with a **System** card: one row for the
system it is in, or one row for each under **Systems** when it is in several. A row shows the
system's icon, its name as a link, its health, and the slot this component fills there (for
example "Conferencing Bar slot"). When the component is in several systems, the main one is
marked **PRIMARY**. Click a name to open the system over the component. A component in no system
still has the card, and it reads **None**. Every system it is in is named, so you always know what the
component is part of. One you may not open is plain text, with no link, no health and no slot.

Under it is the **Location** card, which is always there. It names the location and says whether
the location is the component's own (**set here**), that of the component it sits inside (**from the
component it is in**), or its system's standing in for one it does not have (**from its system**). A component with no location reads **None**. A location you may
not open is named as plain text, with every location above it, and with no link and nothing else about it. The title does not repeat the system.
Then the component card: the health, [which component it is](#which-component-it-is), and its five tabs: **Overview**, **Telemetry**, **Timeline**,
**Relationships** and **Configure**.

Overview sums up how the component is doing. Anything you search, look into or change is on another tab.
It opens with **Alarms** when the component has any open (severity, message, age, and whether
anyone has acknowledged it; a cleared alarm is history, not a state). With none open the box is not
there. A component that manages or schedules other things then says how many, under **Relationships**: its
systems, its components, the links that are pending and the records that are unmatched. Click a number to open the
Relationships tab on just those rows. The number is how many you see there. Unless you may read every component and system, each name is shown with no number. Then **at a glance** (below), its **Lifecycle** dates when it has any, and how it
is collected: each endpoint with its address and the driver that reads it. A component with nothing to show
says so in one line, with **Add endpoint** when you may add one. The systems it is in sit in the System card above the component card. Each section's explainer is on its label's
tooltip. Every value the component holds is on Telemetry, and its charts are metric lines on the
Timeline; Overview repeats only the starred ones.

### Which component it is

When a device fails, the first thing its maker asks for is the serial number. So the first lines of a
component's card say exactly which one it is, and they stay there on every tab:

- the **Vendor** and the **Product**, each a link to its page in the catalog. The vendor's page has its
  support phone;
- the values that tell this component from every other one like it. Most show a serial number, then a
  hostname, or an IP address when there is no hostname. A cloud service shows its account ID.

The [driver](/developer/integration/driver-spec/#identity) decides which values those are, and in what
order. When a service also reports on the component, the values its driver lists come last.

Point at a value, tap it or move to it with the keyboard to see where it came from, such as the platform
that reported it.

Sometimes the serial number someone typed is not the one on the box. Then it turns amber with a warning mark,
and its hint has both: the one that was typed and the one that is reported. One of them is wrong, so check the
label on the device before you call.

Everything else a component says about itself, such as its firmware version, is on **Telemetry**.

### At a glance

**At a glance** sits below **Alarms** and shows the values worth seeing first: each value whose driver
**stars** its key ([stars](/developer/integration/driver-spec/#stars)), the driver that read that
value, as its value's source names it. A display's star might be its power and its input, a
codec's its call state and participant count. The driver is the one that produced the value, so a
value a platform fans out to the component counts the platform driver's stars. The values are
ordered by that driver's name, then the order it stars them in. Each is its Telemetry row, with the
same value, last observed, stale and default markers (a value reads as stale after three of the
driver's polls), trend over the page's range and row menu (Source, History, Alarm on this), and a
key with instances is one row with its instance chips. The driver decides the list, so a change to
its stars changes every page it reads for, with nothing to set per component. The section is one
read of the component that needs only your `component:read`, and it is absent when nothing it holds
is starred. The same keys open the Timeline's Properties and Metrics lanes.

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

When a value came in through a [service](/concepts/collection/#shared-api-collection-one-component-many-owners)
that manages or schedules this component, a **Source** column says so: **managed by UCC Platform**, or
**scheduled by Booking Calendar** for a booking service. The name is a link to the service's page when you
may view it, and plain text when you may not. A value a [calc rule](/concepts/rules/calculations/) works out
says **by calc rule** and the rule's name, a link when you may read rules. A value the component's own polls read leaves the cell
blank, and a list where every value comes from its own polls has no Source column at all.

Freshness shows only by exception, and every marker follows its value. A fresh value carries
nothing. A value collection has not seen for three of its poll's intervals (the interval its
driver declares; ten minutes where none is known) shows its age in the warning colour with a
clock after it, and pointing at it says how long and how often its poll runs. A calculated value
has no poll, so it is judged by its rule: it carries the same clock when the rule failed, has not run for
an hour though it was due, no longer runs there, or was short of an input, and pointing at it says which. A value the
component never reported, where its contract's **default** stands in, carries a muted default tag.
Last observed is when collection last delivered the value, not when it last changed: a property
is stored only when it changes, so a firmware unchanged for days still reads as seen seconds ago
while its poll keeps reading it, and a probe's result as of its last run. Where a read says only when
a value was stored (a table row's property that no complete read has stamped yet), the age is muted,
says so on hover and never reads stale. A calculated value shows when its rule last worked it out,
which moves on while the value stays the same. A default standing in shows a dash.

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
  colour in every row, view and range, also when it never changed. The colours carry no health meaning:
  on and off are two states, not good and bad. Only the connection states are coloured by meaning (a
  session, a link, whether something answers): up is green and down is red. A property that
  changed more often than the width can show draws one patterned band.
- A **metric key with instances**, collapsed, draws its envelope: a faint band from the lowest to the
  highest instance at each moment, its median the strong line over it.
- A **property key with instances** draws its share over time: at each moment, how many instances
  held each value (three outlets on and one off), stacked in the same colours.

Point at any trend and a hairline stands at the same instant in every row, with a dot where a line
crosses it; the row under the pointer reads that instant in a tooltip (`20% at 06:00:14 PM`, or a
key's median and range, or its count per value, across every instance), and the Trend header names
the time. The Value column stays current. A trend is reachable by keyboard: focus it, and the left
and right arrows move the instant a hundredth of the range, Home and End jump to its ends, and Escape
clears it. Trends read through the [views](/developer/architecture/views/) read, so a viewer without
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
[views](/developer/architecture/views/) read, so a viewer without `view:read` is told so in place of its chart
and history.

**Collection** shows each endpoint with its reachability ladder (the ping answers the path, the
transport answers the service, the login answers the credential; each rung teaches itself on
hover), a held session's state where the endpoint holds one, with why and **Retry** when it was
rejected, and both keys with **Trust this key** when what changed was the component's host key
([held sessions](/user-guide/collection/outposts/#held-sessions)), the outpost, its state, and when
it was last seen: when the server last
received anything the endpoint's task delivered, not its last up/down change (hours old on an
endpoint that never stopped answering) and not a time the outpost wrote on a sample. Every
endpoint whose transport can probe has a reachability, a driver's included: an SNMP
endpoint's is its standard get answered, and a udp endpoint's its driver's request answered (a bare
udp or snmp endpoint has nothing to send, so it needs a driver). A stale sample under a
healthy outpost points at the component or the network path, not at collection. An offline outpost
says nothing about the component. If you may not read outposts, the card cannot tell which, and
says only **stale sample**. This card is the one place an outpost appears on these pages.

### Relationships

A component rarely works alone. It gets its power from one thing, its network from another, and a platform
may report on it. The **Relationships** tab shows all of that in one list, and every component and system has it. One
with nothing in it reads **No relationships.** That is only for someone who may read every component and system.
Anyone else may have something hidden from them, so theirs reads **No relationships you can see.**

**Status** says what each row is:

| Status | What it means |
|---|---|
| **pending** | A link that someone has to approve. A driver's match found it, or a network switch saw it on a port. The tab says how many there are, as in **Relationships (3)** |
| **unmatched** | A record this component reports that is linked to nothing yet |
| **healthy**, **degraded**, **outage**, **unknown** | It is linked, and this is how the other one is doing |

**Connection** shows how the two are joined: an icon, an arrow, and the port or outlet.

| Icon | Relationship | What it means |
|---|---|---|
| gear | **managed by**, **manages** | A platform reports on the other one, and may pass commands on to it |
| calendar | **scheduled by**, **schedules** | A booking service reports the bookings of a system |
| plug | **powered by**, **powers** | One powers the other, from an outlet |
| connected boxes, screen, speaker or sliders | **connected to** | A network link, HDMI cable, speaker wire or RS-232 cable joins the two |
| server | **hosted by**, **hosts** | One runs on the other, such as a panel paired to a codec |

The arrow points right when this one feeds the other, and left when the other feeds this one. An RS-232 cable
has no arrow. Hover or focus the cell to read it in words.

What is pending comes first, then what is unmatched, then what this component relies on, then the rest. What is
plugged into a switch or a PDU runs in the order of its ports or outlets, so port 2 comes before port 10. A thing
joined in two ways has a row for each. When every row is joined the same way and no cable is listed, as on a
platform, the heading says so once: **Manages**.

**On a platform the list is a tree**, like Explore's. Each system is a row, with the components of it that are linked
here folded under it. Click the arrow to open it. A folded system says how many components it holds, and **1 pending** or **2 not healthy** when some of
them are. The arrow keys move through the list, and open and close a system.

Under a name is the nearest location, only when the thing is somewhere else than this page. A platform has no
location, so its rows each say where they are. A component folded under a system says it only when that is
not where the system is. Two things with one name in different locations show more of the path, enough to
tell them apart. **Record** is the ID a platform knows the thing by. A column shows
only when some row has something for it.

**To find something**, type in the filter, as in Explore. You can narrow by status, kind, relationship, location or
record. The list is then flat, and each row says where it is.

**Click a row to open its side panel.** What you can do to it is there: approve or reject a pending link, end or remove
one that is there, or say what an unmatched record is. **Add relationship**, over the list, adds what this component
needs, when you may update it.

A **service** is a component that reports on other things, such as a
cloud platform reporting every system it runs or a controller in front of many components. A
[manages relationship](/concepts/fleet/relationships/) says which system or component the service is
reporting on, and the values land there, not on the service
([shared-API collection](/concepts/collection/#shared-api-collection-one-component-many-owners)). The same
relationship lets the service send that component's commands, when its driver says how. A managed row shows a
time only when something is off: **missing 5m** when the service stopped listing it, or a clock and an
age when the service itself has gone quiet. A row whose other end you cannot open shows its name as plain
text, with nothing to open.

The side panel of a managed or scheduled row has what the service reported on that one
thing: its values, events and log lines, each record it knows the thing by, and a link to the thing's own
page. **End**, at the foot of the panel, ends a relationship after a confirm. Values already landed stay,
and the record is unmatched when it is next heard. Ending a manages relationship also stops
commands going through it.

**A pending link** is one the service's driver found. It is pending until someone who may edit and command both the
service and the component says yes. Tick the ones that are right, or all of them from the heading, and **Approve**
or **Reject** ([setting up a platform](/concepts/fleet/relationships/#setting-up-a-platform)). When a record matches two things,
open **2 matches** on its row and pick the one it is first. The row's side panel says what the match compared, such as **Serial number SN-4BE6B5B0E6**, and since when it is pending.

**An unmatched record** is one the service reports that no system or component fits yet. Its row says what the thing is
(its model, or the record's ID when the service says nothing). Its values are kept, but no system or
component shows them until it is matched. It leaves the list seven
days after it was last heard. Unmatched records, the values they keep and the log lines the service sent about them
show only when you may update the service.

Its side panel has what the service last said, each value with its latest
value and when it was last observed, what the match compared and what came of it. Then **Manage** (or **Schedule**, for a booking service's
calendar). Choose the system or component it is and confirm. The row is then linked, and its values show on that system
or component, with the service named as their source
([what shows, and from when](/concepts/fleet/relationships/#who-reported-a-value-and-what-it-is-about)). A booking
service's record offers only systems, since it schedules systems. Making a link takes
[rights on both ends](/concepts/access/identity-access/#who-decides-a-link), so **Manage** shows only when you may
update the service, and the picker offers the systems you may update and the components you may update and
command. **End**
shows when you may update either end. When the server says no, the panel says why in plain words: **Not
allowed** (a permission you lack), **Not found** (it is gone, or outside what you can
see) or **Not a valid relationship** (the rules refuse it). The CLI does the same with
`omniglass component relationship list`, `omniglass relationship create` and `delete`, and
`omniglass component unmatched list`.

### Ports

**Ports** lists a component's ports, one row each: a switch's ports, a PDU's outlets. Its driver
finds them in what the device reports, so a switch with 48 ports shows 48 rows and nobody lists them
by hand. A port's name is the name its data is reported under (`ge2`, or `3` for an outlet). Its
**Type** is the connector (RJ45, SFP, IEC outlet); hover it to see what the port carries (Network,
PoE, AC power). **State** is whether it is up or down, on or off, colored to match. Then a column for
each value reported under the port (link speed, PoE power, errors; not the number the driver
only uses to find the port, such as a switch's port index), a column for each kind of row the
driver finds for it (**Neighbor**, the device the switch sees on that port by LLDP, or **Address**, the
addresses it learned there), and **Plugged in**, the components connected to this port,
each linked. Two plugged-in components with the same label show their system beside it, so you can
tell them apart. A long neighbor name is cut in the middle, so its end still shows; hover it for
the whole name and the rest of what the switch sees there. A column empty for every port is not shown, and a component with no ports shows no
card. A port the switch stopped reporting reads **missing** until its row expires. You need
`component:read` on the component; a plugged-in component you cannot read is its name alone, with
no link, and a system's name shows only if you can read the system. The CLI lists the same with
`omniglass component port list`.

### What it is connected to

When a display goes dark, you want to know what feeds it. Its **Relationships** tab says so: an arrow pointing
left, with a plug and `3` beside the PDU, and a network icon and `ge2` beside the switch. Hover one to read it:
**Powered by pdu-1, outlet 3. Power cord: AC power**. A bolt shows while the switch says that the port is giving
power (PoE). The other end reads the same link from its side, with the arrow pointing right.

When what a component needs stops answering, that one is named as the cause, so "the switch is down, which holds these
six components" reads off the switch's page. An RS-232 control link is the exception: it carries commands, not a
picture or sound, so it is never named as the cause. Click a row to open its side panel. The (i) beside
**Relationship** says what happens when one of the two goes down, and **Open page** goes to the other one.

Beside its name, a row is marked when something is wrong with it:

- **port down**: the switch reports that port down. It has no link and gives no PoE, which explains a dark
  component.
- **no link reported**: the switch reports no link on a port of that name. It has not read its ports yet, or
  the name is wrong, so check the spelling.
- **holding this**: the other one does not answer, so checks on this component pause until it does. When what
  holds it is further up a chain (a core switch behind the switch this one is plugged into), it is named under
  the list as **Held through**, as plain text when you cannot open it.

A connection is listed from both sides, whether or not you can open the other end. If you cannot open what feeds a
component, or what a switch or a PDU feeds, you see its name and label as plain text, with no link and no port on that
end.

::screenshot{#fleet-component-dependencies}

**Add relationship** (with update on this component) opens a form in place. Choose what joins the two: a **Power cord**, a
**Network link**, an **HDMI cable**, an **RS-232 control** link, a **Speaker wire** or a **Host**. Then pick the
component this one relies on, filtering the fleet by label, name or product. Then name the outlet that feeds it, or the
port as the switch names it (`ge2`, optional). What a platform manages or schedules is not added here: it comes from
the platform's records. Making a connection takes update and command rights on both components. When the server refuses,
the form says why: a right you are missing and on which component, a loop, a connection that is there already, or a
power cord with no outlet.

**End**, in the side panel of a row, ends the connection after a confirm. Update on either component is enough. A host
has **Remove** instead, on the page of the component that runs on the other. The CLI does the same with
`omniglass relationship` (`list`, `create`, `delete`), and `omniglass component dependency` for a host.

::walkthrough{#add-a-dependency}

**What a network switch sees is pending too**, until somebody
decides it: a component plugged into one of its ports, read from the switch's LLDP
neighbor table (the neighbor's own name and MAC address) and its forwarding table (the MAC addresses
it learned on each port). Its row names the component or the switch and the port, and its side panel lists the
evidence in words (*LLDP neighbor: the neighbor on ge1 names itself boi-17c-300-bar*, *Forwarding
table: learned this component's MAC address on ge1*); when the tables put it on different ports, the
panel says so. **Approve** makes it a relationship (or moves the existing one to the proposed port), and it reads
**connected to** on both pages. Either one takes the same rights as adding it by hand, and a row you may not decide says what
you are missing. **Reject** turns it down, and the same one is not proposed again. Adding by hand what is already proposed
takes it off the list at once. Nothing is recorded until someone approves it. A switch's
page lists every proposal on its ports; a component's page lists its own. You see one when you can read both ends and may
update one of them. They are in [Approvals](/admin-guide/approvals/) too, with every other link that is pending. The CLI
does the same with `omniglass approval` (`list`, `approve`, `reject`).

### Its rules

The **Configure** tab ends with the rules that apply here. **Event rules** and **Calc rules** list each one, with how it
reaches it (**bound here**, **through its product**, or through a transport; said once under the
list when every rule reaches the same way), its severity, **disabled** when it is, and how many of its
fields this component overrides. Open a
rule to read each field as it applies here: one from the rule itself carries no mark, one inherited
from its product or the transport names it, and one set here is marked **overridden here**; the
rule's bindings follow. With update on this component,
**Override** sets one field on this component alone, **Inherit** hands it back, **Disable here** turns
the rule off here, and **Bind a rule** binds a catalog rule to this component; the rest of the
product's components keep the rule as it is. Without update, the tab is called **Details** and the same rows are read only.
[Rules](/admin-guide/automation/rules/#bindings-and-overrides-in-the-console) walks the editor.

### While it is open

The component's view refreshes on its own while it is open: its Collection, its values, and its alarms
with the health they make every 5 seconds, the outpost behind Collection every 10, so an endpoint you
just added, or a component going down, shows up without a reload. On the
Relationships tab, what is pending is read every 5 seconds too, and so are the links. A platform with more than 1,000
links reads those every 30 seconds. The reads are of this component and
its outpost, never the whole fleet, and stop while the browser tab is hidden.

## Scope

The page shows only what you can read. Without system read access you see the location
tree with no contents; with no fleet access at all you see an empty page, not an error.

The one thing you see past your scope is where your things are. A location you may not open, above
something you can, shows as its name in plain text and nothing else, as [Explore](#explore) describes.
Every page says it the same way: the path at the top, the Location card, and the rows in Alarms,
Outposts and Simulation.
A location with nothing of yours beneath it does not show at all.

## Limits today

- **Only the Timeline marks where history begins.** The Telemetry trend cells and the value drawer's plot do not draw the stripes yet, and the range picker gives no hint. Tracked in [#3596](https://github.com/hyperscaleav/omniglass/issues/3596).
- **A half-built system reads healthy.** A system with empty slots reads healthy while its Warning is open, and the Warning can notify anyone who asked to hear about Warnings. A "not in service" state will stop that. Tracked in [#3648](https://github.com/hyperscaleav/omniglass/issues/3648).
- **No dashboards.** The fleet page is the one view of your scope; there is no grid of draggable widgets you choose a part of the fleet for. Tracked in [#1833](https://github.com/hyperscaleav/omniglass/issues/1833).
- **A system's At a glance can trail its values.** The system's cards re-read when the system's health is recomputed (as a member's health is), not when a value changes, so on a system page left open a value can lag its owner's own page and come to read as stale. Open the member for its current values. Tracked in [#2781](https://github.com/hyperscaleav/omniglass/issues/2781).
- **A location's health leaves out a system inside another.** A system with no location of its own is listed at the outer system's location, but that location's health does not count it, so the location can read healthy while the system is down. Tracked in [#4061](https://github.com/hyperscaleav/omniglass/issues/4061).
