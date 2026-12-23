---
title: "An agent with no tools tries a pull request out, and a security finding is never public"
date: 2026-12-23
status: Accepted
summary: "A maintainer's label, run:agent-test, has an agent use a running copy of a pull request and post one comment. The pull request's app runs in the sealed sandbox. The model has no tools: it writes scripts and opinions as text, and the default branch's code checks them and plays them. Five jobs keep the keys apart from the pull request's code. A check of access reads the same in public whether it passed or failed, and what it found reaches the maintainers sealed."
refs: [3944, 3945, 961, 2182, 2175]
---

- **Date:** 2026-12-23 | **Status:** Accepted | **Pages:** [the sandbox](/developer/contributing/lab/sandbox/), and the agents in CI guide in the repository (`.claude/skills/contribute/references/agents-in-ci.md`)
- **Decision:** `agent-test` runs when a maintainer adds `run:agent-test` to a pull request from this repository. It builds the app at the pull request's commit, starts it in the sandbox ([ADR-3945](/developer/architecture/decisions/adr-3945/)), tries at most three missions and a few checks past the happy path, and posts one plain comment that it updates on later runs. It blocks nothing, sets no check and starts no fix.
  - **The model has no tools.** It is asked for text three times: which scripts to play, why a script stopped, and how the screens look. The default branch's code checks each answer and plays the scripts with the walkthrough player we already have. Words that talk the model round can change what it says, and nothing else.
  - **Five jobs, each with only what it needs.** `plan` holds the App's token and reads the diff as text. `build` runs the pull request's build steps and holds nothing. `test` runs the app in the sandbox, and only its steps that ask the model hold the model's token. `post` holds the App's token and writes the comment. `private` holds the key to the sealed report.
  - **What counts as broken.** A step failed, the model says the app is at fault, it failed the same way on a second fresh copy, and it does not fail that way on the commit the pull request branched from. A crash or a server error counts without the model's word.
  - **A security finding stays private.** A check of access reads "checked" in public, passed or failed, with no name of the agent's own: it read the diff, and in a trial the name it chose gave the finding away. Anything else that turns out to be about access or a secret reads "no clear result". The facts go in an encrypted file that every run makes, always of one size. A last job opens it and, when needed, opens a draft security advisory. A picture is shown only when both readers of it say it shows nothing private. Without a key to seal with, nothing is tried.
- **Who can put what in front of the agent.**
  - *The author of the pull request:* its title, the `Try this` list, the diff, and every word and picture the app shows. All of it is marked as text to read, between markers it cannot guess.
  - *Someone outside the project:* the titles of open issues, which only our own code reads, to link a finding to. The body of the issue the pull request closes is read only when a maintainer or contributor wrote it. Comments are never read. A pull request from a fork starts nothing.
  - *The rules, the scripts and the reference text* come from the default branch.
- **Context:** Reading a diff does not show that a button does nothing or that a screen is ugly. A sweep of the console by agents found most problems by using it: bad input, Escape, a reload, a narrow screen. The obvious build, an agent with a browser and a shell beside the pull request's app, puts a token, a model that reads hostile text and a way to act in one place.
- **What is left.**
  - *The test job is one machine.* The sandbox shares its kernel, so code that breaks out of a container, or out of the browser that opens its pages, could reach the model's token there. It would reach no token that can write to GitHub: that job has none.
  - *The workflow file is the pull request's.* GitHub runs a labeled pull request's own copy. Someone who can push a branch here can already change any workflow, as with `agent-review`. The sealed report's private key and the App's key are in reach of the same people.
  - *The access checks lean on the model.* A finding is held back when the script was marked as about access, its person has limited rights, the model calls it a security matter, or its words match a wide list. A bypass that is none of these could be told as an ordinary failure.
  - *How long a run takes is public.* A failed check of access is played again, as any failure is, so a careful reader could guess that something failed. Not what.
  - *An advisory that cannot be opened says so nowhere public.* The job checks its keys in the open first. After that, a failure is silent on purpose, and the sealed report is still there to read by hand.
  - *It is a small test.* "Nothing is shown as broken" is not proof that nothing is.
- **Rejected:**
  - *An agent with a browser and a shell:* more freedom to explore, but hostile text would then steer something that can act. The scripts lose little, because a stopped script comes back once with its picture to be corrected.
  - *Saying in public that a security problem was found, without details:* on an open pull request, that alone tells a reader where to look.
  - *Posting video:* nobody can check each frame of a clip for a secret, so it posts pictures.
  - *Handing the built image to the test job:* only the `omniglass` binary is needed, so only that crosses over.
