---
title: Quick start
description: "Start a lab with a simulated fleet on Docker, unplug a device in the console, and watch an alarm open and clear."
sidebar:
  order: 2
---

The quickest way to see what Omniglass does is to break something and watch. A **lab** is the real server and console, with its own Postgres and an outpost collecting from a simulated fleet. On it you see the whole loop: a device fails, an alarm opens and the health of its system changes, with nothing real at risk. It takes a few minutes.

## Before you start

- **Docker.** The lab runs everything in containers: Docker Desktop on macOS or Windows, or Docker Engine on Linux.
- **The `omniglass` program.** Download it for your computer from the [latest release](https://github.com/hyperscaleav/omniglass/releases/latest): Linux (x86-64 or ARM), macOS (Intel or Apple silicon) or Windows (x86-64). [Install](/deployment/install/#download-a-binary) shows how to check the download and put it on your path, including the extra step macOS needs the first time.
- **A web browser,** to open the console. The lab serves it on port 8080, so that port must be free (or choose another with `--port`).
- **Enough free memory.** The lab checks your machine has room before it creates anything, and tells you if it does not.

## Start the lab

With the release program installed:

```bash
omniglass lab run
```

It pulls the matching Omniglass image the first time. To build from the source instead, you need git and make as well (the build itself runs in Docker):

```bash
git clone https://github.com/hyperscaleav/omniglass.git && cd omniglass
make
./bin/omniglass lab run
```

When the lab is up it prints:

```text
Your omniglass lab is ready (it took 14s).

  Console    http://127.0.0.1:8080/web
  Sign in    user dev, password dev

  Stop it    press Ctrl-C here. Your lab's data is kept for next time;
             omniglass lab run --fresh starts over from the seed.
```

## Break a device

1. Open the console and sign in as `dev` / `dev`. Every screen carries a **Lab instance** banner.
2. On Home, the **Need attention** card counts the systems and components in outage, degraded or incomplete. The lab plants a few faults, so it may not read zero.
3. Open **Simulation** in the sidebar. It lists every simulated component.
4. Type `hq-mr86-1-touch-control-1` in the filter. This is the touch panel of Hubble, one of the AV systems at the lab's headquarters.
5. Open the row's **Break** menu and choose **Unplug**. The device goes dark on every protocol, and the row shows an `unplugged` fault chip with how long it has held.
6. Press Ctrl-K (Cmd-K on a Mac) and jump to `hq-mr86-1-touch-control-1`.
7. Wait. The reachability rule that ships with Omniglass opens a **High** alarm once the panel has stopped answering for 15 seconds. The page shows it within about a minute.
8. Open the **Hubble** system. Its **Why** strip names the alarm.
9. Back on the panel's page, click the **x** on the fault chip. The panel is plugged back in.
10. The alarm clears on the next reading.

Press Ctrl-C to stop; the data stays for next time. To learn more about the lab, such as the faults it plants and how to start over, see [Lab usage](/developer/contributing/lab/running/).

You have just seen the loop the whole product is built on: a device fails, a rule raises an alarm, and the health of the system it belongs to changes. [Basics](/getting-started/the-model/) names each part of that loop. When you are ready for more, the [Walkthroughs](/getting-started/walkthroughs/) show other everyday tasks on the same lab, one recorded step at a time.
