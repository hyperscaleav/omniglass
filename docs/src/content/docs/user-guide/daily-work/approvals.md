---
title: Approvals
description: "What Omniglass found and is waiting on you to approve or reject, such as a component plugged into a switch port, and how to decide many at once."
sidebar:
  order: 204
---

Omniglass does not change your fleet's record on a guess. When it finds something it is not sure of, it
writes an **approval** and waits. An approval is a change that is **waiting** for a person. A person
**approves** it, and Omniglass makes the change, or **rejects** it, and Omniglass never makes it. Both are
final, and each leaves an audit row naming who decided.

Today the one kind is a connection found on a network switch. Omniglass reads the switch's table of neighbors
and the addresses it learned on each port. When a component's name or address is in them, it proposes "Switch 1
connects Camera 1 on port ge2" with the table rows that say so. See
[proposed relationships](/concepts/fleet/relationships/#proposed-relationships) for how that works.

## The Approvals page

**Approvals** is in the main menu. A number beside it counts the waiting items you may approve or reject. There is no number when you
can decide none, even if items you can read are waiting. (The API calls this `approvable`.)
The page still lists everything you can read. Each row says in one sentence what approving it would do,
where it is, when it was proposed, and the evidence behind it. If you can decide nothing on a page, it has no
Approve or Reject buttons.

- **Filter** by state (Waiting, Approved, Rejected or All), by kind, and by location. A location includes
  everything below it.
- **Tick** the rows you want and press **Approve** or **Reject**. Ticks clear when you change page or
  filter, so a decision holds only the rows you see. Every ticked row is decided on its own.
  After, the page says how many were done and names each one it refused, with the reason.
- **A row with no tick box** is one you may not decide. It says what you lack, such as *You need update
  access to Switch 1*. To decide a connection you need what making it by hand needs: update on the component it
  connects, and on the switch too where the connection's type says so.
- **A decided row** stays in the list under Approved or Rejected. A rejected connection is not proposed again.
  The same component on another port is a new proposal.

An approval about something you cannot read is not listed. You see a count of them in `hidden` on the API, and
no name. Asking by both a component and a location does not count an item whose component you cannot read.

## From the API and the CLI

| What | Route | CLI |
|---|---|---|
| List | `GET /approvals` | `omniglass approval list --state waiting` |
| Approve | `POST /approvals:approve` with `ids` | `omniglass approval approve --ids '["<id>"]'` |
| Reject | `POST /approvals:reject` with `ids` | `omniglass approval reject --ids '["<id>"]'` |

A decision takes 1 to 100 ids. The answer has one result for each id: approved, rejected or refused, with a
plain reason for a refusal. An id you cannot read is answered "Not found", the same as one that does not exist.
When an approved connection moves a component from another port of the same switch, the old connection ends,
and the answer returns it in `ended`.

## Limits today

- Connections found on switches are the only kind of approval. Another source adds a kind by adding a table and
  one registry entry in the code, not by configuration.
- A page holds up to 200 items, and you page with `limit` and `offset`.
