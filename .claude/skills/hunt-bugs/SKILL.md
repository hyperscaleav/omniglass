---
name: hunt-bugs
description: "Use when asked to hunt for bugs in waves, to break the app on purpose, or to run the bug loop (#4163): finders attack a fresh lab and bring scripts that prove each bug, the session running the loop sorts them, builders fix them through /sweep-bugs, and the finder then attacks the fix. Holds the roles, the caps, the finder's brief, the prove step, what each wave counts, and when to stop. Never merges."
---

# Hunt bugs in waves

`/explore` uses the app as a person would and files what got in the way. This skill sets out to
break it, has the breaks fixed, and then tries to break the fixes. One session runs the loop, and
fresh sessions do the work.

## Two rules

- **The agent that finds a bug never fixes it.** It would test for the fix it has in mind.
- **The agent that fixes a bug never signs it off.** The finder does.

The architect approves and queues every pull request. Nobody in the loop merges.

## One wave

### 1. Seek

Start three finders, each a fresh cloud session with one mission from
`web/e2e/explorer/missions.yaml` and a lab of its own. Use Opus. Keep a stronger model for one or
two narrow, hard hunts, such as access rules or several servers at once. Each finder's brief says:

- the mission's id, the commit or release to attack, and "find and report, never fix, never file";
- how to stand the lab up: `probe.sh hold`, as `/explore` does, or for a mission with `from`, the
  upgrade lab below;
- act as the mission's `user`. The owner's token is for looking up what was really stored;
- **every bug comes with a script** (curl, the CLI, or Playwright through `/drive-console`) that
  starts from a fresh lab, says what should happen, and exits non-zero when it does not. Run it
  twice. A bug that shows once is reported as such, not as proven;
- what was expected, and where that is written: a docs page, an ADR, the API's own description, or
  how the same thing works on a sibling page. "I would have done it differently" is not a bug;
- at most 10 bugs, worst first. Data that is lost or wrong beats a crash, and a crash beats friction;
- what was tried and held, in one list, so the next wave does not repeat it;
- a security finding goes in the report only, marked as one.

**The upgrade lab** starts on an older release, holds data, and moves to this tree's build:

```bash
make                                              # the build to upgrade to
PROBE_USER=<mission.user> bash web/e2e/upgrade.sh start <mission.from>
set -a; . web/e2e/probe/out/stack.env; set +a     # then use the old release, and make things
node web/e2e/upgradesnap.mjs take before.json
PROBE_USER=<mission.user> bash web/e2e/upgrade.sh swap
set -a; . web/e2e/probe/out/stack.env; set +a
node web/e2e/upgradesnap.mjs take after.json
node web/e2e/upgradesnap.mjs compare before.json after.json
bash web/e2e/upgrade.sh release
```

Read the release notes first: a change they name is not a bug, unless what they say is not what
happens. The lab puts its own seed back on each start, so judge by the things you made yourself.

### 2. Sort

Done by the session running the loop, not by the finder:

- rerun every script on a fresh lab. Drop what does not fail, and count it;
- drop what an open issue already covers, adding the new evidence there;
- file the rest with `/file-bug`, one issue each, with the script in the Spec;
- a security finding goes straight to the architect and is never detailed in a public issue, pull
  request or log;
- put every bug that needs a decision on one page, with a recommendation.

### 3. Fix

Run the builders as `/sweep-bugs` does: about five at a time, test first, each pull request verified
before it is called ready. Cap a wave at about 10 pull requests: review time is the real limit. Take
the worst bugs first and leave the rest filed.

### 4. Prove

Before a pull request is called ready, send the finder that found the bug back to it, on a lab built
from the pull request's head:

1. Its own script now passes, twice.
2. It spends about 10 minutes trying to break the fix nearby: the same mistake on a sibling page, the
   same input another way, the steps in another order, another person's role.

A break that the fix should have covered goes back to the builder. A different bug is a new finding
and does not hold the pull request. Write the result in the pull request's folded details.

### 5. Learn

For every real bug, ask why no test caught it, and add the thing that would have: a test, a check, or
a mission. Then open one small pull request that puts the wave's lessons into this skill, `/explore`
or `/sweep-bugs`.

## What each wave counts

Post these on the loop's issue when the wave ends:

- of the bugs reported, how many were real;
- of the fixes, how many passed review the first time;
- how many fixes came back.

When two waves in a row find little that matters, change the missions or stop.
