---
title: Your inbox and alarm subscriptions
description: "Read the alarms you are told about in your inbox, and subscribe yourself to the ones you care about: a personal rule, tested against your own recent alarms."
sidebar:
  label: Your inbox
  order: 6
screenshots:
  - id: notifications-inbox
    path: /web/inbox
    alt: "The inbox: the lab's silent outpost's Outpost silent alarm, told to the admins and through your Fleet alarms subscription, then the DSP's Reachability lost and the Response slow of the signage display and the Hall's amplifier, each with its subject, the component, the raised chip and the rule or subscription it came through, with Unread only and Mark all read above them."
    # The capture waits for the dev user's inbox to hold the silent outpost's two
    # entries and the training scene's three raises beside its healed alarm
    # (capture.sh), so the page is the same populated one every time. Two regions of each entry move with the capture's clock and are masked, nothing
    # else is (#2292): the message text (it quotes the raise time) and the meta
    # line (the entry's relative age changes the width of the chips that follow
    # it), each a box the layout pins. The title, the strip with the counts, the
    # buttons, the entry's subject and its unread dot stay in the baseline, so a
    # change to the inbox page's layout or labels fails the gate.
    mask:
      - "[data-testid=inbox-entry-text]"
      - "[data-testid=inbox-entry-meta]"
  - id: notifications-inbox-empty
    path: /web/inbox
    # The fleet viewer, signed in by the capture (capture.sh): no action rule tells them
    # about the platform's alarms, so their inbox is genuinely empty, the same page every
    # capture. Nothing on it moves, so nothing is masked: the empty state's text and its
    # Subscribe to alarms button are gated, where the populated shot above gates the list (#2292).
    as: viewer
    alt: "The inbox of a person nothing has been told to: Your inbox is empty, what reaches it (a group notification or your own subscription), and the Subscribe to alarms button."
  - id: notifications-subscribe
    path: /web/profile/subscriptions
    steps:
      - action: click
        selector: "button:has-text('New subscription')"
    alt: "A new alarm subscription: its label, the transitions it fires on, the when it judges with the facts it may name, the channels it tells you on, and the test against your own recent alarms."
---

Omniglass tells people about alarms in two ways, and both end up in the same place: **your inbox**.
An admin can point a rule at a group you belong to ("the on-call group gets every critical alarm"),
and you can **subscribe yourself** to the alarms you care about. Either way you are only ever told
about an alarm on a component you can read, and an entry about a component you lose access to
disappears from your inbox ([alarms and actions](/architecture/alarms-actions/#people-group-and-person-targets-and-the-inbox)).

## Your inbox

The bell in the top bar counts what you have not read, and opens **Inbox**: newest first, each entry
the alarm's rendered message, its component, and the rule that told you. **Mark read** marks one,
**Mark all read** the rest, and **Unread only** filters to what is left. Opening an entry's component
marks it read too.

::screenshot{#notifications-inbox}

A person nothing has been told to yet sees the empty state instead, with the way in: **Subscribe to alarms**
opens your subscriptions, below.

::screenshot{#notifications-inbox-empty}

From the CLI:

```bash
omniglass auth me notification list --unread      # newest first, with the unread count
omniglass auth me notification markRead <id>
omniglass auth me notification markAllRead
```

Each entry is the message the alarm's transition rendered (its subject and text) and the alarm it is
about. Reading or marking an entry is yours alone; nobody else can mark your inbox. Who an entry was
for is shown to you and to admins, and withheld from anyone else who can see the alarm.

## Subscribe yourself

In the console, **Profile, Alarm subscriptions** lists your own subscriptions; **New subscription**
opens one. Write its when with the facts it may name listed under it, then **Test**: the draft is
judged against your own most recent alarms, each marked would-have-told-you or not, before you save
anything.

::screenshot{#notifications-subscribe}

A **personal rule** says which alarms you want to hear about: on which transitions (`raised`,
`cleared`, or both), when (a predicate over the alarm's facts: `component`, `location`, `severity`,
`severity_rank`, `message`, ...), and how (`inbox`, `email` to your directory address, or both).
It tells you alone and names no target.

```bash
omniglass auth me action-rule create --name my-boardroom --on '["raised","cleared"]' \
  --when 'location == "Boardroom" && severity_rank >= 40' --channels '["inbox"]'
```

Before you rely on it, **test it**: `test` judges the rule against your own most recent alarms and
says which it would have told you about, and a draft `--when` or `--on` tries an edit before you make
it. It sends and saves nothing.

```bash
omniglass auth me action-rule test my-boardroom
omniglass auth me action-rule test my-boardroom --when 'severity_rank >= 50'
```

`update --enabled=false` pauses it, and `delete` removes it. A rule only ever matches an alarm on a
component you can read at the moment it is raised or cleared, so it can never tell you about
something your grants do not show you, even with a `when` of `true`. Subscribing takes
`notification:subscribe`, which every viewer has unless an admin's custom role withholds it.
A person owns at most 50 subscriptions.

## Opt out of a group page

If an admin allows it on a rule (`opt_out_allowed`), you can stop that rule telling you through a group
you are in, and start it again:

```bash
omniglass action-rule optOut weekly-digest
omniglass action-rule optIn weekly-digest
```

A rule that does not allow it refuses (an on-call page usually should not be opted out of), and a
rule that names you directly still tells you. A rule allows it only when an admin says so (it is off by default), and
an admin turning it off again withdraws every opt-out from that rule.
