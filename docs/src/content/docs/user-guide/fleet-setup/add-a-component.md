---
title: Component onboarding
description: "Adding a component in one flow: its product and name, the system it serves and its location, its endpoint and driver, the credential it accepts, a test that reads the device before anything is saved, and its own page."
sidebar:
  order: 301
---

Adding a component is one flow that ends with data. **Add a component** walks six steps on one page:
what it is, where it sits, how the outpost reaches it, the credential it accepts, a test that reads
it now before anything is saved, and the component's own page. Each step is a piece of the console you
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
   endpoint keeps the secret's name; its value stays sealed on the server.
5. **Test.** **Test** runs each of the driver's polls against the device, through the outpost that
   would collect it, and shows every value it read, or the real reason it could not. Nothing is saved
   yet: not the component, not its endpoint, not what the test read. A refused login points you back
   to **Credentials**; anything else (no answer, the wrong port, an outpost not connected) back to
   **Endpoint**. Fix it and test again.
6. **Done.** **Add** saves the component and its endpoint and lands on the component's Telemetry
   tab, where collection starts on its schedule. If the device is not answering yet and you want to
   add it anyway, **Add it untested** does the same.

Nothing is saved before **Add**, so **Cancel**, **Back**, or closing the tab at any step leaves
nothing behind. The test needs the same rights as the add: `component:create` and `endpoint:create`
at the location, and `secret:bind` on each credential it uses, since the test hands it to the device.
Each credential the test uses is recorded in the audit log, and its value never comes back in the
answer.

### Devices that are saved before the test

Some devices cannot be tested before they are saved, so the flow saves them first and then tests
them. The last button on **Credentials** then reads **Create and test**. This is the case for:

- a **simulated component**, which only answers once its component exists (below);
- an endpoint the **server** collects: the test before saving runs only on an outpost;
- a driver whose polls ride a held session (telnet, ssh, tls, websocket, udp, or tcp with a login).

For these, **Create and test** creates the component and its endpoint, and the outpost runs each poll
on the new endpoint. **Cancel**, **Back** from the test, or moving to another page of the console
before the last step removes the component and endpoint the flow created at once. **Open the
component** (or **Keep it untested**) keeps them.

Closing the tab, reloading it, or a laptop going to sleep gives the page no chance to clean up, so
the server does it on a timer. Until the last step, the new component is marked as being added: it
stays out of the component list and the Explore canvas, and its own page still opens. **Open the
component** or **Keep it untested** clears the mark. A component still marked after 30 minutes is
removed by the server, with its endpoint, within a few minutes more, so an abandoned add leaves
nothing behind. Past those 30 minutes the add can no longer be finished: the last step says so, and
you add the component again. The removal is the server's, so the audit log shows it with no person
named.

From the API, a create with `being_added` sets the mark and `POST /components/{name}:finishAdding`
clears it, for any tool that makes a component before its person is done. **Add** after a test
before saving clears the mark as soon as it has made the component and its endpoint.

## Limits today

- A driver whose polls ride a held session, and an endpoint the server collects, are still saved
  before their test, because the test before saving cannot run them yet
  ([#3872](https://github.com/hyperscaleav/omniglass/issues/3872)).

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
when the endpoint is created: a driver attach aimed at a simulated address that another component's
attach on the same outpost already holds is refused with a 409 naming the address and its holder when you can read that component,
and the flow plans again and commits on the next free address without you retyping anything. From the CLI or the
API the plan is `omniglass simulation plan-component <outpost> --product <product>`
(`GET /outposts/{name}/simulation/components:plan`); see [simulation](/user-guide/platform/simulation/).
