---
title: Simulator
description: "Run the simulator beside an outpost: the flags, the privileges each one buys, and the simulated world to collect from."
sidebar:
  order: 5
---

The simulator is the same binary, so a deployment can serve simulated components to an outpost
without a physical device. This page is the how-to for standing one up and granting it what it needs; the
concept is [simulation](/concepts/collection/simulation/) and the operator's walk-through is
[simulate a fleet](/user-guide/platform/simulation/). To try it with nothing to set up but Docker, use
[the lab](/developer/contributing/lab/).

The same binary simulates components. The simplest way is to let the outpost run it:
`omniglass outpost run --simulate` runs the simulator in the outpost's own process, serving every component
placed on that outpost whose product it has a profile for, each on its own loopback address
([simulation](/concepts/collection/simulation/), and the operator's walk-through in
[simulate a fleet](/user-guide/platform/simulation/)). One process means one network namespace, so the
simulated components sit on the loopback the outpost collects from by construction, and one identity:
the simulator uses the outpost's own name and certificate, with no second enrollment.

```bash
omniglass outpost run --name edge-hq --token "$OUTPOST_TOKEN" --simulate
```

`--impairments`, `--port-offset` and `--poll` are the simulator's flags, and the outpost refuses them
without `--simulate`. A simulator crash stops the outpost with it, so run it under something that
restarts it (a container restart policy, as the [lab](/developer/contributing/lab/) does).

To keep the simulator a process of its own beside an outpost, `omniglass sim run` does the same with the
outpost's identity. It must share the outpost's loopback: the same host, or the same container or pod
network namespace. It must also share the outpost's identity folder, since the token works once. With Docker, start the
outpost with a volume for its data folder (`-v omniglass-outpost:/var/lib/omniglass`), then run the simulator in the
outpost container's namespace with the same volume:

```bash
docker run -d --name omniglass-sim --network container:omniglass-outpost -v omniglass-outpost:/var/lib/omniglass \
  -e OMNIGLASS_SERVER -e OMNIGLASS_OUTPOST_NAME -e OMNIGLASS_OUTPOST_TOKEN \
  ghcr.io/hyperscaleav/omniglass sim run
```

Either way the simulator runs unprivileged, and each privilege it is given buys one thing:

- **Ports below 1024** (SNMP 161, HTTP 80, SSH 22). In a container, Docker already lets any user bind
  them; in Kubernetes, set the safe sysctl `net.ipv4.ip_unprivileged_port_start=0` on the pod. A bare
  binary needs `sudo setcap cap_net_bind_service=+ep ./omniglass`. Without any of these, lift the ports
  with `--port-offset 10000` and aim the endpoints at the lifted ports
  (`omniglass seed-dev --sim-port-offset 10000` seeds the world that way, on a database `omniglass migrate` has run against).
- **Ping.** The outpost's pinger is unprivileged: the kernel must let its group send ICMP echo through
  `net.ipv4.ping_group_range` (with Docker, `--sysctl net.ipv4.ping_group_range="0 65535"`). Keep the
  range inside the groups the container's user namespace maps: rootless Docker maps 65537 of them, and
  a wider range is refused, so the container never starts.
- **Ports the outpost must not take.** An outpost beside the simulator opens a UDP socket for each UDP
  endpoint, on a free port Linux picks. If Linux picks a port a simulated component needs, that component
  cannot start until the outpost restarts. The Newtron touch panels use 51325 to 51327, inside the range
  Linux picks from, so keep them out of it (with Docker,
  `--sysctl net.ipv4.ip_local_reserved_ports=51325-51327` on the outpost's container, whose network the
  simulator shares). The lab does this for you; its
  [topology table](/developer/contributing/lab/running/#what-runs-with-which-privilege) lists every port it
  keeps free.
- **Impairments and truthful ping** need `--impairments` and `NET_ADMIN`
  (`docker run --cap-add NET_ADMIN`), because they rewrite the firewall and traffic shaping of the
  network namespace the simulator runs in. Grant it only in a namespace of the simulator's own (a
  container or pod), never on a workstation's host namespace: there the same rules would apply to the
  whole machine's loopback. Without it, every loopback address answers ping and impairments are
  reported unavailable; collection still works.

On **macOS**, loopback answers only `127.0.0.1` until an address is aliased, so a bare binary needs an
alias for each simulated address it serves (the lab's fleet uses `127.60.0.0/16`), for example
`for i in $(seq 1 20); do sudo ifconfig lo0 alias 127.60.0.$i up; done`. Impairments are Linux only.

## Seed a different world

The lab and `omniglass seed-dev` both seed the one simulated world by default
([ADR-2863](/developer/architecture/decisions/adr-2863/)):
the `corporate` scenario at 20 systems with the training scene, its simulated endpoints on an outpost
per site (`seed-dev` makes `edge-hq`, `edge-regional-01` and `edge-branch-01` when they are missing).
`--systems` sizes the world and `--scene` names the scene (empty for none). `--scenario <name>` stands
up another scale lab scenario, or `empty`, a fresh install with nothing in it beyond the boot seed. The
list is the command's own help, rendered in the [CLI reference](/reference/cli/seed-dev/#omniglass-seed-dev).
The world is idempotent: a re-run creates only what is missing. Pick a scenario with `--scenario` for
the lab (on its first run, or with `--fresh`), or `STACK_SCENARIO` for the probe's lab (on a fresh
install either is the server and its owner alone, and no outpost runs, since the outpost's simulated
components come from the world), and size a probe's lab with `STACK_SYSTEMS`:

```bash
omniglass lab run --fresh --scenario empty
STACK_SYSTEMS=300 make probe
```

:::caution[Breaking: the hand-seeded dev fleet and its scenario names are gone]
The CLI no longer accepts `--scenario dev`, `large`, `degraded` or `storm` (on `lab run`, `lab seed`
or `seed-dev`): each fails naming the scenarios that exist. They were the hand-written fleet in
`seed-dev`, and its copies and its alarm storm, retired with it (#2935). Use `corporate` sized by
`--systems`, and `empty` for a fresh install. A database seeded with the dev fleet is not laid over by
the world: start the lab again with `--fresh`.
:::

The training scene plants one secret cascade to read. The simulated panel login (`sim-panel-login`) exists at the platform, on the
headquarters' divisible conference room (the location `hq-tower-12-01`), and on the touch panel
inside it (`hq-divisible-conference-1-touch-control-1`), so the
panel's [effective secrets](/reference/cli/component/#omniglass-component-effective-secret) (the secrets resolution on the component's page in the
console, or `omniglass component effective-secret list <panel id>`) show the panel's own copy as the winner with
the room's and the platform's shadowed beneath it. Another component in that room resolves the room's
copy, and every component elsewhere the platform's. Secrets carry no system band, so there are three
tiers, not four. Re-seeding creates none of them twice.

## Limits today

- **No Helm sidecar.** The chart does not offer a simulator as a sidecar in the outpost's pod. Tracked in [#892](https://github.com/hyperscaleav/omniglass/issues/892).
