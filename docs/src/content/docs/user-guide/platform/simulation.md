---
title: Simulated fleet
description: "Running the simulator beside an outpost, watching the collector reach its simulated components, exercising one's API, adding one, and breaking one on purpose to watch monitoring react."
sidebar:
  order: 502
---

Omniglass can simulate the components it monitors. The simulator ships in the same binary: beside a
collection outpost it serves every component placed on that outpost whose product it has a profile for,
each on its own loopback address, speaking the protocols the real product speaks. The outpost collects
from those simulated components exactly as it would from hardware, so the whole monitoring loop runs with no gear
at all, and an operator can break one on purpose to see what monitoring makes of it. The model
behind it is [simulation](/concepts/collection/simulation/); every action here passes the same
[scope](/user-guide/#what-you-see-is-your-scope) and permission checks as the rest of the
console.

## Run it

**In a lab**, with nothing but Docker, run `omniglass lab run` (`make lab` from a checkout): its own
server and database, and an outpost per site (`edge-hq`, `edge-regional-01`, `edge-branch-01`), each
running the simulator in its own process with impairments applied, so the simulated world is collected for real and the console is at `http://127.0.0.1:8080/web`
([your first ten minutes](/getting-started/first-ten-minutes/)).

**Beside an outpost of your own**, run the outpost with the simulator in its process:
`omniglass outpost run --simulate` serves the components placed on that outpost on its own loopback, with
the outpost's own identity ([run a simulator](/deployment/simulator/)).

**As a process of its own**, the simulator is `omniglass sim run`, started beside an outpost with that
outpost's identity:

```sh
omniglass sim run --server https://omniglass.example --name edge-hq --token "$OUTPOST_TOKEN"
```

It reads the same `OMNIGLASS_SERVER`, `OMNIGLASS_OUTPOST_NAME` and `OMNIGLASS_OUTPOST_TOKEN` as
`outpost run`, and must use the outpost's identity folder (`--identity-dir`): the token works once, so the two
sign in with one certificate. It must also share the outpost's loopback (the same host, or the same pod or container network
namespace). It binds the profiles' real ports when it may (SNMP 161, HTTP 80, SSH 22), or lifts them
with `--port-offset` when it may not; the endpoints must target the ports it serves. The privileges
it can use, and how to grant them, are in the [deployment guide](/deployment/simulator/).

The simulator follows the fleet as it changes: every ten seconds it pulls the components placed on
its outpost, so a component added on the server starts answering, and a deleted one goes dark, with no
restart.

## See it

While a simulator is connected, **Simulation** appears in the sidebar (with `simulation:read`, which
viewers hold). You see each simulator that serves a component in your scope, and only those
components: a technician scoped to one location sees the simulated components under it. The page has a card per outpost with a simulator, saying whether it is connected, its total
hits and components, what it may do where it runs (**Low ports**: bind ports below 1024; **Port offset**:
the lift it applies when it cannot; **NET_ADMIN**), and whether it can apply impairments (and if not,
why). Under it, a table lists every simulated component with where it is, its product, address, status, hits and
last hit. Under its name are its location (or that of the component it sits inside) and every location above that, the ones you may not open as
plain text. The **status** says what the simulator is doing with it: **running**; **starting** (added since
the simulator's last pull, so it begins within about ten seconds); **failed** (handed to the simulator,
which could not start it: a port it cannot bind, or an address that is not loopback); or **offline** (the
simulator stopped reporting). Anything you broke on it shows as a fault chip in the **Faults** column
(**unplugged**, or the delay and loss you set, or a held value such as **powered off**), with how long it
has held, and a note under the status when the simulator could not apply an impairment, and a row **lights up** each time the collector reaches the component: a
poll, a connect, a ping. A row that never lights up is a component nothing is collecting from.
When no simulator is connected the entry is hidden, since there is nothing to show.

::walkthrough{#sample-simulation}

From a terminal the same view is `omniglass simulation get`, and one outpost's is
`omniglass outpost simulation <outpost>`.

A simulated component's own page carries a **Simulation** section (its outpost, address, hits, and
anything broken on it), so the component and its simulation are one page. **Open simulation** opens the same
simulation drawer a row on the Simulation page opens.

## Exercise a component

The drawer lists the component's whole **API surface**, read from its profile, as **Operations**: each
protocol surface it serves (its protocol and the port the simulator binds) is a group, and each HTTP route,
command and SNMP OID it answers is one row. A row is a disclosure: it opens in place to its target, the
state paths a route writes, the request (edit any of it), a **Send** button (where you may
[break the component](#who-can-break-it)) and, beneath it, the answer: the HTTP status and body, a command's response, an OID's
value. One row is open at a time and nothing scrolls. The last row of each surface, **send your own
request**, takes a request no profile lists.

The simulator answers from the component's live state, so firing a command that changes it (a panel's
`SET INPUT hdmi2`) changes what the collector reads on its next poll. A fire counts as a hit, so the
row lights up. It reaches the component even when it is unplugged, so a broken one can still be
inspected. Every fire is audited.

```sh
omniglass component simulation get panel-1                                   # the surface
omniglass component simulation fire panel-1 --surface nvp --command "GET INPUT"   # the answer
```

## Add a component

To add a component you will monitor the way you would add real hardware (its product, its system and
slot, its driver, its credential, a test), use **Add and monitor a component**, which opens
[the add-a-component flow](/user-guide/fleet-setup/add-a-component/) with a new simulated component as its address.
The button below is the quick path: it creates the component and its endpoint in one go.

**Add simulated component** on the Simulation page (with `simulation:update`, `component:create` and
`endpoint:create`) asks for an outpost with a simulator, a product the simulator has a profile for (type
part of the product or its profile to narrow the list; each match shows the profile under it), a name,
and optionally a location. It creates the component and the
endpoint the outpost reaches it through, at the next free address in `127.60.0.0/16`; the simulator
serves it from its next pull. From a terminal:

```sh
omniglass simulation profiles                                               # the products it can simulate
omniglass simulation add-component edge-hq --name panel-9 --product newtron-panel-7
```

The argument is the outpost whose simulator serves the component (`<outpost>` in the help); the new
component's name is `--name`.

In the drawer, **Product** and **Change** move a component among the products its profile simulates (a
display line in its sizes, say), which keeps its endpoint valid (with `component:update`), and
**Remove** deletes the component and its endpoints after one confirmation that lists them, which
removes it from the simulation (with `component:delete`).

A component you build by hand and aim at a simulated component's address (an endpoint on the simulator's
outpost targeting that host) is not a second simulation. The simulation list keeps the one component, with
its own profile and status, and the component's Simulation card says which simulated component serves
it (`served_by` on the component's simulation read) and shows that component's state. The earlier
component keeps the address; a later one aimed at it is served by it. The aim is refused with a 403 when
the simulated component is outside your reach; see
[who may break a simulation](/concepts/access/identity-access/#who-may-break-a-simulation). Give the
address itself: an endpoint aimed at a host name that stands for one reads down, and says so.
If you cannot see the simulation that answers, you are told only its name: on the card, and in the list,
where the component's status reads **elsewhere**.

## Add a whole system

A simulated system is built to one of your **standards** (a meeting room, a huddle room, a digital
sign). Omniglass staffs each of the standard's slots with a simulated product that fits it, and lists
the slots it cannot fill yet, which stay short so the system honestly reads that way. On the
Simulation page, **Add simulated system** asks for an outpost, a standard, a system type, and optionally a
location and a name; once a system type is chosen, a read-only **Label** shows what the system will be labelled; choosing the standard previews its **plan** (each slot, the product it gets and how
many, and any short slot with its reason) before anything is created. From a terminal, preview the plan,
then add it:

```sh
omniglass simulation plan-system meeting-room
omniglass simulation add-system edge-hq --standard meeting-room --system-type meeting --location hq-annex-3
```

The system and its components land together or not at all (with `simulation:update`, plus
`system:create`, `system:update`, `system:read`, `component:create`, `component:update`, `endpoint:create`
and `outpost:read`, and `location:read` when you name a location). `simulation:update` only has to be
held. `outpost:read` takes a grant over the whole install. The system, component and endpoint
permissions must reach the new system and its components at the location you name, or the whole fleet
when you name none
([what a create needs to reach](/concepts/access/identity-access/#what-a-create-needs-to-reach)). One
that falls short is refused before anything is created, and the message names it. A location you cannot
read is not named that way: it answers as one that does not exist. Both are named as any
new system and component are named, and the simulator serves them from its next pull.

## The drawer

A row opens the component's drawer: its **Faults** (the named actions and the chip, below) on top, then five
tabs, the last one chosen being remembered for the session.

- **Info**: where the simulator serves it, its status, hits and product, and its **State**, a form
  generated from its profile: each state path its API sets to a fixed list of values is a select showing
  what it holds now. Choosing one sends the request a named fault sends, so the form, the chip and the
  actions always agree.
- **Impairments**: unplug, latency, jitter, loss and rate, with **Repair** to clear them all.
- **Operations**: the API surface, below.
- **Behaviors**: what the profile changes on the component by itself over time (a temperature that drifts),
  read-only, or "No behaviors declared".
- **Events**: the component's own log of what reached it is not kept yet ([#2524](https://github.com/hyperscaleav/omniglass/issues/2524));
  the tab shows what the simulator does count, its hits and last hit. Terminal sessions on a line protocol
  are also not built yet ([#2525](https://github.com/hyperscaleav/omniglass/issues/2525)).

## Start a meeting

In a lab, rooms hold meetings on their own during their working day. To have one now, open the drawer of any
simulated component in the room. Under **Meeting**, type how many **People** and **Minutes**, choose **Booked** or
**Walk-in**, and press **Start**. Within a minute the simulated room fills: its people counter counts, its
video bar joins the call and the meeting platform shows the room in use. The console follows as each value is next
collected, in a minute or two.

While it runs, the section shows its people, its type and when it ends. Type a number under **Change to** and press **Set people** to
change how many are in the room, or press **End meeting** to empty it. The room's devices then take a few minutes to go
idle, as after any meeting.

A **Booked** meeting is on the booking service. A **Walk-in** is not, so use one to show a room in use that nobody
booked.

You may also end a meeting the lab holds on its own, but not change its people. The section shows only for a
component in a room that holds meetings. You need `simulation:update` for every simulated component in the room, since
they all act the meeting out; with less, you see the meeting and no controls.

```sh
omniglass component meeting start hq-mr86-1-video-bar-1 --attendees 6 --minutes 30
omniglass component meeting set hq-mr86-1-video-bar-1 --attendees 2
omniglass component meeting get hq-mr86-1-video-bar-1
omniglass component meeting end hq-mr86-1-video-bar-1
```

How the calendar and these meetings fit together is under
[the lab calendar](/concepts/collection/simulation/#meetings-started-by-hand).

## Who can break it

An operator breaks the simulated components their role covers: all of them for an operator of the whole fleet,
those in one location for an operator of that location. The controls show on those components and no
others. On the rest, and for a viewer everywhere, you see what is broken and get no controls. The rule is in
[who may break a simulation](/concepts/access/identity-access/#who-may-break-a-simulation).

## Break it in one click

Every simulated component has a **Break** menu on its row and a **Faults** section in its drawer, with the
named ways to break it and **Restore**. The actions are generated from what the component's profile can
do, so a display and a microphone get different menus:

- **Power off**, **Power on** and **Standby**, for a profile whose API sets its power.
- **Unplug** and **Replug**, the [impairment](#break-it-on-purpose) every simulated component has.
- A **quick set** for each other state path the profile's API sets to a fixed list of values: **Input:
  hdmi2**, **Mute**, **Shutter: closed**. The menu leaves out the value a path already holds.
- **Restore**, offered while anything is wrong: it repairs the impairment and sets every held path back
  to its profile default.

Nothing is typed: an action fires the profile's own route with the body it needs, the same request an
operation row below would send. **Unplug** is what trips the reachability rule: once the component's
endpoint has read down for the rule's sustain, it opens its alarm on the component, and **Restore** (or
**Replug**) clears it on the next reading. **Power off** changes only the component's state (a powered-off
simulated display still answers its probes, and no shipped rule reads a display's power yet), so it
shows as a fault chip but raises no alarm of its own.

What is broken shows as a **fault chip** (its words, how long it has held, and an **x** that clears it) in the
**Faults** column of the row, in the drawer, and on the component's own page beside its health, where the
alarm it causes is. The chip is the simulator's own account, not the browser's: the simulator reports every
state path it holds off its default with each batch (and the impairment is stored), so a reload, or a
second operator's console, shows the same faults. The age counts from when the server first heard the
value, so a server restart starts it again. The **x** is **Restore**.

Below the faults, the drawer's **Operations** are the general path, for an operation no profile names as a
quick set (a command on a serial or SSH surface is one: quick sets are generated from HTTP routes only).

The list takes what you type: words with no `key:` narrow the rows as you type them (name, any location above it,
product or address), and Enter keeps them as a chip beside the keyed filters (`status:failed`,
`fault:unplugged`). It shows fifty rows at a time (**Show more** adds fifty). The filter and the open
component are in the address (`?chips=` and `?c=`), so a copied link reproduces the view.

## Break it on purpose

The drawer's **Impairment** controls break the component the way real gear
breaks:

- **Unplugged**: dark on every protocol. Connects time out, pings go unanswered.
- **Latency** and **jitter**: a delay, with variation, on traffic toward the component. It shows in the
  collector's connect times.
- **Loss**: a share of packets toward the component dropped.
- **Rate**: a bandwidth limit on the component's link, both ways.
- **Faults inside**: on a component whose family declares them (#3175), the problems an AV team
  chases on a component that still answers: a projector's lamp near the end of its life
  (`lamp-near-end`), its filter due a clean (`filter-due`), or no picture on an input (`no-sync`, on
  the input picked, or the one the component has selected). The component reports each on its own faces,
  so its page shows the reading (its signal, its light-source life, its filter). The lamp and the
  filter raise their shipped rules (`light-source-worn`, `filter-due`); `no-sync` is evaluated by the
  system's standard, not by one box: on the input the slot expects, with the component on, the standard's
  no-picture rule raises an alarm on the system (#3200). The rest of a
  teaching space's gear has its own (#3220): a wireless mic's battery nearly flat (`battery-low`), a
  capture appliance's disk nearly full (`storage-full`) or its recorder failed (`recording-failed`), a
  document camera's lamp out (`lamp-out`), and a lectern computer's agent no longer beating
  (`agent-stale`), each raising its shipped rule; and a mic left muted (`muted`) or a DSP input
  clipping (`input-clipping`), each a reading only, since a mute or a level is right or wrong only
  for the system.
  Two faults break the routing between boxes (#3208). A control processor holds the display input it
  has routed to each of its four outputs (`out1` to `out4`, `hdmi1` until a macro says otherwise, and
  the start-meeting macro routes every output back to `hdmi1`), and reports them as the
  `selected-source` property, one instance per output. `routing-stuck` (on the processor, naming the
  output) holds that output's selection at `hdmi2`: the processor believes it routed `hdmi2` and the
  display never followed. `input-ignored` (on a projector or display, naming the input) keeps the
  component on that input and ignores set-input: the pin undoes a changed input within ten seconds. Each
  shows as a reading only: the processor's `selected-source` and the display's `video-input` now
  disagree, which is for the system's standard to evaluate (#3200).

**Save impairment** sets the whole impairment at once (a field left empty is zero), and **Repair**
clears it.
The simulator applies it on its next pull, and the component's Reachability panel shows the collector
seeing it: unplug a component and its TCP and ping checks go down; plug it back and they recover.

Impairments apply only on a simulator started with `--impairments` and holding `NET_ADMIN`, since
they rewrite the firewall and traffic shaping of its network namespace. Without that the setting
still saves, and the outpost's card says why it is not applied. With it, **ping tells the truth**: an
address that no component answers on stops answering ping.

```sh
omniglass component impairment set panel-1 --unplugged       # dark on every protocol
omniglass component impairment set panel-1 --latency-ms 300  # slow (and plugged back in)
omniglass component impairment set panel-1                   # repaired
omniglass component impairment set projector-1 --faults '[{"name":"lamp-near-end"},{"name":"no-sync","input":"hdmi2"}]'
omniglass component impairment set processor-1 --faults '[{"name":"routing-stuck","input":"out1"}]'
```

A fault inside needs no `NET_ADMIN`: the simulator holds the component's state, not its network.

Unplugging closes the monitoring loop with nobody in between. Once the component's endpoint has
read `down` for the official reachability rule's fire sustain ([the shipped rules](/admin-guide/automation/rules/#the-rules-that-ship)),
the rule opens an alarm at its severity on it, the component goes to outage and stops counting as working in its slots, and a shipped system rule raises an alarm on its
system when its slot has no spare (a High alarm, so the system reads outage). **Catalog > Actions > Event rules** shows the rule's open alarm while it
lasts. Repair it and the next `up` reading clears the alarm and the health recovers. The
[rules guide](/admin-guide/automation/rules/) walks the same loop with a rule of your own.

### The faults the lab starts with

The learner's lab comes up with five faults already set (three network impairments, one inside a display and one inside a microphone: the training scene's faults), so its first alarms are true ones a presenter
can lift live. The seed sets each impairment once, as it wires the component, and never again, so a
fault you repair stays repaired across a lab restart (`omniglass lab run --fresh` puts them all back).

- **The Hall's DSP is unplugged** (`hq-auditorium-1-dsp-1`, in the headquarters' auditorium). The
  official reachability rule opens a **High** alarm after its sustain: the DSP goes to outage and the
  Hall reads outage. Its Reachability panel
  reads `down`, its activity shows the rule's `rule-fired` event, and the drawer shows **Unplugged**.
- **The signage display answers 400 ms late** (`hq-ds55-1-panel-1`, its link congested). Its **SNMP
  Response Time** sits at about 400 ms, so the scene's own `response-slow` rule (an operator's rule the
  seed adds beside the official ones; more than 250 ms, held 15 s) opens a **Warning**: the display
  shows the alarm and its health does not change, since a Warning moves no health.
- **The Hall's amplifier answers 400 ms late too** (`hq-auditorium-1-amplifier-1`). The same rule opens
  a second **Warning**, so the Hall carries two open alarms at once, the DSP's and the amplifier's.
- **The Hubble system's display shows no picture** (`hq-mr86-1-main-display-1`, a `no-sync` fault
  inside it). It answers on every protocol and its **Signal State** reads `absent`; no picture on the
  input a system expects is the system's, so the meeting standard raises **No picture on the Main
  Display** on the system, the alarm's side panel naming the slot and the display. Lift the fault in the drawer
  and the signal reads `present` again, and the system's alarm clears.
- **The training room's presenter mic is nearly flat** (`hq-training-room-1-presenter-mic-1`, a
  `battery-low` fault inside it). Its **Battery Charge** reads 6%, so the official `battery-low` rule
  opens a **Warning**. Lift the fault and the charge reads back; the alarm clears once the pack is past
  a fifth.

The scene also carries a rule for a fault it does not start with: `display-powered-off` opens a
**Warning** on a display whose own power report reads `off` (standby pages no one, and a projector is
not a display), and clears when it reads on again. Power a display off and the alarm raises; send
it `set-power` `on` from its Commands panel and the alarm clears.

**Repair** either one and the next healthy reading clears its alarm, with the clear event beside the
fire on the component's activity. Neither the seed nor anyone else writes an alarm row: each is raised
and cleared by its rule. The lab's readiness line counts an impaired component's endpoints as broken on
purpose, so it never waits for them.

Loss shows from the far end too. [Platform health](/user-guide/platform/platform-health/#with-a-simulator)
sets what each simulated component saw beside what the outpost sent and the server collected: drop an snmp
component's packets and the outpost's **sent, not received** gap for snmp opens, read as impaired rather than
lost, while the component's received count falls; repair it and the attribution clears once the window
slides past the change.
