---
title: "A simulated device is a Go family or a YAML profile that names Go blocks"
date: 2026-12-28
status: Accepted
summary: "A simulated device may be written as a profile: one YAML file that holds what the device is and picks Go blocks for what it does. It loads into the same `spec.Spec` a Go family returns, so the engine does not know which it was. Hard limits keep behavior out of the file."
refs: [4178, 3520, 2829]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [simulation](/concepts/collection/simulation/)
- **Decision:** a simulated device is written as a Go family or as a **simulation profile**, and both run side
  by side. This replaces the rule in [ADR-2829](/developer/architecture/decisions/adr-2829/) that a simulated device is a
  Go family. A profile is one YAML file in `internal/labcatalog/profiles/`: its state, its interfaces, what each
  route answers, and the changes it makes by itself. Each change names a **block**, a behavior written in Go
  with its own tests, and gives it paths and numbers. `sim/profile` reads the file into the `spec.Spec` a Go
  family returns, so the engine is the same for both. The Kestrel VRoom and the Meridian extender are the first
  two, and their Go families are deleted.
- **What keeps it small:** no loops, no includes (YAML's own anchors, merges and tags are refused too) and no
  scripts or templates. An expression gives one value in at most 200 characters, a file has at most 450 lines,
  one file holds one profile, and every block has its own tests. Each limit has a test. A file that breaks one
  is refused whole, naming the line and the reason, and so is a file with any other mistake.
- **What a block remembers is the block's.** A block that needs notes of its own (the call block knows which
  meeting it was hung up on) keeps them under `status.sim`. A profile cannot set or read them.
- **Context:** a Go family can do anything, so to know what a device answers you read a program, and a person
  who cannot write Go cannot add a device. The earlier YAML profiles were deleted (#2837) because their
  behavior was in templates: logic in a file, with no types and no tests. The line this time is between facts and
  behavior. Facts are in the file and behavior is in Go. We rejected scripts in the file (Starlark or
  templates), which bring back untested logic, and generating Go from YAML, which gives two things to keep.
- **How the two were proven:** each profile ran beside its Go family for four simulated days, on one clock, one
  calendar and the same random draws, with every state, answer, OID, event and listing compared
  (`spectest.Replay`, kept for the families that move next). The extender had no difference in a value. The
  VRoom had one: a dial whose body is not a JSON object is refused as every other control route refuses it
  ("the request body is not a JSON object"), where it named the missing `id`. Three VRoom documents and one
  extender document changed their spacing and kept their values. One note no interface serves was renamed
  (`status.sim.net_event` is now `status.sim.uplink_event`).
- **Web pages:** the VRoom's page is unchanged. It is still a Go template, in `sim/profile/page/kestrelvroom`,
  and its profile names it. A later step puts a page's HTML and CSS in the profile itself, with no script of its own (#3520).
