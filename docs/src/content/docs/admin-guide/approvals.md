---
title: Approvals
description: "The list of changes a person has to approve: what a driver's match found for a service's records and what a switch sees on its ports, approved or rejected several at a time."
sidebar:
  order: 150
---

Some changes should not happen by themselves. When a driver's match finds which component a service's
record is, linking the two brings values in and lets commands out, so a person decides it. When a network switch sees a
component on one of its ports, connecting the two changes which outage explains which, so a person decides that too. Each proposal
goes in **Admin > Approvals** and is **pending** until someone says yes or no.

## What is pending

Each row is one item. **Kind** and **Record or port** say what changes. **Matched on** is the field the match
compared and its value, such as "Serial number SN4", or what the switch's tables say. **Links to** is what approving links it to. When that
is a system with a slot that asks for this service, the row names the slot too, such as "Slot: Meeting service", and
approving [fills it](/concepts/fleet/relationships/#how-a-service-fills-a-slot). No slot is named when none fits, or
when several do; approving then makes only the link. And
**Proposed** is since when. On a phone, or anywhere the list is too narrow for a table, each item is stacked
instead, with the same facts in the same order, so what it links to is in view before you approve.

Most items come from the [driver's match](/concepts/fleet/relationships/#when-a-driver-matches-its-records):

- **First match.** A record has no link yet, and one thing fits it. Until you approve it, no page shows the
  record's values and no command goes through it. The values are kept: once you approve, what the service
  reported since the proposal shows. A system can match through a component in it, and the
  row names that component, such as "on Touch Control".
- **Ambiguous match.** A record fits two or more things, such as two codecs with the same serial
  number. Nothing is linked, since a guess could put one codec's values on another. You pick the one it
  is, then approve.
- **Link move.** A record is linked, but the match now finds something else for it. The link stays
  where it is until you approve. Approving ends the old link (it stays in the history) and makes the new
  one. The row says where the link is now, such as "Linked now: Codec 3, HQ / Boardroom". This is also how a link a
  person made shows a disagreement: the match never changes it, it only asks.
- **Re-point.** A record has no link, but it says the same thing as another record of the same service
  that is linked. This happens when a service gives a device a new ID. Approving moves the link from
  the old record to the new one. The row says which ID it replaces, when you
  can see what that one is linked to.

The rest come from a [switch's own tables](/concepts/fleet/core-entities/#proposed-connections-discovery-proposes-an-operator-decides):

- **Proposed connection.** A network switch sees a component on one of its ports. The row names the port, the switch and
  the component, and the entries that say so, such as "LLDP neighbor cam-1". An entry that names another port
  says which. Approving connects the two.
  - **When it is a move**, the row says which connection approving ends, such as "Ends: connected to, on port ge2". The
    old one ends and the new one is made at the same moment. A connection another component has on the same port stays,
    since a port can lead to several. If that component is gone, end its connection on its **Relationships** tab.
  - **When the switch sees one device on a port and two components are proposed there**, each row names the other: "One
    device on this port, also proposed: Touch Panel". At most one is right. Approve that one and reject the other.

An item goes away by itself when its record gets linked or its connection is made some other way, or when the match or
the switch finds something else.

## Who can decide

A link lets a service write about a component, and lets people send the component commands through the
service. So deciding on one, yes or no, takes rights on
[both sides](/concepts/access/identity-access/#who-decides-a-link):

- **For a component:** `component:update` and `command:issue`, on the service and on the component.
- **For a proposed connection:** the same two, on the switch and on the component. A move takes them on both ends of the
  connection it ends too.
- **For a system:** `component:update` on the service and `system:update` on the system. A system takes no
  commands itself.

This is the same for every kind of item. The [roles page](/admin-guide/access/roles/#roles) shows which roles
hold each of these permissions.

**If you hold only one side, you still see the item.** You see every item of a service you may update. You
also see an item that proposes a component or system you may update, when you can read the service. A proposed connection
shows when you can read both the switch and the component and may update one of them. The row
says what you are missing and on what, such as "Missing command:issue on UCC Platform", and it cannot be picked.
Give that line to whoever hands out access, or ask someone who holds both
sides to decide it. On a service's own page, what you are missing on the service itself is said once, below the list.

**Rejecting takes the same rights as approving.** For an ambiguous match, both take rights on the service and on
at least one of the things to choose from.

A row names only the choices and the locations you may read: one you may not read is left out, and the row
says how many it left out ("and 2 you cannot see"). When you can see none of them, the row cannot be
picked. The API says the same in `can_approve`, and what you lack in `missing`.

## Find and decide

- **Filter by kind** with the buttons at the top, **by service or switch** with its picker (it shows when more than one
  has something pending), or **by location** with the location picker. A location
  keeps the items whose choices or current link sit there or below it. All three are in the address, so a
  filtered view can be shared as a link.
- **To connect a whole switch**, pick **Connections** and the switch, tick every row from the header, and approve.
- **Pick several rows** with their checkboxes (or every one you may approve, from the header), then **Approve** or
  **Reject**. Each item is decided on its own, so one that is refused does not stop the rest. A note
  above the list says how many went through and why any did not.
- **An ambiguous match needs a choice.** Pick the one it is in its row before you approve it. Each
  choice shows where it is under its name, so two with the same name are told apart, and you can type
  a place to find one.

Approving makes the relationship the item proposes, marked `by: proposal`. It starts
[when it was first proposed](/concepts/fleet/relationships/#how-a-match-is-found), not when you approve it, so
taking a few days to decide loses nothing. The slot fills when you approve, not before. For a move, the old link ends at that same time,
and the service leaves the slot that link filled. From then on it is pinned
like a link made by hand: the match never moves or ends it. Rejecting hides the item until the match
finds something different for that record, so the same question is not asked twice. A rejection answers only what the match found when you rejected it: if the match later changes its mind and
then comes back to the same answer, the item is pending again. A rejected connection is not proposed again, however
often the switch sees it. The same component on another port is a new item.

Every approve and every reject writes a row in the [audit trail](/admin-guide/access/audit/), in the
same step as the change: who decided, what kind of item it was, the relationship it made and when that starts.

**To set up one platform, use its own page.** A service's **Relationships** tab lists what is pending first, and
the tab says how many. They are the same items, for that service alone. Tick every one from the header and approve in
one go. More than 500 are sent in parts, and the page says how far it got. See
[setting up a platform](/concepts/fleet/relationships/#setting-up-a-platform). The page of the component or the
system the link would go to lists the item too.

A pending record is not also shown as **unmatched**. It is unmatched again when you reject it, or when nothing is
pending for it any more.

## The API and the CLI

- `GET /approvals` lists the items (`omniglass approval list`), with `kind`, `upstream` (the
  service or the switch), `component` or `system` (either end of the link) and `location` to filter. `matched_on` has the `field`, the `value` and the `components` that
  carry it, each choice's `slot` is the slot approving fills, `proposed_at` is since when the match has found it, `permissions` is what approving or rejecting takes on
  each end, and `missing` is what you lack of that. A `proposed_connection` has no
  `matched_on`. Its `connection` has the `kind`, the `upstream_port`, the `evidence`, the connections it `ends` and what is
  `also_proposed` on the port.
- `POST /approvals:approve` approves up to 500 at once (`omniglass approval approve`). An ambiguous
  match names its `choice` by the uuid the list gives it, never by its name, since two choices can
  share a name (say a `codec` in each of two rooms). A name, or a uuid that is not one of the choices
  you can see, is refused. The console lists each choice by its name, with where it is on a line under it, and sends the uuid.
- `POST /approvals:reject` rejects up to 500 at once (`omniglass approval reject`).

Each answer says, for each item, whether it was approved, rejected or refused, and why. An item that
changed since you read it is refused, so read the list again to see what is pending now. That includes a system whose slot
has been filled or taken away since, and a proposed connection that would now end another one: approving never does what
you were not shown.

## Limits today

- **The list shows the newest 1,000 items.** Decide some and the rest come up. The kind filter and
  the location filter both look through every item before the list keeps the newest 1,000.
- **The match stops counting at 21.** A record that fits more than 20 things names the first 20 it found
  and says there are more (`more` in the API).
