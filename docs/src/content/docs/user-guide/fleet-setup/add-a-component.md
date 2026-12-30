---
title: Component onboarding
description: "Adding a component in one flow: its product and name, the system it serves and its location, its endpoint and driver, the credential it accepts, a test that reads its first values, and its own page."
sidebar:
  order: 301
---

Adding a component is one flow that ends with data. **Add a component** walks six steps on one page:
what it is, where it sits, how the outpost reaches it, the credential it accepts, a test that reads
it now, and the component's own page with its first values. Each step is a piece of the console you
also meet elsewhere (the create form's naming, the placement pickers, a driver's inputs, the secret
form, an endpoint's poll test), so what you learn here is what you read later. The model behind the
pieces is [the model in one pass](/getting-started/the-model/) and [data collection](/concepts/collection/).

::walkthrough{#add-a-component}

## Where it starts

- **Explore**, **New**, **Component** (or a location row's **+**, which starts it at that location).
- A **system's** page: **Add a component** beside its Components, which starts it in that system.
- In a lab, the **Simulation** page: **Add and monitor a component**, which starts it on a simulated
  component (below).

It needs `component:create` and `endpoint:create`; joining a system also needs `system:update` on it.
The plain create form, which creates the component alone, stays one link away as **Use the plain
form (advanced)**.

## The steps

1. **Product.** Type a product's name, its type or its vendor; each choice names its type and vendor
   so two lookalikes tell apart. The product decides the component's type, the driver it suggests
   and the name the platform gives it: the name and label fields work as they do on the plain form
   (locked on the platform's answer, unlocked to type your own).
2. **Where.** The **system** it serves, the **slot** it fills there (only the slots a component of
   this product may fill are offered), and its **location**. Choosing a system sets the location to the
   system's own. The flow sets it, since the platform does not yet inherit a component's location from
   its system ([#878](https://github.com/hyperscaleav/omniglass/issues/878)); you can still pick
   another.
3. **Endpoint.** The **driver** is the product's own, chosen for you, with the drivers other
   products of its type use listed after it (**Show every driver** lists the rest). **Collected by**
   starts on **Use what it inherits**, which names the outpost the chosen location gives it
   (for example "Use what it inherits: edge-hq"), or the
   server when nothing is set. Pick an outpost or the server there to pin this endpoint instead
   ([setting an outpost once for a location](/user-guide/collection/outposts/#setting-an-outpost-once-for-a-location)).
   Then the driver's parameters, such as the device's address.
4. **Credentials.** Each secret the driver needs is **picked** from the secrets of that kind you can
   read, never typed by name. A missing one is created in place: type its label and choose
   **Create a secret**, or **New secret**, and the secret form opens with the kind already set. The
   endpoint keeps that exact secret, even when another has the same name; its value stays sealed on the server.
5. **Test.** **Create and test** creates the component and its endpoint, then the outpost runs each
   of the driver's polls at once and shows every value it read, or the real reason it could not. A
   refused login points you back to **Credentials**; anything else (no answer, the wrong port, an
   outpost not connected) back to **Endpoint**. Going back keeps the component and its endpoint:
   fix what was wrong and press **Save and test**, which updates the endpoint in place and runs the
   test again.
6. **Done.** **Open the component** lands on its Telemetry, where the values the test read are
   already collected. If the device is not answering yet and you want to keep it anyway, **Keep it
   untested** does the same.

Nothing is created before **Create and test**. **Cancel** or leaving the page before then saves
nothing.

**Create and test** saves the component and its endpoint, the same as any other create. From that
moment it is a real component: it shows in the component list and on the Explore canvas at once,
before its test runs, and it is kept whether or not the test passes.

After the save, nothing deletes it unless you press a **Delete** button
([ADR-3881.2](/developer/architecture/decisions/adr-3881-2/)):

- If the server refuses the endpoint (or the slot) on the first save, the component is still saved.
  The flow shows the refusal on **Endpoint**; fix it and press **Save and test**, which adds the
  endpoint. A refused slot is filled from the system's own page.
- **Back** from the test, or the test's **Fix the credentials** or **Fix the endpoint**, goes to an
  earlier step and keeps the component. **Save and test** saves your changes on top of it. You can go
  back as far as **Endpoint**: the address, the collector and the credentials can change there, but
  not the driver (until the endpoint exists, the driver can still change). To change the product, the system or the location, use the component's own page.
- **Cancel** asks first: **Delete** removes the component and its endpoint, and **Keep it** leaves
  both as they are and goes to Explore.
- The **Explore** link, closing the tab or moving to another page keeps the component, with no
  question.

To delete a saved component later, open its page and use **Delete** in the bar at the foot of it.
Its endpoint is in the way of the delete, and the dialog lets you delete that first
([delete, and what is in the way](/user-guide/fleet-setup/entities/#delete-and-what-is-in-the-way)).

## A simulated component

In a lab (or beside any outpost running the simulator) the **Endpoint** step offers **Use a
simulated component**: the server plans a new simulated component of the chosen product, at the next free
address in the simulated block, and the flow fills in that address and the driver's inputs, including
the platform secret the simulator answers to. When the endpoint takes no pin and the location's outpost
is not the one beside the simulator, the flow pins it to that outpost. Nothing has to be
read off the Simulation page. The simulator starts answering at that address once the endpoint
exists. The server cannot reach simulated components, which answer only on an outpost's network, so the
block is not offered while the server is the collector (nothing is set on the location, or the
server is chosen under **Collected by**). The same step lists the simulated components of that product that already answer, each a
component of its own, with its address.

The plan reserves nothing: another add in between can take the same address. The server settles it
when the endpoint is created. It checks who may use a simulated address, and refuses one that is not
available to you with a 403 that says so (see
[who may break a simulation](/concepts/access/identity-access/#who-may-break-a-simulation)). A driver attach
on an address you may use is still refused, with a 409, when another component's attach on the same outpost already holds it; the
refusal names that component when you can read it. Either way the flow plans again and commits on the next free
address without you retyping anything. From the CLI or the
API the plan is `omniglass simulation plan-component <outpost> --product <product>`
(`GET /outposts/{name}/simulation/components:plan`); see [simulation](/user-guide/platform/simulation/).
