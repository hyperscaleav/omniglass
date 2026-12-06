---
title: "Every install ships a Simple Meeting Room standard (#3284)"
date: 2026-12-05
refs: [3284, 3250]
---

The shipped standard templates gain **Simple Meeting Room**: a display slot and a video bar slot,
each accepting its component type, with no product pinned and no parent. Every install offers it,
lab or not, so an operator can create a standard from it on the boot seed alone and build a system
to it from scratch. `TestANonLabServerCreatesTheSimpleMeetingRoomStandard` pins the listing and the
create on a server that is not a lab; the shipped catalog's dry-run and the lab's create-every-standard
test cover it with the rest.
