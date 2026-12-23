---
title: "The sandbox is the lab in one sealed container, for code nobody has approved"
date: 2026-12-23
status: Accepted
summary: "omniglass lab sandbox runs the lab's own plan as processes in one throwaway container, beside a stock Postgres image held to a digest, so a pull request can be tried without reaching our keys, the host or the internet. Only the omniglass binary is taken out of the image being tried. One outpost serves every site. The network has no way out, and a fixed relay passes in the console's port. It shares lab run's seed and settings, and lab run stays as it is."
refs: [3945, 3944, 1193, 19]
---

- **Date:** 2026-12-23 | **Status:** Accepted | **Pages:** [the sandbox](/developer/contributing/lab/sandbox/), [lab usage](/developer/contributing/lab/running/)
- **Decision:** `omniglass lab sandbox` runs one lab in one container and removes it when it stops. It is for trying a pull request before anyone has approved it. `omniglass lab run` ([ADR-1193](/developer/architecture/decisions/adr-1193/)) stays the way to learn, to build a change of your own and to run a large fleet.
  - **It is the lab's own plan.** The sandbox takes the plan `lab run` makes and runs each container's command, with its settings, as a process. Neither has a seed or a setting of its own to drift.
  - **The image being tried is not started.** The `omniglass` binary is copied out of it and handed to a stock `postgres:18` container over its standard input. A hostile image's startup command, settings and volumes have no effect. The product image does not change.
  - **That same stream is how it stops.** It stays open while the command runs. However the command ends, the stream closes and the sandbox ends with it.
  - **One outpost serves every site.** Outposts that share a loopback address overwrite each other's fault rules, and an unplugged device then reads as up. The seed binds every site to the first site's outpost.
  - **The network has no way out.** It is internal, the host has no address on it, and IPv6 is off at both ends. A relay (HAProxy, held to a digest, no rights, no packet forwarding) sits on it and on a second network that publishes the console on `127.0.0.1`.
  - **Rights and limits.** Every capability is dropped but the two that hand each process its own user, and `NET_ADMIN`, which only the outpost is given. No process can gain rights. The files are read-only, all writes go to memory, and memory, CPU, processes and logs are capped.
- **Context:** A tool that uses a pull request the way a person would (#3944) has to run code nobody has approved. The lab was not built for that: its containers reach the internet, its outpost runs as root, and it hands the server the settings and secrets in your shell. ADR-1193 chose Docker for real addresses, ports, ping and faults on a Linux kernel, and those reasons still hold here.
- **What a test found, past the plan we started from.** A program with the most a pull request is ever given (`NET_ADMIN` on its own network) tried to get out. Three ways worked before they were closed. The relay forwarded packets to the host, because a container takes that setting from its host. A new interface came up with IPv6 on and reached the host's bridge. A host with its reverse path filter off accepted one-way packets. The first two are closed by settings, and the last is checked and refused. The same program runs in the integration test, beside a copy that nothing holds back, to show that its attempts are real.
- **What is left.** The container shares the host's kernel, so an attack on the kernel is not stopped. Building the image and opening the console in an everyday browser both run the pull request's code outside the sandbox. What the console and the command line say is that code's word. The [page](/developer/contributing/lab/sandbox/#what-it-does-not-protect-you-from) says what to do about each.
- **Rejected:**
  - *A Postgres built into the binary (#19):* a bigger change to the product than a test tool should bring. The stock image does the job.
  - *A namespace per outpost inside the container:* it keeps an outpost per site but needs `SYS_ADMIN` and AppArmor off, which gives the untrusted code far more than it saves.
  - *An image built on Postgres with the binary added:* one more image to build for every commit, and what started would be the pull request's to decide.
  - *Docker's internal network alone:* it publishes no port, and leaves the host's own services reachable from inside.
