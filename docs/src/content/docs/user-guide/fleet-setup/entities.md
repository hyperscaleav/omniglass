---
title: Fleet editing
description: "Opening an entity's blade, drilling into its children, and creating, editing, or deleting through the footer action bar."
sidebar:
  order: 302
---

Once you have [found an entity](/user-guide/basics/fleet/), you open it, read it, and change
it the same way everywhere in the console.

## Open an entity

Click a row to open its **blade**, a panel that slides in from the right with the entity's
details. From a blade you can drill into a child (it stacks another blade behind the first),
step back with the breadcrumb, or **Expand** to the entity's own page: a fleet entity opens
its [detail view](/user-guide/basics/fleet/#a-systems-view), an identity entity its full detail. The page has its own URL, so it is
shareable and bookmarkable. A row opened on a list page (any catalog page, users, roles,
secrets, variables, outposts, files, alarms) is addressed too: its drawer puts
`?open=<the row's name or id>` in the URL, so you can [link a colleague to it](#link-a-colleague-to-an-open-drawer).
A component's page can also be addressed by its name. A name is unique only within where the component
sits, so when more than one component answers to the name typed, the page says so and lists them, each by
its label with the location it sits at, each linking to its own page.
Rows are keyboard-operable: Tab to a row and press
Enter to open it.

::screenshot{#entity-blade}

A fleet entity's blade (a location, a system, a component) is its detail page in a side
panel: the same card, the same tabs (Overview, Telemetry, Timeline, Relationships and Configure on a system or a component, Overview and Configure on a location) and the same actions,
reflowed to the narrower panel, so you never leave Explore to answer a question about an
entity. Switching a tab inside the blade changes only the blade; the page behind it keeps its
own address. A blade has no breadcrumb, so where the entity sits is said by a location card
with the path above it. Opening something from inside a blade (a system a component serves, a
component in a system's Alarms) stacks another blade over it. Edit and a ⋯ menu holding Delete sit on the
**Configure** tab's rail, as on the page; Delete asks first and is gated by your permissions
on that row. A caller who can only read the entity finds the same form on a tab named **Details**, with the label, classification, placement and tags read-only: no Edit, no Delete. **Expand** still opens the page, for its breadcrumb and its shareable address.

The identity pages (Users, User groups, and Roles) use the same blade, and there drilling crosses entities: from a
user you open a group's blade over it, and from a group you open a member's user blade, each stacking so you can
trace where access comes from without leaving the page. Each page roots one entity and drills one direction (a
user's groups, a group's members), so the stack stays shallow and the reverse relation on the far blade is a
read-only reference.

## Link a colleague to an open drawer

An open drawer has an address. Open a rule on **Event rules**, and the address bar reads
`/event-rules?open=disk-nearly-full`: the row's name, the same one its API route and the CLI take
(a user, role or secret is addressed by its id). Copy the address and send it, and your colleague
lands on the list with the same drawer already open. A reload keeps your place, and **Back** closes
the drawer and leaves you on the list, since opening is a step in your history. Closing the drawer
clears the address. The address composes with the page's other state, so a filter or a sort in the
address survives opening and closing. A blade you drill into from the drawer is a quick look and is
not in the address.

An address that names nothing (a rule that was deleted, or one you may not see) shows the list with a
notice, not a blank drawer. The notice reads the same either way, so it does not reveal which.

## Edit through the footer action bar

A blade opens **read-only**, and the header is chrome only (back, full-page, close). A fleet
blade (a location, a system, a component) is its detail view, so it edits as the page does: on its
**Configure** tab, whose tab rail carries **Edit** and a **⋯** menu holding **Delete** behind a confirm (see
[Configure](/user-guide/basics/fleet/) and [what is in the way](#delete-and-what-is-in-the-way)). The rest of this section is the identity and catalog blades, whose
actions live in the blade's own **footer action bar**: **Edit** turns the whole blade live in place,
its profile, members and grants.
On an identity blade, **Edit** (right) opens edit mode: the profile becomes inputs, the members and grants go live, and the right
cluster swaps to **Cancel** and **Save**. Changes stage locally so you can check your work first; **Save**
commits them together, **Cancel** discards them. The **destructive** action sits on the **left** and is always
available, with no need to enter edit mode: a red **Delete** for a group (a user instead has the escalating
[lifecycle](/admin-guide/access/users/) of **Disable**, then **Archive**, then **Purge**, so its left slot is
**Disable / Enable** and the stronger steps sit in the kebab), each behind a confirm. Secondary actions like **Impersonate** fold into a
**⋯** menu. A button shows only to someone who may use it, so a blade you may only read has none. An **official**
catalog row's footer shows one "Official, read-only"
note ("Official: ships with Omniglass and updates with it." on hover) in place of both buttons. Component types and
location types are different: someone who may edit them keeps Edit on an official row, which saves your own version, and
the note reads "Official, edits save as your own version".
A blade with no actions at all (a role) shows no bar.

The same bar carries **create**. A form that opens in a slide-over (New user, New tag, Upload
file) or as its own blade (New endpoint) puts its **Create** button in the bar at the foot of the
panel, never floating after the last field. On the create faces and the event rule form it stays enabled and, pressed with a gap, names what is missing; the older slide-over forms still grey it out until the form is complete. **Cancel**
sits beside it on the forms that offer one; where it does not, the header **x** closes the panel.

## Delete, and what is in the way

Nothing you create deletes itself. Only a **Delete** button you press, and confirm, removes it:
going back, cancelling, leaving a page or a save the server refused part way never do
([ADR-3881.2](/developer/architecture/decisions/adr-3881-2/)). The server cleans up only what it
manages itself, such as old samples past their retention and expired sessions.

A form you are filling in keeps what you typed while the page reads its data again, even when
someone else changes the same record.
One form does not do this yet. On a standard's page, a rule form closes if someone renames the rule.
If the rule moves between **Health rules** and **Other event rules**, what you typed is replaced by the
saved values ([#4441](https://github.com/hyperscaleav/omniglass/issues/4441)).

A side panel (a new or edit form, say) that holds something you typed and have not saved asks
**Discard what you typed?** before Escape, a click outside or its close button closes it.
**Keep editing** takes you back; **Discard** closes it. A panel with nothing typed closes at once,
and so does the form's own **Cancel**.

When the server refuses part of a save, what it had already taken stays saved; the refused part and
anything after it are not. The form says which part was saved
beside **Save** (**Saved the new name, but the server refused the label**, then why), shows what is
stored now, and the next **Save** sends only what is left. **Cancel** does not undo what was saved.

A blade and the **Configure** tab ask too, with **Discard your unsaved changes?**: a blade before
you close it, and Configure before you follow a link, go back, reload or switch tab. A change you picked
and did not type counts too: a role grant, a member, a tag value, a checkbox or a menu choice. Only
what you changed counts, so a page opened from an edit link and left as it was asks nothing. While a save
is still going, **Cancel**, Escape, close and a click outside do nothing. After 10 seconds with no
answer the form says it is still saving, and they work again. If you leave before the answer, a
message tells you how a slow save ended, and always tells you when a create lands or a save was
refused. If only some of your changes got through, it says **Part of your change was saved**, with
what was refused. A new API token shows its value once: leave before it arrives and you have to
revoke that token and make another.

The pages that add a component, system or location, your name on your profile and signing out do
not ask.

Every delete in the console asks first in the same dialog: its title names the thing (**Delete
component "display-1"?**), its body says what goes with it, and the red button carries the verb
(**Delete component**, **Remove simulated component**, **Withdraw slot**). Cancel holds the focus
when it opens, so Enter never deletes by accident; Escape and the overlay close it too.

**A delete that takes history from others says so.** A service, such as a meeting platform, reports values about other
components and systems. When you delete it, the dialog first counts those that lose history with it, and the red
button waits for that count. To keep the history, cancel, and
[end its relationships instead](/concepts/fleet/relationships/#deleting-a-service-deletes-what-it-reported). The dialog
also says how many systems will have an empty slot. When it does neither, nothing is added.
When some of them are outside what you may edit, the dialog says how many and offers no delete: ask someone who can
edit them.

A location, a system or a component cannot be deleted while something still depends on it: a
child, an endpoint it owns, a system or component placed in it. The server
refuses, and the dialog stays open and lists **In the way**, each row naming its kind and linking
to its own page (an endpoint has no page, so it is named, not linked). Each row has its own
**Delete**, which asks once more on the row and then deletes that row by its own kind's delete,
under its own permission; a row that is itself refused says why on the row. Once nothing is left,
press the dialog's **Delete** again: the retry happens in place, and nothing needs the API. Where a
blocker should move rather than go (a system that belongs in another location), follow its link and
move it there.

The list names only what you may read. A blocker outside your scope is counted (**1 more you
cannot see from here**), never named, so a refusal tells you no more about the fleet than your
grants already do; someone who can see it has to clear it. Nothing here deletes in cascade: each
row goes by its own delete. (Decommissioning a whole location, with what it holds, is a separate verb.)

## Deep-link the edit

The mode is part of the address: append `?edit=1` to a fleet entity's URL and it lands on
the detail view's **Configure** tab, already editing (#800), so a "fix the label on this
location" handoff is one link, not a link plus instructions. The same permission gates apply: without `<resource>:update` the
link lands reading, quietly. Leaving edit (Cancel or Save) strips the param, so refreshing
mid-edit keeps your place, while Back and a re-shared URL never reopen an edit you already
left. A location is configured on its own view, however many systems it holds. The console uses these links for its handoffs, for example a user's
`?open=<id>&edit=1` deep link on the identity pages (the older `?u=<id>` still opens). There the
edit belongs to the panel the link opened: once you close it, the next one you open is read only. Creating a
location, system or component does not: it lands on the new row's **Overview** with a "created" notice
(#2465), since what you want next is to see it. The **back** link above a create form names the location
you pressed **+** on (`← Tower`) and goes there; opened from nowhere in particular it is
`← Explore`.

::screenshot{#entity-edit-face}

## Create, edit, delete

The **Create** button is never greyed. Pressing it on a form with a gap does not submit: a line beside the
buttons reads "To create the component, fill in Product and Name", each name a link that focuses its
field, the fields are marked, and the first one takes the focus. The create faces end at that action
row; anything that waits for the entity to exist (its tags) appears on the detail after you create it.

- A **component** is added through its own flow, from its product to an endpoint that has answered
  ([add a component](/user-guide/fleet-setup/add-a-component/)); the plain form below is its **advanced** link.
- **New** opens a **draft** at the entity's own `/create` address, **From scratch**; a system also offers
  **From a standard**, walking its slots with a product for each
  ([a system from a standard](/user-guide/fleet-setup/templates/#a-system-from-a-standard)), and a location
  and a component start from scratch alone. From scratch, it asks **what** and **where**
  before it asks what to call it, because those are what the naming and labelling rules read.
  **Classification** comes first: a component picks its [product](/admin-guide/catalog/products/), a system
  its type and the [standard](/admin-guide/catalog/standards/) it conforms to, a location its
  [type](/admin-guide/catalog/location-types/). **Placement** comes second (a system, a location, a parent,
  depending on the entity). **Identity** comes last, and on these three pages both of its fields are
  optional.

  On a component, the **System** slot is the one part of the form your permissions can take away.
  Putting a component in a system writes that system's **membership**, the same act as adding a member
  to it, so it needs `system:update`: an **Operator** holds no system permission and gets the slot with
  the reason in it instead of a picker, while a **Deploy** tech or an administrator gets the picker.
  Nothing else about the create changes, and the component is not stuck outside: create it, and whoever
  holds that permission adds it to a system afterwards. Adding a member writes onto the component too
  (its default system, its label, what it inherits), so that act takes `component:update` over the
  component as well as `system:update` over the system; a **Deploy** grant over both covers it.

  The same slot is on the component's edit face as **Memberships**, so a system you chose at create is
  not a choice you are stuck with. Each system the component is in is a chip (the primary is marked)
  with a remove control, and three controls change them, one act each. **Also serves...** adds a
  system and keeps the others (a shared component is in several), without touching the primary.
  **Primary system** chooses which of the component's systems is its default, and lists only systems it
  is in. A system you remove and add back before **Save** is left as it was, and if it was the
  primary it still is. The chip marked primary is the one that will hold that role after **Save**, so the
  first system added to a component in none is marked at once. A system you may see but not change
  has its remove control greyed out, and its hint says it takes `system:update` there. If someone else takes the component out
  of a system you had chosen as primary, the choice is dropped and the page says so. Moving the component from one system to another is not here: it is **Move to...** under
  Placement, below. **Save** applies the memberships with the rest of the edit; if the server refuses
  one (a system outside your `system:update` scope, or a slot the component still fills there), the
  system's name and the reason show at the top of the Configure body, under the tab rail, and the form stays in edit. **Also serves...** offers
  every system you took off, so you can put it back without **Cancel**. Without `system:update` the
  field reads but does not edit. The system's member list updates without a reload.

  Identity is two fields you may fill and one you never see: the **name** is the identifier the API,
  the CLI, and the URL carry (`display-1`, lowercase letters, digits, and hyphens, unique within its
  placement, changeable later, see Edit), the **label** is the friendly string a human reads
  ("HQ Boardroom DSP"), and the `id` is a uuid the platform mints and keeps internally. Typing a
  label never fills the name in for you here; those two fields are independent, because a blank
  name is a **request** rather than an omission.

  **Both identity fields arrive locked, already filled in with what the platform will use.** That is
  the default in effect rather than an offer: you are not asked to name anything, you are shown what
  the row is about to be called and given a lock to open if you disagree. Each field carries its own
  lock, inside the field on the right, and opening one leaves the other exactly where it was. A locked
  field sends nothing at all, which is how the platform keeps the pen.

  The lock is a small button with no words on it: an **opening padlock** on a locked field (its tooltip
  reads Override), and the **restore arrow** on one you have taken over (Restore to default, the same
  button and the same words a [setting](/concepts/values/settings/) carries, because handing a field back
  to the platform is the same act). Clicking the locked field itself takes it over too, and taking a
  field over empties it: you are writing the value, not editing the platform's. Restoring discards what
  you typed and hands the field back.

  The locked **name** is the name the row will get, number and all: `display-3`, not `display-n`. The
  **stem** comes from the type and the **number** is the lowest one free in that placement right now.
  Some types carry no number on the first of their kind in a location, so the first board-meeting in a location is
  `board-meeting` and the second is `board-meeting-2`; the form shows whichever applies rather than a shape you
  have to read. Under it the form names the **placement the name has to be unique in**, as a path: the
  name itself never carries that path, since a name is unique within its placement rather than across
  the fleet.

  **The number is true rather than reserved, and Create is where that is settled.** Nothing is created
  and no number is held while you fill the form in, so somebody else creating in the same place can
  take it first. When that happens your Create is **refused**, with a message naming the number that
  moved, and the form re-reads and shows the name that is free now. That try created nothing, but an
  earlier one may have, so look before you press Create again. You are never quietly given a different
  name from the one you were shown, which is the whole point of a field that arrives filled in.

  **If the server does not answer**, the form says it could not be reached. Your save may or may not
  have worked (the request can arrive and the reply get lost), so check the list before you try again.
  The same is true when a proxy in front of the server answers with its own page, an error page, a sign-in page or
  data of its own. A delete or a test send that gets no answer says it may or may not have been removed or sent.
  Until the page has read what was stored, the component, system or location says **Checking what was
  saved…**, even on a form you close and open again, and **Edit** waits. **Move to...** marks nothing as
  current meanwhile. If the page cannot read, it says **Could not check what was saved.** with **Retry**.
  A list that could not load says so. It does not say that you have none, and it shows no count.
  A list that had loaded keeps its rows.

  The locked **label** is the real label, rendered by the same rule engine that will stamp it,
  against the classification and placement you have just chosen, and against that same number. The
  field's **(i)** carries the **rule** that produced it, so the value is traceable rather than arriving from
  nowhere; the hint under the field says the label is rendered, not the template itself.
  Nothing is created to work either of them out: it is a render, not a draft row
  ([ADR-0104](/developer/architecture/decisions/adr-0104/)).

  Where **no label rule applies** to what you picked, the field says so and shows the **name** instead,
  because that is what an operator will actually read on the row. You reach that state by clearing the
  rule at every tier; out of the box each of the three kinds ships one.

  A location's shipped rule reads its **own name as words**: create a location named `north-boardroom` and
  the locked field shows **North Boardroom**, because the rule splits the name on its hyphens, capitalises
  each word, and applies your [acronym list](/concepts/values/settings/) (so `hq-west` reads **HQ West** once
  `HQ` is on it). It only re-cases what you typed, so where the location's real name is not in its machine
  name (a `huddle` that everyone calls the Huddle Room), open the lock and type it.

  A system's shipped rule reads its **location**, because a system is what makes that location work: a
  system you create in Boardroom 204B shows the label **Boardroom 204B**. Once a location holds several
  systems, each adds its **type**: **Lobby Meeting** beside **Lobby Signage**, and the
  first one restamps when the second arrives (and back when it leaves). Two of the same type add
  the number their names carry: `board-meeting-2` shows **Boardroom 204B Board Meeting 2**. A system with
  no type names itself instead ("Lobby Video Wall"). The two fields are one answer, so a label
  with a number in it means a name with the same number in it, and neither is a guess: both are read
  from the placement you have just picked. A system with no location reads its type.

  A system left without a label therefore wears its location's label, so its **name** would not show
  anywhere. Wherever the label is the location's label, the system's page header and its blade put the name
  beside it, set off by a dot (**Boardroom 204B · board-meeting**). Every form that creates a system shows the
  label it will get before you create it: the locked Label field here, the **Label** placeholder on **From a
  standard**, and a read-only **Label** on **Add simulated system**. Type a label of your own in
  any of them to name the system something else.

  A name is **required** only where nothing will generate one, and there the field arrives unlocked
  with no lock to close: a system with no type (or a type whose chain sets no stem), a location whose
  type carries no name rule, a product whose type chain carries no stem. The form names the missing
  fact rather than just refusing. Elsewhere (the catalog and admin pages, whose names have no
  generator and are unique fleet-wide) the name still fills itself in from the label until you
  edit it.

  A location's type is required, since for a location the type is the only shape-definer; on a
  component and a system the classifier picks the stem too, so an unclassified system is legitimate
  but has to be named by hand. **Create** commits the row and drops you straight into its detail in
  **edit mode**, so you can tag it and finish configuring in place instead of hunting for it back in
  the list. Bindings like tags need the entity to exist, so they unlock the moment it is created. On a
  location, the type you pick may restrict which parent types it can sit under (or require no parent at
  all); a placement outside that set is refused with a message naming both types, right on the create
  form.
- **Edit** (the pencil on a row, or the button in the detail) flips that same detail into edit
  mode: the fields become inputs and the tag editor goes live. The **Name** is editable here on a
  component, a system, and a location, with an inline **Check** button that reports whether a
  proposed name is valid and still free before you save. **Save** commits the changes, **Cancel**
  discards them. In **view** the detail is read-only, so tags and other bindings are shown but not
  editable until you enter edit.
- **A label the platform wrote opens locked, and taking it is a deliberate act.** On a
  component, a system, and a location the **Label** can be one a
  [label rule](/concepts/fleet/core-entities/) rendered. Where it is, edit mode shows it in a locked
  field saying so, exactly as the create form does, and it stays the platform's across every other
  edit you make: changing a type, a standard, or a tag no longer quietly claims the label. The lock
  in the field hands you the pen (the field opens for editing, seeded with the label that was there),
  and the **restore** arrow beside an edited one hands it back, so the platform relabels the row from
  its rule when you save. Clearing the field does the same thing.
- **Renaming is a separate act from an update, and separately granted.** It is its own call,
  `<resource>:rename` rather than `<resource>:update`, and **Save** sends a new name before the
  label, so a name the server refuses leaves the label as it was. An operator holding update but not
  rename edits the rest and leaves the name where it was
  ([ADR-0076](/developer/architecture/decisions/adr-0076/)). A **group**'s name is
  read-only in the console and moves from the API or the CLI. Renaming changes the entity's URL, so
  bookmarks, runbooks, and integration config holding the old name stop resolving. Nothing inside
  Omniglass breaks: every reference holds the entity's `id`, so its tags, grants, alarms, and
  recorded history follow the rename, and the audit trail stays attributable across it. **Renaming a
  Generated name hands you the pen for good**: the platform stops tracking it, even
  through a later move or a product swap. A reset icon beside the name field (gated the same as
  rename) hands it back, regenerating from the entity's current type and placement and marking it
  Generated again.
- **Moving is a separate act from an update too, and separately granted**, the same split renaming
  draws. Placement (Parent on a component, a system, or a location; Location on a component or a
  system) is not a field on the regular edit save: it is its own call, `<resource>:move` rather than
  `<resource>:update`. An operator holding update but not move can still edit the label, type, or
  product, but the placement fields stay read-only. Where the console offers a live picker, **Save**
  sends the other fields first and the move second, so a refused move (a cycle, a placement-type
  mismatch, or a taken name at the destination, naming both parties) leaves them saved. With a new
  name too, it sends the type and the move, then the name, then the label, so a refused move saves
  neither the name nor the label.
- **Moving something needs the right to move it at both ends, and the rights you would have over it after the
  move.** If the move would give you a right you don't hold now, over it or anything that comes along, it is
  refused. Ask someone who holds the same rights at both ends to make it
  ([what a move needs](/concepts/access/identity-access/#what-a-move-needs)).
- **A component in more than one system is shared.** You can edit it, send it commands and take it out of your own
  system. To delete or move it, you need that right on every system it is in.
- A **location**'s edit mode makes its **Parent** editable, the console's one live placement picker
  (with the move permission): the Placement section swaps its read-only fact for a picker
  narrowed to the location type's allowed parents (or, when unconstrained, every location), excluding
  the location's own subtree. Moving back to root is not offered here, and the platform has no
  clear-to-root capability for a location at all, not even from the API or CLI.
- A **component**'s and a **system**'s edit face carries **Move to...** under Placement, gated by
  `component:move` or `system:move`. It is its own act, not a field **Save** carries: pick what to move
  to, press **Move**, and it happens at once, so the rest of your edit is untouched. A destination
  is a type-to-filter list whose second line says where each choice is (a location by the locations above
  it, a system or component by the place it sits in), so two locations named alike tell apart. What you
  can move to:
  - **Another location**: relocates it to another location. The current location is shown but cannot be chosen.
  - **Another system** (a component, with `system:update`): joins the system, optionally in a slot
    you choose (a full slot is shown and cannot be chosen), makes it the component's primary, and
    leaves the system it was in, freeing the slot it held there first. Other systems it serves are
    kept. To keep the old system as well, use **Also serves...** instead. If you may not change the
    system it is in now, **Move** is greyed out and its hint says why.
  - **No location** (offered once it is placed) unplaces it.
  - **Under a component** or **Under a system**: re-parents it in its own tree. **No parent (top
    level)** lifts it to a root and needs the all-scoped grant the API requires. A cycle is refused: a component cannot go under
    itself or one of its own children, and a system cannot go under a system it already holds, as a child or a
    member at any depth.
  System changes you have not saved yet are still waiting after a move. A move to another system can
  contradict one: you were removing that system, or had chosen another as primary. That change is
  dropped, and a line under **Move to...** names it (**Dropped by the move: removing Lab AV.**). The
  line stays only while the form differs from it. Once the change is true again, whoever made it, the
  line goes for good.
  The server's refusal (a cycle, a destination outside your scope, rights you don't hold, a full slot, a taken name at the
  destination) shows under the picker and leaves the panel open to try another destination. A move
  can rename an entity the platform named, since its name is unique within its placement; the page
  stays on the entity, which is addressed by its uuid, and the breadcrumb and Explore show the new
  location. The same moves are available from the API or CLI (`omniglass component move`,
  `omniglass system move`), which follow the same three-state
  convention: an empty location unplaces, clearing parent to lift an entity to a root needs an
  all-scoped grant, the same authorization creating a root entity already requires, since a
  scope-limited operator clearing parent would otherwise walk an entity out of every subtree their
  own grant was ever limited to. From the CLI, an entity's `<name>` argument takes a uuid, a bare
  name, or its full **dotted address** (`boi.17c.415a.$comp.display-1`), the location path down to a
  `$comp`/`$sys` accessor and the entity's own location from there. **Quote it**: an unquoted `$comp`
  disappears before the shell ever sends the request, so `omniglass component get
  'boi.17c.415a.$comp.display-1'` (single quotes), never bare.
- **Delete** removes it, with a confirm. These actions appear only if your grants allow them.

## Labels the platform writes

- **Who wrote a label is shown where you can change it.** A label the platform rendered from a
  [label rule](/concepts/fleet/core-entities/) opens **locked** in the edit form, with the rule
  stated under the field; the lock beside it hands you the pen, and the restore arrow hands it
  back. To see every row a rule edit would rewrite, run `omniglass <entity> previewLabels`: it
  lists exactly the rows the platform still labels, and nothing you typed yourself.
- **Upgrading into a new rule does not relabel anything you already have.** Locations shipped
  with no label rule before, so a fleet created then keeps reading its raw names (`north-wing`)
  after the upgrade. Applying the new rule is your act, and there is no console button for it
  yet: run `omniglass location previewLabels` to see which rows would move, then
  `omniglass location recomputeLabels` to apply it, and the same rows read **North Wing**.
  Nothing you typed yourself is touched by either.
- **The same applies to systems, and that upgrade is worth running.** A system's shipped label
  reads its location, so a location and its one system read as one name instead of the location's name above the
  system's type ("Meeting" under Briefing Room). A fleet created before the upgrade keeps its
  old labels until you run `omniglass system previewLabels`, then `omniglass system
  recomputeLabels`. Only the second of a kind in a location adds its type and number: a location with one
  board-meeting reads as the location, exactly as its name is `board-meeting` rather than `board-meeting-1`.

## Properties on the detail

A component, a system, and a location each carry a **Properties** panel on their detail: one row per
property their classifier declares, resolved to the value set here, else what was reported, else the classifier's default.
Overrides are staged with the rest of the edit and committed by the same **Save**. It is one
surface over one resolver, so the panel reads the same on all three; the full walkthrough is in the
[Properties guide](/admin-guide/catalog/properties/#set-a-property-on-an-instance).

A component and a system also carry a **Reconciliation** panel above it, reading the same rows: for
every property the owner has it shows **want** (what was declared, the value set here or the
classifier's default), **told** (what a command last asked for) and **is** (what the gear reports,
worst case across every endpoint that observes it, naming the endpoint), with a **drift** badge when
an observation disagrees with want. A property nothing declares appears here once it is observed or
commanded, with nothing wanted and so nothing to drift from; it stays out of the Properties panel,
which holds only what is declared or calculated. A calculated property is not reconciled (nobody
asked for its value), so it shows in Properties alone. A location has no Reconciliation panel: a
location owns no observed value.

## Where a value came from

Every value the console shows says where it came from, so a number on a system's page is never an
unexplained fact. The surfaces that show a value among others stay quiet: on a property row, a
metric card and an event row a small source mark sits beside the value, and hovering it, or tabbing to it,
tells one sentence of what collection did; on a component's Telemetry list it is the **Source** in each
row's menu. The reconciliation says it beside the observed value, and a property's detail blade and an event's open row carry
it as the **Origin** line. A property with no current value shows no origin. Once something has read a
property your product or standard declares, and nobody has set it, the row shows that reading and names
where it came from. Where a property that no contract declares was only observed, the origin is in the
reconciliation, beside it.

| It says | When | Example |
|---|---|---|
| **declared** | an operator set the value; nothing observed it | *Declared by an operator.* |
| **contract default** | nothing has reported it yet, so the classifier's default stands in | |
| **by calc rule *name*** | a [calc rule](/admin-guide/automation/calc-rules/) derived it, linked to the rule | *Calculated by calc rule room-occupancy.* |
| ***driver*, poll *name*** | a driver's poll read it over the component's own endpoint | *Read by ucc-rooms' rooms poll over https.* |
| ***driver*, listener *name*** | a driver's listener heard it (a webhook or a held session) | *Heard by ucc-webhook's meeting-started listener over webhook.* |
| ***driver*, poll *name*, managed by *component*** | a [service](/concepts/collection/#shared-api-collection-one-component-many-owners)'s poll read it, and the service manages this one | *Read by ucc-rooms' rooms poll. Managed by Meeting Platform.* |
| ***driver*, poll *name*, scheduled by *component*** | a booking service's poll read it, and the service schedules this system | *Read by scheduling-service-api's rooms poll. Scheduled by Booking Calendar.* |
| **pushed by *sender*** | a sender wrote it to the push API | |
| **seeded by the training scene** | a demo scene wrote it; no device observed it | *Seeded by the training scene.* |
| **outpost, *endpoint*** | the outpost itself reported it (a probe, a failed collection), not a driver's function | *Reported by the outpost itself over https.* |

A booking count on a system names the booking service it came through, because the system
has no endpoint of its own: the service's one poll read every record, and each record's values landed on
the system the service schedules by that room id. The word follows the relationship the value came
through: **managed by** for a service that manages this one, **scheduled by** for one that schedules
it. The service is named by its label, as on the Relationships tab, or by its name when it has no
label. An event row names the same way; one an event rule derived is
named by its rule, as before. A sample records who observed it, not which function of the driver
produced the value, so when several functions of one driver emit the same key the line names each of
them. A value that came through a component you cannot read names that component and nothing of its
driver, endpoint or poll, as its own page does for you.

The service's name in that line is a link, when you may view the service. It takes you to the
service's Relationships tab. On the same page, the Telemetry tab lists what the service reported on others, and the
Timeline lists the events and log lines it reported, each linked to the component or system it
landed on. A row you may not view is left out, and nothing counts it. A service that reported nothing
on others shows no list.

On the Relationships tab, each thing a service manages is a row with
its location, its record and how it is doing. A system's row holds the components of it that are linked. Click a row, or press Enter on
it, to open a side panel with the values, events and log lines the service reported on that thing and
the records it uses. The button to end the relationship is at its foot. The same panel opens from the
thing's own page. See [Relationships](/concepts/fleet/relationships/#the-side-panel).

The line is not worked out in the browser: every read that returns a value carries a `value_origin`
block (kind, label, summary, driver, polls, listeners, endpoint, managed by or scheduled by, rule) generated on the server from
the sample and the driver catalog, so the API, the CLI and the console say the same thing.

## A key's instances

Some keys hold several values on one component: a power conditioner's **outlet state**, one per
outlet; a switch's ports; a mixer's channels. Each value is an **instance**, named by the row of the
table the component's endpoint reads (outlet `3`, port `ge-0/0/2`), whichever endpoint reads it, or
by the driver itself when it declares a fixed set (`fan-speed[intake]`, `fan-speed[exhaust]`). A
component's **Telemetry** tab lists them: grouped by key, a key with instances is one row whose value
is a line of chips, one per instance (`ge1 up`, `ge2 down`), opening to a row each; grouped by
instance, each kind of instance is a group named by the noun the driver gives one row of its read
(`row: port`, so **Ports**, then **Port ge1** with each key it holds), and **Instance** when the
driver gives none. The remove's confirm and the alarm rule's field use the same noun. Two polls that
declare the same noun read one set of instances, matched by id; two nouns never merge. Last observed
is when a complete read of the table last saw the row (for a value no table reads, when a number was
last sampled). Live instances come first, in the order you count them (outlet 2 before outlet 10).
The keys then leave the first lines of the component's card and the Timeline's **Metrics** charts, so they are read only on
Telemetry: one value for the whole component would be a single port's or outlet's, standing in for
all of them. A probe's reading per endpoint (the round trip to each of a component's endpoints) is
not a table: Telemetry lists it by endpoint the same way, as are the platform's own per-route
figures.

**A row goes missing, then ends.** A complete read of the table that no longer sees a row makes it
**missing**: its value dims, keeps its last value, and a missing tag says so, for example *Missing
since 02:02 PM. Leaves the list Dec 6, 02:01 PM unless it returns.* A read that failed (a timeout, a
refusal, a cap) makes nothing missing, since not reaching the PDU is not outlet 3 being gone: its
rows stay as the last complete read left them, and their Last observed ages until they read stale. A missing row
**ends** at its table's expiry (the poll's `expiry`, 7 days when it declares none), and an ended row
leaves the table; its history stays readable. A row a later read sees again is live on the series it
had, missing or ended. An alarm on a missing instance is held, not cleared, until the row returns or
ends ([alarms](/user-guide/daily-work/alarms/)).

**Remove a missing row yourself** when you know it is gone for good (an outlet removed, a port
decommissioned): **Remove** on its row, with `component:update`, asks first (*Remove outlet 3 from the
list? Its history stays, and it returns if the PDU reports it again.*), then takes it out of that table
now rather than at its expiry and clears any alarm held on its keys. It removes the whole row, every
column of it, from that table alone: a row of the same name in another of the component's tables (an
input 3 beside an output 3) stays, with its alarms. Its lifecycle reads **ended** (the reason
`operator`), its history stays, and a later read that reports it brings it back live. The remove is
audited on the component. Someone who may only read the component sees the rows and no **Remove**. From
the CLI the same read and remove are
`omniglass component instance list <component>` (`--key` for one key) and `omniglass component
instance delete <component> <instance> --endpoint <endpoint> --poll <poll>`; over the API, `GET
/components/{name}/instances` (`?key=` for one key) and `DELETE
/components/{name}/instances/{instance}?endpoint=&poll=`. Without `endpoint` and `poll` the row leaves
every table of the component that holds it.

## Slots on a system

A **system** carries one more panel: **Slots**, the places it needs filled. A slot (a microphone for the system, a main display) is a position, not a component, so the system can say what it needs before anything is
assigned and an **empty slot stays visible**. A slot is not one of the
[roles that grant people access](/admin-guide/access/roles/): a role is IAM's word, a slot the system's.

Each row is one slot with **where it came from**, **who fills it**, and **how many more it wants**:

- **Inherited or declared here.** A slot marked as coming from the standard is declared on the
  [standard](/admin-guide/catalog/standards/) this system conforms to, and every conforming system has it.
  A slot declared on this system is this system's own. A **one-off system** (conforming to no standard)
  has only its own.
- **Assigned and understaffed.** A slot has a **quorum**, how many working components it needs. Two
  assigned against a quorum of two reads as staffed; one reads as short by one, and the system shows
  a Warning. That is true the moment you enter it, with nothing collecting: staffing is a fact about
  your model, not a measurement.
- **Quorum and spares.** The quorum is also what turns a broken component into a system-level health.
  While the slot still has its quorum of working components, a fault in it raises no alarm on the system,
  so a spare covers a failure. A quorum of 0 reads **Optional**: the system does not need the slot. It is
  declared on the
  [standard](/admin-guide/catalog/standards/#slots-what-a-conforming-system-needs-filled) or on the system.
- **Set a value for this system alone.** With `system:update`, choose **Edit** and use the pencil beside
  a slot's quorum or expected input. The value is marked **overridden here**, and its undo button
  goes back to the standard's. See [one system can
  differ](/admin-guide/catalog/standards/#slots-what-a-conforming-system-needs-filled).
- **Assign** picks a component to fill the slot; **unassign** takes it out and the slot goes back to
  understaffed. Assigning the same component twice changes nothing.
  The list opens as you type, and searches each component's label, name and location. Each entry shows
  the name and location under the label, so two components with the same label can be told apart.
  Components the slot takes come first. The rest follow, greyed, and say why: the types or products the
  slot takes (`slot takes only Display`), the other slot of this system the component already
  fills, or, for a meeting platform or other service, `no link to this system`. Where you may not read the system's links, the list greys no service for that, and the server decides when you assign. Typing still finds them.
- **A service fills a slot through its link.** A meeting platform goes in by itself when its record is linked to the
  system ([how](/concepts/fleet/relationships/#how-a-service-fills-a-slot)). You can assign one by hand
  too, once it has such a link. It does not become a member of the system. If you may not open the platform,
  you still see its name in the slot, as plain text. If you may, one that no longer lists the system reads **missing**, and one
  that has yet to report it reads **not reported yet** and leaves the slot short.
- **Deleting a component that fills a slot takes it out.** The delete ends its fills in the same step,
  each one audited, and the slot goes back to understaffed. You do not need any right on the system that
  holds the slot.

**An assignment can be refused, and the refusal tells you why.** A slot's [accepted types and pinned
products](/admin-guide/catalog/standards/#slots-what-a-conforming-system-needs-filled) are the typed-slot
guard: assign a component of the wrong type and you get both parties named
(`Lobby Display can't fill Table microphone, which takes a Video Bar`), which is either a
sign you picked the wrong component or that the slot needs widening.

**A slot can hold systems instead of components.** A meeting system with a codec system can have a slot
for that codec system. Any system you may change can fill it, not only a child of this system, and
the slot can name the standards a system must be built to. The system counts the way a component does: the
slot is working unless it has an open alarm that means outage. Its picker lists the systems that are not in
one of this system's slots yet, and **Assign** puts the one you pick in. The systems you can pick come
first. The rest follow, greyed, and say why: built to a standard the slot does not take, or one you may
not change (filling a slot changes that system too, so you also cannot take it out). A system in a slot links
to its own page. No system can end up inside itself: if system B is already inside system A, as a member or
a child, at any depth, putting system A in a slot of system B is refused, and the slot says why. Making B the
parent of A is refused the same way.
From the CLI:

```sh
omniglass system slot system-assignment update room-101 codecs codec-a
omniglass system slot system-assignment delete room-101 codecs codec-a
```

Both need `system:update` on both systems. A system in a slot can be moved. Deleting it takes it out
of its slots, each one audited.

Declaring the slots is on the [Standards guide](/admin-guide/catalog/standards/#slots-what-a-conforming-system-needs-filled);
this panel is where they get staffed.


## Connections on a system

A system's **Relationships** tab lists the connections between its components, with the port on each
end, and where each one comes from. A row with no label is a connection added on this system.

- **From the standard.** The system's standard declares it.
- **Changed here.** This system uses another port, or the two components are connected for this job
  but not as the standard says. The row shows what the standard names.
- **Not wired here.** The standard declares it, and this system says it has no such connection.

A system built differently from its standard can say so, one row at a time:

- **Change ports** moves this system's connection to the ports you give.
- **Not wired here** ends this system's part in the connection. A connection another system or a person
  also uses stays.
- **Use the standard** drops what this system chose and connects it as the standard says. If another
  cable is in the way and this system would give up none of its own, the connection is not made, and the
  row shows what is there. If it would give one up for one it cannot make, the change is refused and your
  choice stays.

What you choose stays when a slot is filled again, and when you apply later changes from the standard. If
the standard removes the line altogether, the row reads **To apply: remove**.

These take `system:update` and `component:update`. Making a connection also takes `component:update` and
`command:issue` on both ends, and ending one `component:update` on either end. A change is refused, with
nothing changed, when another connection you cannot move is in the way. From the CLI, the commands are
under `omniglass system connection-choice`.

Filling slots makes the [connections the standard declares](/admin-guide/catalog/standards/#connections-what-is-cabled-to-what),
once both ends are filled. A row marked **To apply** is one the standard expects and nobody has made
yet, for example because the standard was edited after the system was built. **To apply: remove** is a
connection the standard no longer declares. **Apply** does both. A
row marked **Blocked** says what already holds that input; end that connection first, then apply.

## Read what a system or component has been saying

A system's and a component's **Timeline** both list their **events** and **log lines**, and both
list them the same way, so what you learn on one carries to the other. A row is the **time** (relative,
with the exact time on hover), a **badge** (an event's key, or a log's severity in its level's color), the
**member** that wrote it when the list spans several (a system's), and the **message** on one line, however
long. A system's lists also hold the system's own events and log lines, such as a line a service sent about the
system itself. Click a row to open its detail in place: the whole message wrapped, its source, correlation id, structured
attributes, the rule that derived it and the alarm it moved (the clock opens that alarm's timeline). An
internal id in a message (a task's 64-character id) shows as a short labelled reference such as
`task 9f2c4e7a`; hover it for the full id.

One filter bar narrows either list, and each filter narrows what the server reads, so the capped
24-hour window holds only matching rows: **message contains** on both; **at least** (a severity
threshold) and **from** (a source the window carries) on logs; **key** and **source** on events. The same
filters are the `key`, `source`, `severity` and `q` parameters on the events and logs reads.
