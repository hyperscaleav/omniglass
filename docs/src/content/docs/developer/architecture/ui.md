---
title: UI
description: "How the operator console is built: a SolidJS SPA over the generated client, flat identity routes grouped by a sidebar, detail views and blades, and reads that follow the tab's one live stream."
sidebar:
  order: 309
---

The console is a single-page app the server embeds and serves at `/web`. It reads and writes only
through the [API](/developer/architecture/api/), with the typed client `make gen` writes from the OpenAPI
document, so it can do nothing a script with the same token could not. The stack and the components it
is assembled from are the [design system](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/assess-ui/references/design-system.md); using it is the
[operator](/user-guide/) and [admin](/admin-guide/) sections. This page is how it is put together.

## The stack

SolidJS 2 with `@solidjs/router` 2, whose `query()` is the read cache for every server read, Kobalte for the interactive
primitives behind the in-house wrappers in `web/src/components/ui/`, and daisyUI 5 on Tailwind 4 for
styling. The theme is dark-first on the brand palette (teal `#21cab9` on navy `#080c16`), and a
component names semantic tokens only, never a hard-coded color. Logic that decides what a page shows
lives in pure modules under `web/src/lib/` (the outline, the detail landing, the edit URL), unit-tested
without a browser, and the components render what they return.

## Reads and writes

Every server read is a router `query()` declared in `web/src/lib/` next to the fetch function it
wraps, such as `tagsQuery = query(listTags, "tags")`. A query's key is its name and its arguments, and
the router shares one fetch between every reader of a key. A component follows a read with `useRead`
(`web/src/lib/read.ts`), which hands it the data, the error, whether the first answer is still on its
way and whether a read is in flight, so each surface draws its own loading, error and denied states
([ADR-3446](/developer/architecture/decisions/adr-3446/)). A failed read is tried again three times with
backoff before its error shows, never a refusal (403). A read is read again when the tab comes back
into view, unless its answer is younger than the read's `staleTime` or it opts out. A component that
mounts after a key has answered starts from that answer, so a guard that waited for who is signed in
hands the page under it the same answer on its first render.

The router keeps an answer while a component reads it and for five seconds after, and the back and
forward buttons keep a page's answers for three minutes. There is no other cache. A write calls
`revalidate` with the key, or the start of the keys, it changed: `revalidate(tagsQuery.key)` reads
every tag read again. A write that goes on to show what it made (opens the new row, closes a form
over the list) awaits `revalidated(key)` instead, which resolves once the reads on screen under the key
have answered again. A query's name joins its group with a slash (`user-groups/members`), so
`revalidate("user-groups")` reaches every read of a group. A write that already knows the answer (an
inline create knows the row it made) sets it with `setRead`: every read of the key on screen shows it
at once, and a `revalidate` after it keeps that answer up until the server's lands.

A list that has never loaded is not an empty list. When its read has failed and there is nothing to
show, the shared list and outline pieces show the error, with no "none yet" line and no count
(`unread` in `web/src/lib/unread.ts`, `LoadFailed` for a list inside a panel). A list that loaded once
and failed to read again keeps its rows.
`LoadFailed` names what did not load and offers Retry, and a page with several small lists, as
Explore has, names all that failed in one message. A count or a "none" that depends on a list still
unread is left out.

A form's choice list follows the same rule. `FieldRow` and `Picker` take the reads their choices come
from (`read`) and draw `ListProblems` under the control, so an empty list says "none" only once it
has loaded. A list the person may not see says so and offers no Retry, since asking again cannot work.

## Whose answer it is

A proxy can answer for the server, with a success as well as an error. So `send` asks for proof that
the server wrote a reply:

- **An error,** any status from 400 up, is `application/problem+json` with `$schema` and the reply's
  own `status`. An empty error or a web page is a lost answer, so a proxy's own "not allowed" page does
  not read as a wrong password or a sign-out. The server's unknown route and wrong method answers are
  problem answers too.
- **A success in JSON** carries `$schema`, pointing under `/api/v1/schemas/`. The server puts it on
  every JSON answer the console reads. The one exception is what a webhook sender reads back at
  `/webhooks/{token}`, which the console never calls.
- **A success with no body** is a 204.
- **A live stream** counts only for a request that asked for one.
- **A redirected write** never counts. The server does not redirect one, so what comes back answers a
  different request, such as a list read in place of a save.
  After a redirected sign-in or sign-out the console asks `/auth/me` who is signed in, and goes by that.
  A sign-in counts only when the answer names the person who tried.

Anything else reads as "the server could not be reached".

A 204 has no body to carry a mark, and requiring a new header would refuse the answers of a server
from before this rule. So a proxy that answers a write with an empty 204 reads as saved.

## A read that did not answer

"None" is a claim about what the server holds, so only an answer makes it. The shared lists, a
person's panel and the Profile page's access cards say they are loading while a read is out, and say
so when it fails. The shared lists, a person's panel, those cards and the system page also offer to read again.

## When the session ends

A page belongs to the person `/auth/me` named when it loaded. When the server refuses their session, the
session gate (`web/src/lib/session_gate.ts`) shuts, and `SignInBox` opens over the page so what they
typed stays ([ADR-4194](/developer/architecture/decisions/adr-4194/)). Every request goes through one
`send` (`web/src/api/client.ts`), which asks the gate first, so a page writes no code for this:

- **Many refusals, one box.** Each refused request waits at the same gate.
- **Nothing is sent and nothing lands.** New requests and late answers wait. The live stream closes, and
  the timers in `lib/read.ts` and `lib/clock.ts` stop. Everything in the body but the box is `inert`.
- **A read is sent again** once the person is back, so a page never sees the refusal.
- **A write is not.** It answers with an error that says to try again. That covers the later steps of a
  save that was under way, whatever the person presses meanwhile.
- **The page opens again only for the same person**, by user id, and only when the id names one human
  both before and after. A guest, a machine user, an agent, an impersonated user, or a token that is not in the
  person's own list does not count. For anyone else the page loads fresh, without asking about unsaved
  typing.
- **Back and Forward are undone** before the router hears of them, so no page changes and no page asks
  about unsaved typing behind the box.
- **Other tabs follow.** The tabs share one stored value, `og-user`: who is signed in, or empty from a
  sign-out or the start of a sign-in until `/auth/me` has answered. Every request checks it first. Empty
  shuts the gate, somebody else's id loads the page fresh, and the same person's id opens the gate once
  the server agrees.
- **A sign-in that changes nothing puts them back.** `og-attempt` lists the sign-ins still out. When the
  last one gets no answer or a server error, the browser's cookie is the old one, so `og-unchanged`
  opens the other tabs without asking the server, which may not be there. A tab whose own session the
  server has refused stays shut. A stored token is cleared only once the server takes a sign-in: a token
  sign-in that is refused or gets no answer puts the earlier one back, unless another tab has stored one
  since. If the server took a sign-in and the read of who it was is lost, the other tabs stay shut.
- **A tab says what another tab took.** Before it loads fresh for somebody else, a tab notes whether it
  held typing (`lib/lost_typing`). The tab that starts a View as or Act as records it in
  `og-started-as` before the others hear of it. After the load, if the same person started one, the tab
  says that what was typed was not saved.

Signing out on purpose opens no box. It counts as done only when the server answers `204`, or `401` for a
session that was already over. The sign-in page and the box both draw `SignInForm`, so they always offer
the same ways in.

A form keeps its typing only if it is built once. A form drawn from what the person may do must not be
built again when `/auth/me` answers: `useMe` keeps the same object when nothing changed, and `FlatList`
builds its create form once each time it opens.

## Information architecture

Two layers, deliberately separate:

1. **Routes are flat and name the entity.** `/systems/{id}`, `/components/{id}`, `/products`,
   `/variables`: a URL addresses the thing, never where the menu files it, so a link survives any
   rearrangement of the sidebar.
2. **The sidebar groups those routes for browsing** (`web/src/lib/nav.ts`): Home, Explore, Alarms,
   Values (variables, secrets, files), Catalog, and Admin (users, roles, user groups, audit, approvals, outposts,
   platform health, settings), plus Simulation while a simulator is connected. A group is presentation,
   not a destination. An entry is shown only to a caller whose permissions open it, from the same
   check the route itself makes.

Every sidebar entry is one word, with two exceptions whose page has no good single word, User groups
and Platform health (`nav.test.ts` holds it). **Catalog** is one entry that opens a shell: a subrail
grouped by the fleet noun each catalog serves (Telemetry, Actions, Components, Systems, Locations,
Metadata) beside the routed page, and an overview at `/catalog` with a card per group
([ADR-0083](/developer/architecture/decisions/adr-0083/)).
The rule its grouping teaches: Telemetry is what you receive, Actions is what you send or run.

Endpoints and tasks are not sidebar entries: an endpoint is a panel on its component and is listed on
its outpost's detail, and a task has no console panel of its own.

## Explore and the detail views

**Explore** (`/explore`) is the one door into the fleet: an outline of locations with the systems that
sit at each, drawn from one projection, `GET /views/fleet`, rather than a component row per mark. Its
model is one pure function (`web/src/lib/outline.ts`) that nests the locations, folds single-child
chains, and counts systems by health; what may sit under a location is read from its type's
`allowed_parent_types`, never from a type's name. A location the reader may not open comes with no id
([ADR-3888](/developer/architecture/decisions/adr-3888/)), so the outline knows it by its path of names.
That key is never written to the browser or the address, and the row starts open on every visit.

A system and a location each have a **detail view** of their own
([ADR-4129](/developer/architecture/decisions/adr-4129/)). A system's is a location card above the system card, then tabs that are URL
facts (`?tab=`), Overview, Telemetry, Timeline, Relationships, and Configure for a caller who may change it. A component's Overview only sums up:
a list to filter or change is on another tab. A
location's view lists the systems there and what else is physically there, and is where the location is
configured. A component's view carries its location card. Explore still puts a location and its only
system on one row, and that row opens the system.

Where a thing is has one model and one drawing. `web/src/lib/location_path.ts` turns what the reads say into one
run of locations, outermost first, with an id only on the ones the reader may open. The top bar draws it as
its path, and `LocationPath` draws it everywhere else: the location card, a side panel, and a row in Alarms or
Simulation, where the locations above are cut short before the last one is. A page never builds a path itself.

A **blade** is the right-hand panel a list row opens (`BladeStack`). A fleet blade renders the detail
view's own body, so there is one way to look at a thing. While a blade is open the shell behind it is
`inert`: focus, the accessibility tree and clicks reach only the top blade.

Explore's view is in its address: `?open=<uuid>` is the root blade, bound by the same
`useDrawerAddress` the list pages use, and `?expanded=` lists the opened locations
(`web/src/lib/explore_address.ts`). Opening a panel adds a history entry; opening a location replaces
the current one.

**A name-shaped address** (`/web/components/mic-1`) resolves to the uuid and redirects, keeping its query
string, when it names exactly one visible entity; when it names several, the page says so and points
to Explore rather than guess.

## The edit lives in the URL

`?edit=1` on a detail address lands Configure already editing, and on a blade's address opens it
editing, behind the same `<resource>:update` permission as the Edit button
([ADR-0132](/developer/architecture/decisions/adr-0132/)). Leaving the edit
strips the parameter with a history replace, so a refresh keeps the mode and Back never re-enters an
edit someone left (`web/src/lib/editurl.ts`). On a list page `edit` belongs to the open panel, so
opening or closing a panel drops it too (`web/src/lib/drawer_address.ts`). Every state a URL reaches is one the
[docs screenshot pipeline](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/docs-with-everything.md) can capture.

One edit slot per host knows an editor is open, and four rules hang off it: a delete invalidates every
read that held the row, a failed save keeps the editor open with the server's reason beside Save,
nothing drops typed text, a staged change or a running save without saying so, and a blade's fields hold
still while its save is on the way. A page reads its data again each time its browser tab is come back
to, so an editor never copies the stored rows into its draft and resets it when they change. A list
editor keeps only the changes and lays them over the rows as they now read (`web/src/lib/staged.ts`). A
form is built once and fed the live row, never built from it, or each read would build an empty one. An
open form that can be read again under the person fills from the new row only while it still holds what the
old row held (`web/src/lib/follow_server.ts`). Every form save follows one rule: it sends what the person
changed since the form opened or last saved, compared with what the form held then, never with the
server's newest. A changed route id
keys a fresh Configure face, so one entity's half-typed edit never shows under another.

One leave guard holds typed text and running saves (`web/src/lib/leave_guard.ts`), so a page writes none of its own.
The Configure tab, each blade and each drawer register two facts: something is typed, and a save is
out. Typed text is read off the fields themselves (`web/src/lib/drawerdraft.ts`), so a new form is
covered with no wiring. While a panel or Configure is editing, a changed select, checkbox or picker
counts too. A list that is staged with buttons (grants, members, tag values) binds the slot's `dirty`.
A New drawer counts typed text only. The router, a page reload, the tab rail and the blade stack ask those facts:

- **Typed text** is asked about before a link, Back, a reload or a close drops it.
- **While a save is out**, Cancel, Escape, Close and a click outside do nothing.
- **After 10 seconds with no answer** the panel says the save is still going, and those exits work
  again, with no question: what was typed has been sent. Configure's **Edit** stays off until the
  answer is in, so a second edit cannot change what the first goes on to send.
- **A save that lands late**, after the person left, shows a toast. A refusal is always said, a
  lost answer says the save may or may not have happened, and nothing late moves them off the page
  they went to.
- **A save of several requests** is judged as one: everything saved, nothing saved, or part of it.
  A slot's `save` gets a `step` to send each request through; a form in a panel runs its save with
  `createFormSave` and binds its `tell`. Without it each request is reported by itself.
- **A redirect** (`/components` to Explore, a name to its uuid) is part of the move already
  answered for, so it goes through `pass()` and asks nothing.

## Tooltips, not prose

An operator surface carries no explanatory paragraphs under its labels
([ADR-0127](/developer/architecture/decisions/adr-0127/)): every explainer rides its label's `(i)` tooltip (`InfoTip`),
reachable by keyboard as well as hover, so the page teaches on demand and stays scannable.

## The renderer contract: ViewResult and the views BFF

A page built into the console reads through its **typed routes**: a component's alarms panel reads
`GET /components/{name}/alarms`. A small set of composed reads, the views BFF, serve a screen whose
shape no row read gives: `GET /views/fleet` for Explore and Home, `GET /views/platform` for Platform
health, `GET /search` for the `⌘K` command palette.

Where a surface draws samples, it binds a [view binding](/developer/architecture/views/), whose answer is a
`ViewResult`: typed series per entity and key for a metric or a property, a page of rows for events and
logs. `createViewBinding` (`web/src/lib/binding.ts`) reads the history through the router's read cache, then
folds in the live rows from the tab's one `/views:watch` stream, so a chart moves as the server
records rather than on a poll. Platform health's sparklines are drawn this way.

### Widgets

A widget is a piece of a page that is told what to read. Each one
(`web/src/components/widgets/`) takes a view binding and its own `options`.
`web/src/components/widgets/widget_types.ts` maps each type name, written as a
[dashboard document](/developer/architecture/dashboards/) writes a widget's `type`, to its component and
the reader of its options. It is a fixed list in the console: nothing is loaded at run time. A dashboard's
options are whatever its writer sent, so each reader keeps what it understands and leaves out the rest.

All of them read through `createViewBinding`, so they stay live and share the tab's one stream. Each
fills the box it is put in. An entity the reader may not see and one that does not exist read the same.

Three draw metrics:

| Type | What it draws | Options |
|---|---|---|
| `metric-chart` | A chart over the binding's range, one line per entity (and instance). Each key gets its own chart, so two units never share an axis. The legend names every line and reads its value, the latest or the one at the cursor | none |
| `sparkline-row` | A row per entity and key: the name, a small line, the latest value. The line moves under the other two in a narrow box | none |
| `metric-card` | A card per entity and key with its current value and unit | `sparkline: true` adds the line. `thresholds` colors a value and marks it with a warning sign: a list of `{ value, tone, when }`, where `tone` is `warning` or `error` and `when` is `above` (the default) or `below` |

Units and labels come from the metric catalog. A window with no samples says so and never shows a zero.

A line's look is one of the three colors of the console's value palette (teal, violet, berry), then the same three
dashed, then dotted. The name is always beside it, so color is never the only clue. Past nine lines on one
chart the looks repeat; a sparkline row names each line on its own row instead.

Two draw properties. Both work out stretches of one value from the changes in the window and the value
carried into it, so a binding's `step_seconds` is left off.

| Type | What it draws | Options |
|---|---|---|
| `property-timeline` | A row per entity, key and instance: its value bands over the window and its latest value. All rows share one time axis. More changes than a bar can show draw as one band that says how many | none |
| `property-distribution` | For each row, one bar stacked by each value's share of the time, and under it each value with a dot and its share. How many times it took that value and when it last held are on the value's hover. A value held under 1% of the time is not listed: its slice stays wide enough to see, and the bar names every value on hover, keyboard focus or tap. More than 8 such values share one hatched slice. Time before the first known value is not counted | none |

Rows are grouped under their device, so a key read once per endpoint names just the endpoint on each row. With several keys, a key read per endpoint is a group named once above its rows, and a key with no endpoint is a row of its own beside it.
Each row also shows the age of its value behind a clock, with the words on its hover, and has the menu a value has in the Telemetry list:
Source, History (which opens the value on its page) and "Alarm on this".

A value takes a plain color from its position in the property type's declared values, so each is the same in every row and
every view, and a word such as on, off or yes is never read as good or bad. Our own connection properties are the exception:
`session-state`, `link-state`, `icmp-reachable`, `endpoint-reachable`, `endpoint-responsive` and `tcp-open` draw up (or open) in
green, down (or closed) in red, and a session's rejected in amber and establishing or recovering in blue. On the light theme
bars and lanes use brighter fills than the text colors.

Two widgets list rows, newest first. Each row is the console's one occurrence row: time, kind, owner when the
binding spans several entities, and a message on one line that opens into the full detail.

| Type | What it draws | Filters |
|---|---|---|
| `event-list` | An event binding's events, live | key: a pick from the binding's keys, or typed when it names none |
| `log-list` | A log binding's lines, live | severity at least, and source |

A filter is added to the binding, so the server narrows the read, and it never widens what the binding
already asks for. A list holds the binding's `limit` rows, 100 when it has none, and says "Newest" with
the count when older ones are left out. The source picker offers the sources of the rows on screen. In a
narrow box the message goes on its own line. The live stream carries no source, rule or alarm for an
event, so the list reads again a moment after one lands.

A read that fails says so in plain words, with Retry when trying again could help.

## Live data: one stream per tab

Each tab holds one live stream, `/views:watch`, and the server says on it what changed; the console
does not poll ([ADR-2731](/developer/architecture/decisions/adr-2731/)).
Two kinds of read ride it, both through the tab's one hub (`web/src/lib/live.ts`):

- **A read of state** (a system's health, its slots, its members, an outpost's endpoints) is a
  `liveRead`: the router's `liveQuery` over a read and the `topics` it shows, such as `system:<id>` or
  `outpost:<name>`, followed with `useRead` like any other read, or with an async memo
  ([below](#a-long-live-list-solid-2s-own-async-tools)). A `changed` notice for a topic reads it again through
  the route it already reads, debounced 250 ms, so a burst of writes is one request; a `reset` (the
  stream could not resume) refetches everything the topics show. A topic the stream names `gone` (its
  entity was deleted, or no longer resolves for the caller) refetches its query once, so the page shows
  the route's answer, and is left off every later connection; the page's other topics stay live.
- **A chart of samples** is a view binding (`createViewBinding`), which folds the stream's rows into
  the history it read.

The hub owns the connection. It reconnects with jittered exponential backoff (1 s doubling to 30 s, so
tabs do not all land together after a restart), closes the stream in a tab hidden for 30 s and resumes
it from where it was on focus (a browser allows a few sockets per origin over HTTP/1.1), and only while
no stream delivers (a refused open, the per-user cap, a buffering proxy that holds the first event past
10 s) does it refresh what it holds every 30 s. A slow-changing read (a catalog, a setting) follows
nothing and is read again when a page that shows it opens. A configured presentation, such as a severity level's label and color,
resolves in the browser from its catalog read, so a result never bakes it in.

A vitest guard (`web/src/polling-guard.test.ts`) fails on a `refetchInterval`, a `setInterval`, a
`new EventSource` or a `setTimeout` that re-schedules a read anywhere in `web/src` but `lib/clock.ts`
(the tick that moves ages on screen), `lib/live.ts` and `lib/read.ts` (the retry backoff, and the timer
behind a page's `refetchInterval`). The pages that still poll while they move over
are listed in `web/src/polling-allowlist.json`, and the list only shrinks: a file on it that no longer
polls fails until it is taken off. The system page is the first moved, and an outpost's endpoints
follow its `outpost:<name>` topic; the commands in flight, the
simulation page, the component, endpoint and location pages, alarms, the sidebar and inbox, and the
rule lists follow.

## A long, live list: Solid 2's own async tools

`useRead` hands a surface plain fields and draws its loading state where it always has. A page that
shows a long, live list does better with Solid 2's own async tools, which the outpost's detail uses
first (`web/src/components/OutpostEndpoints.tsx`, #3579) and the rest of the console's move to Solid 2
follows:

- **The read is an async memo over a `liveRead`**: `createMemo(() => outpostEndpointsLive(name))`.
  It is the same router live query a `useRead` would follow, on the same hub and topic, so it reads
  again on a notice and never on a timer. The memo is pending until its first answer.
- **A `<Loading>` per section, inside a `<Reveal>`.** Each section that reads the memo sits in its
  own `<Loading>` boundary, so the facts around it (read with `useRead`, outside the boundaries)
  render at once and only the sections wait. `<Reveal order="together">` shows the sections in one
  step, rather than one popping in before another. An `<Errored>` boundary around them shows the read's
  error in their place.
- **A projection keyed by id for what the rows draw.** `createProjection` turns each answer into a
  store keyed by the row's id and reconciles the next answer into it: a row whose fields did not
  change keeps its element, and only the field that changed in one that did updates. A group's open
  state and its "Show more" live outside the rows, so a refetch keeps them.
- **Derive from the plain answer, draw from the projection.** The counts, groups and filters read the
  memo's plain answer, so each tracks one read rather than every field of thousands of rows (Solid
  warns about a computation that tracks thousands of sources). A row looks itself up in the projection
  by id to draw.
- **A deferred search.** `createDeferred(() => term())` lets typing stay instant while the filtered
  list follows a beat behind; `isPending(() => searched())` dims the old results while it catches up,
  instead of flashing an empty list.
- **Time is the page's clock.** Whether a row is stale is worked out against a ticking `createClock`
  (`lib/clock.ts`) and the freshness window the read carries, never a request.

Reach for this shape when a surface lists many rows that change under it. A form, a single entity's
facts or a short list stays on `useRead`.

## Handing the console to omnibot

[omnibot](/developer/architecture/ai/) opens in a panel from the top bar or the command palette. Each prompt
hands it the page the person is on as a reference, never what the console rendered: its route and
arguments, with a detail page's uuid replaced by the entity's name or address. The panel shows that
reference above the composer and reads it at send time, so a prompt follows the person, and dismissing
it leaves it out of one prompt
([ADR-2162](/developer/architecture/decisions/adr-2162/)).
Each turn's reasoning and tool calls fold into one collapsed block, a tool with a renderer shows its
result the way the console shows that thing elsewhere, and a call waiting on the person is a confirm
card.

## Home

Home (`/`) is a row of tiles, each a real scoped read: Locations, Open alarms, Need attention and
Systems from the fleet projection, and Outposts and Platform for a caller who may read outposts. A tile
opens the page behind it, and one that cannot count says why (loading, an error, a permission it
lacks), never a dash.

## Limits today

- **No operator-built dashboards.** Pages are coded in the console; there is no canvas where an operator composes widgets from a binding, a renderer and a field mapping. Tracked in [#1826](https://github.com/hyperscaleav/omniglass/issues/1826).
- **No page draws the widgets.** They are built and tested, and nothing in the console places one. Tracked in [#1833](https://github.com/hyperscaleav/omniglass/issues/1833).
- **`event-list` names an event's rule but does not link it.** The view's row carries the rule's name and no id. Tracked in [#1832](https://github.com/hyperscaleav/omniglass/issues/1832).
- **`event-list` has no alarm timeline on a system.** The view's row does not say which component the alarm is on. Tracked in [#1832](https://github.com/hyperscaleav/omniglass/issues/1832).
- **A property widget keeps only its first 8 devices current.** Each of those reads its ages and menu when it opens. It also follows one live topic. Any other device reads them once, when you point at it or tab to it, and its ages then count on from that read, even while collection still checks the value. Tracked in [#4421](https://github.com/hyperscaleav/omniglass/issues/4421).
- **No timeline or health widget.** A page's Timeline draws one component or system, and no widget does. Tracked in [#1832](https://github.com/hyperscaleav/omniglass/issues/1832).
- **A new row in `event-list` is short for a moment.** The live stream carries no source, rule or alarm, so they appear when the list reads again. Tracked in [#4371](https://github.com/hyperscaleav/omniglass/issues/4371).
- **The list widgets cannot filter by message text, and `event-list` cannot filter by severity or source.** A view binding does not read by them. Tracked in [#1832](https://github.com/hyperscaleav/omniglass/issues/1832).
