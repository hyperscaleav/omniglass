# Agents in CI

Four workflows run Claude Code agents (Anthropic's `claude-code-action`) on GitHub-hosted
runners, the same runners the [test gate](release-ci.md) uses, so testcontainers work
and no self-hosted runner ever runs code from a public repo. They are the only builder: the
homelab harness dispatcher they replace is retired. None of them changes a required check or a
ruleset, and none can merge ([ADR-2175](https://docs.omniglass.hyperscaleav.com/developer/architecture/decisions/adr-2175/)).

| Workflow | Starts on | Does |
| --- | --- | --- |
| `agent-build.yml` | `run:dev-gha` on an issue | builds the ticket into a draft PR that closes it, and marks it ready when done |
| `agent-review.yml` | every same-repo PR that is opened, pushed, reopened, marked ready or labeled, every merge-queue entry, and a manual run | runs the [adversarial review](https://github.com/hyperscaleav/omniglass/tree/main/.claude/skills/adversarial-review) read-only, as one call or as parallel lenses, posts its findings as one review, and passes its check only when it says ship |
| `agent-fix.yml` | `@hyperscale-agent` (or `@claude`) on a PR, a review that requests changes or mentions either name, or agent-review's own Changes requested; an approval or a plain comment review starts nothing and leaves no check (#3384) | pushes a fix to the PR's branch |
| `agent-test.yml` | `run:agent-test` on a same-repo PR | tries the PR out in a running copy of the app and posts one comment on what it saw; it blocks nothing ([below](#trying-a-pr-out)) |

Two more go with them. `agent-open-pr.yml` runs no agent: it opens a PR as the agents' App from a
branch a Claude session pushed, as described in [PRs from a session](#prs-from-a-session).
`agent-review-reply.yml` answers a person's reply on one of the reviewer's threads with one model
call, as described in [the reviewer on its threads](#the-reviewer-on-its-threads).

## The flow

Work moves through five stages, and the architect has three gates in them: starting the work,
merging it, and releasing it. Everything between the gates runs without a person.

1. **Backlog.** Ideas land as issues from anywhere: exploration, scoping, bug reports, the
   agents' own follow-ups.
2. **Todo.** The architect and the assistant groom the backlog about daily into tickets in the
   standard format (`/define-work`), with a `tier:*` and `risk:*` label. A ticket that needs
   another one first says so with GitHub's **blocked by** link, and a build refuses to start
   while any blocker is open. **Gate 1:** applying `run:dev-gha` is the
   approval to start.
3. **Build and review.** The builder opens a draft PR, and marks it ready once `make preflight`
   passes and `/ship-slice` is clean. Ready starts agent-review; its Changes requested starts
   agent-fix, whose push starts agent-review again. The loop ends when the reviewer says ship,
   which turns its check green, or after five fix rounds, when the PR parks with `needs-fred`.
4. **Merge.** **Gate 2:** the architect approves a PR whose checks are all green, the reviewer's
   ruling among them, and queues it; the [merge queue](release-ci.md#merging-through-the-queue)
   reruns the required checks on it on top of `main` and squash-merges it when they pass. There is
   no staging branch: `main` is the integration branch, a feature that is not ready ships dark
   behind a flag, and a bad merge is reverted on `main`.
5. **Release.** release-please keeps one release PR open on `main` with the next version and
   its notes ([release CI](release-ci.md)). There are no release branches and no
   backports: a fix ships in the next release. **Gate 3:** the architect merges the release PR,
   which tags the merge commit and publishes the release.

## Building a ticket

Apply `run:dev-gha` to an approved issue. The run starts only when all of these hold, and
otherwise takes the label off and comments why:

- **You are on the `maintainers` team.** GitHub lets anyone with triage access apply any label,
  so the workflow checks the team itself.
- **The issue was written by the `maintainers` or `contributors` team.** A ticket from outside
  the project is rewritten by a maintainer first.
- **No open PR already closes it.**
- **Nothing it is blocked by is still open.** Mark the order with GitHub's issue dependencies
  (**blocked by** on the issue). If the list cannot be read, the build is refused, not guessed.

The label comes off as the build starts, so applying it again is the retry. The run locks the
issue's conversation to collaborators while it works, moves the ticket to In Progress, and
follows CLAUDE.md like any session: test first, docs with the change, a draft PR with the
template that says `Closes #<n>`, then `/ship-slice`, then ready for review. Linking the PR
moves the ticket to In Review. The model follows the ticket's tier: Sonnet 5.5 (`claude-sonnet-5-5`) for `tier:jr` and
`tier:mid`, opus for `tier:sr`, with a turn cap per tier and a 240 minute limit. A run that
stops early comments on the issue with its link; one that runs out of room leaves the PR a
draft saying what is left.

Before it marks the PR ready, the builder reviews its own work the way agent-review will, because each
reviewer round costs 30 to 40 minutes (#2600). The prompt names the steps in order: `/adversarial-review`
on the full diff (the same anti-pattern catalog the reviewer's lenses check), then the neighbor check, then
`make preflight`, then `gh pr ready`. The neighbor check lists every UI label, user-facing term, flag, route
or identifier the diff added, renamed or removed and greps the whole docs tree for each old and new spelling,
fixing the hits or naming them in the PR body's Docs line. It is the same check `/ship-slice` step 5 holds a
person to; a docs lint catches a label a page quotes, this catches the terms a page teaches.

The PR body is the template filled in, never a free-form one: `gh` ignores the template when it
is given a body, so the agent copies `.github/pull_request_template.md` to `body.md`, fills it
in the house shape (a plain summary, the empty clip block, Needs you, Risk, the rest folded under
details) and opens the draft PR with `--body-file`. Then it records the PR's story in its own run
(#3369): it writes `web/e2e/stories/issue-<n>.yaml`, runs `make story`, reads the stills, and runs
`make story-publish`, which pushes the evidence through the checkout's token-wired `origin` and
writes the clip. Last it runs the body lint on the live body. A change with nothing to see writes
`story: none (<reason>)`, and a run whose token expired before publishing says so in that line.
agent-fix records again when its fix changes what the story shows, starting from the script on
the PR's evidence ref. The workflow-written bodies carry a `story: none (<reason>)` line too: the
rescue body says the agent stopped before finishing.

The App's token lasts an hour, and a build can run longer. When the agent's push or `gh` call
fails for that, it leaves the branch name, and the PR's title and body if none is open yet, in
files under the runner's temp folder and keeps working. After it stops, the workflow mints a
fresh token, pushes that branch (never with force, and only a branch named for this issue), opens
or readies the PR as the agent asked, and does its own closing steps with the new token. agent-fix
does the same for the PR's own branch.

## Review on every PR

Every same-repo PR that is not a draft or from dependabot gets one adversarial review: inline findings, each with
its failure scenario, and one summary review that requests changes or comments. It never
approves. Its check, `agent-review`, is the ruling: red while its latest review on the PR's
head requests changes or opens with a blocking count, green when it says ship. The review is composed and the ruling read
with the default branch's `scripts/agent-review.sh` and `scripts/agent-trust.sh`, so a PR
cannot rewrite its own check. The one exception was the PR that added `agent-review.sh`
(#2211): main had no copy yet, so its own review used the PR's.

Both main rulesets, "Protect main" and "main: architect approval", require `agent-review`
([ADR-2182](https://docs.omniglass.hyperscaleav.com/developer/architecture/decisions/adr-2182/)),
so a PR whose review requests changes cannot merge. A PR too large to read in full stays red too
([below](#the-one-shot-review)). If the reviewer cannot run at all, say the model is out of quota,
the check stays red until a rerun passes. The lens review uses Opus on PRs that close a `risk:high` ticket and
sonnet on the rest; the [one-shot review](#the-one-shot-review) uses Sonnet 5.5 on every PR. The
reviewer reads the diff and the code, never the PR's conversation.

The lens review runs as lenses side by side, so a large PR takes minutes, not the twenty one agent
took sweeping it alone (#2211). Each lens is its own job, `lens (<name>)`, with its own context
and a read-only token:

| Lens | Sweeps |
| --- | --- |
| `catalog-1`, `catalog-2`, ... | the [anti-pattern catalog](https://github.com/hyperscaleav/omniglass/tree/main/.claude/skills/adversarial-review/references/anti-patterns), dealt into even shards in name order (`SHARDS` in `scripts/agent-review.sh` sets how many), so a new entry joins a shard without a workflow change |
| `invariants` | the skill's invariants for the code outside `web/src`: routes gated, queries scoped, audits in-transaction, migrations idempotent, no fixed test ports, no mocked system under test; not dealt when the diff touches nothing outside `web/src` |
| `invariants-web` | the invariants that apply to `web/src`, with the solidjs skill loaded; not dealt when the diff touches no `web/src` code (#2216) |
| `queries` | what the diff asks of Postgres, with the [query check](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/adversarial-review/references/queries.md) ([below](#the-query-check)); dealt only when the diff changes a query, an index or a migration (#3707) |
| `neighbor` | the docs claims the diff falsifies, grepped in the docs pages and the decision files (`docs/src/content/docs` and `docs/src/content/decisions`; not the generated pages), where a decision file still stating the old behavior is an advisory finding |

Splitting `invariants` by area and scoping the `neighbor` grep keep any one lens from judging the whole of a
mixed diff. The lens jobs check out one commit, and read the PR's whole diff from `.agent-review/pr.diff`
(and, in a re-review, the changes since the last reviewed head from `.agent-review/review.diff`), both computed
once in `plan`, where the history is, so no lens fetches it.

A lens posts nothing. It returns its surviving findings as JSON, and the `agent-review` job,
which waits for every lens, posts them as one review: a finding on a diff line becomes an inline
comment, any other goes in the review's body. One blocking finding from any lens makes it
request changes (on a PR its own App wrote, GitHub allows only a comment, so the review
comments and opens with the blocking count), so agent-fix still sees one review per round and the five-round cap still
counts rounds, not lenses. A lens that fails, times out or runs out of its turns fails the check rather than passing
without its part; rerunning the failed jobs retries it.

The review is short to read (#2224). Its body opens with one ruling line, `✅ Ship · nothing found`,
`❌ Changes requested · N blocking · M advisory`, or `⚠️ N advisory` when every finding is advisory,
then one strip with each lens's mark, then one line per finding that is not on a diff line. Each
inline comment opens with its finding's title in bold. The failure, the fix and each lens's notes
sit in collapsed `<details>` blocks under them.

A re-review starts from what changed. After the first review, a push is reviewed from the head the
reviewer last reviewed: the PR's own commits since, with what a merge from `main` brought in left
out. That diff is where the lenses look first, not a fence: they read any code, read the whole
PR diff, and run `go build`, `go vet` and `go test` when a finding turns on what the code does, and
they raise a finding wherever the new changes cause or expose a problem. A force push that
rewrites that history, or a last review that left a blocking finding in its body rather than on a
line, gets a full review instead. The diff under review also picks the lenses and their turns. A
diff that touches no code (Go, web, shell, SQL or the workflows) runs only the `neighbor` lens,
plus the `recheck` lens when earlier findings are still open, and the turn limit grows with the
diff, from 40 for up to 100 changed lines to 120 past 2,000.

Open findings carry forward, and each one is rechecked. Every unresolved thread the reviewer
opened, outdated ones included, still counts in the next ruling. When any are open, the re-review
adds a `recheck` lens that goes through them one by one against the PR as it is now and says fixed
or open for each. The reviewer then replies on each thread (`✅ Verified fixed at <sha>` or
`❌ Still open at <sha>`, with what it saw) and resolves the fixed ones. A thread stops counting only
when the recheck lens says fixed and no other lens raised it again, or when a person resolves it,
so a blocker nobody fixed keeps the check red. A finding a lens raises again on an open thread is
not posted twice.

### The reviewer's instructions come from the base branch

A PR must not be able to tell its own reviewer what to think. So every job that reads the agent
config first puts the base branch's copy over the PR's checkout (`agent-review.sh base-config`):
`CLAUDE.md`, `CLAUDE.local.md`, `AGENTS.md`, `.claude/`, `.claude.json` and `.mcp.json`, at any
depth. A config file that only the PR has is removed. That covers the lens dealing in `plan`, every
lens, and the one-shot prompt and its verify session, in shadow mode as well.

A PR that changes these files is still reviewed. The reviewer reads the change in the diff, as
content, and the review says which files it read that way. So a new or edited skill or catalog entry
starts to guide reviews once it is merged, not before.

The workflow files are not part of this: a `pull_request` run uses the PR's own copy of them. The
agents' App cannot edit them, and a person who does still needs the architect's approval to merge.

### The reviewer on its threads

The reviewer talks on the threads it opened, and its newest review is the one that counts.

- **Replies.** A person's reply on a thread the reviewer opened starts `agent-review-reply` on
  `pull_request_review_comment: created`; a top-level comment, an App's reply and a reply on a person's
  thread do not (`agent-review.sh reply-gate`). One model call, no agent and no tools, sees only the
  thread, the lines it points at and the finding's catalog entry (`reply-prompt`). The reviewer answers on
  the thread and resolves it when the reply settles the point, because the finding was wrong or the reason
  given holds. Otherwise it says what is still missing and leaves the thread open. A reply that also
  mentions `@claude` still starts agent-fix.
- **Advisories are resolved as they are posted (#2222).** "Protect main" counts every unresolved review
  thread, so an advisory that stayed open would block the merge on each rerun. The reviewer posts an
  advisory finding inline as usual, then resolves its own advisory threads once the review is up
  (`advisory-threads`): they stay readable on the diff, collapsed as resolved, and a review with only
  advisory findings leaves no unresolved thread. A blocking finding keeps its thread open and the review
  still requests changes. A resolved advisory is no longer carried forward or rechecked, which is the
  point: it never made the review request changes. It still keeps a repeat from being posted: an
  advisory finding on the lines of one of the reviewer's resolved advisory threads, with the same
  rule, is not posted again (`resolved-advisories`), so an advisory nobody fixes does not come back as a
  new resolved thread on each rerun. A blocking finding there is new and posts, and so does one that comes back on a thread resolved
  after a reply ("Verified fixed", or a person's): only a thread resolved on posting, which still has
  just the reviewer's one comment, counts.
- **Verified fixed resolves.** A thread the reviewer replies "Verified fixed" on is resolved in the same run,
  advisory threads included; `thread-of` finds a thread from its comment when the open list has no id.
- **Supersede.** Each review's first line carries the head it covers (`... · head <sha>`). After posting,
  the reviewer minimizes its earlier reviews as outdated (`minimizeComment`, OUTDATED), edits one GitHub
  will not minimize down to `Superseded by review <id>.`, and dismisses each earlier Changes requested
  review, so the PR's review state is the newest review's: a clean review no longer leaves the PR blocked
  (`supersede`). The verdict still reads the reviewer's latest review on the head.
- **Round count.** Dismissed reviews no longer say CHANGES_REQUESTED, so agent-fix counts the
  `<!-- agent-review round blocking=N ... -->` marker in each review body instead (`rounds`), and the
  five-round park still holds.

The review posts as a second GitHub App, `hyperscale-reviewer`, when one is set up. GitHub lets
no App request changes on a PR it wrote, and the agents' App writes most PRs here, so without
the second App a blocking review on one of those can only comment. The check still fails, since
the ruling reads the blocking count at the top of the comment, but agent-fix does not start.

In the merge queue the check reports without reviewing again: it reads the ruling already
given on the queued PR's head, so `agent-review` can be made required without holding the queue.
A label other than `review:deep` does the same on the PR, so adding one never turns the check
green. A label added while the head's first review is still being written waits for that review run, 40 minutes at most, before it
reads (#2839), so it does not read no review and leave a failed run on the head. `agent-trust.sh settle`
decides: wait only when the head has no review of the reviewer's and an earlier run is still in
flight; a head with no review and no run on the way to one still fails.
A draft, a fork PR and a dependabot PR are not reviewed, and their check passes with the reason
in its log, as a skipped check would. A run asks GitHub whether the PR is still a draft, since the event
that started it can be older than "ready for review" (#3711). A fork or dependabot PR's merge queue entry passes the same
way, since the reviewer posted no review on it to read (#3406, #2182). The architect's approval is
the only review such a PR gets.

The reply to a thread has a workflow of its own for the sake of the required check. Every run of a
workflow reports all its jobs on the PR's head, and a skipped required check counts as passed, so a
reply must not leave a check called `agent-review` behind.

### The query check

A diff that changes what the code asks of Postgres is also read for slow database work (#3707), in
both review modes. That is a changed SQL file, any changed Go in the storage package, or a changed
line of SQL in other Go that ships. A diff with none of these does not pay for it. The reader's
questions are in
[queries.md](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/adversarial-review/references/queries.md):

- a statement that runs once per item of a list
- such a statement reading the whole list on every run, even when running per item is right
- locks taken one per item, or held while slow work runs
- a filter, join or foreign key with no index, and a new index nothing uses
- a read with no limit on a table that grows
- a statement that Postgres may compile on every call
- a migration that holds a large table

**What blocks:** statements, locks, or the time locks are held, that grow with the size of the fleet on
a path that runs often (a landing, the evaluation tick, the sweep, the notification worker, a
list the console polls), and a statement that runs once per item and reads the whole list each
time. Everything else is advice. No time limit blocks, because a time changes
from machine to machine and a count does not.

Reading cannot find everything, so the author measures too. `make query-cost` prints what each
statement of a path costs at two fleet sizes
([how it works](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/test-driven.md#measuring-what-a-path-asks-of-postgres)),
and the `query-cost` check fails a PR that changes a query and shows neither that table nor
`query-cost: none (<reason>)`. The reviewer never reads the PR's text, so a missing measurement is
the check's to raise, not the reviewer's.

### The one-shot review

The lens review costs about $8 a PR, mostly in agent turns that re-read the same skill and
catalog (#2250). The one-shot review does the same sweep in one model call. The repo variable
`AGENT_REVIEW_MODE` picks the reviewer: `lens` (the default) or `oneshot`.

- **One call.** `scripts/agent-review.sh context` lays the whole review into one prompt. First come the
  skill and every catalog entry, with the `solidjs` skill for a diff under `web/src` and the
  [query check](#the-query-check) for one that changes a query (the same on every run, so they are
  cached), then the issue the PR closes, the diff, each changed file with
  line numbers (the lines around each hunk for a file past 800 lines), the docs lines that name
  what the diff changes, and each open thread with its lines as they are now. One Claude Code
  call on the plan's token, with no tools, returns the findings and a recheck of every open
  thread in the lenses' format. It runs as the `oneshot` job, outside the checkout, so nothing
  in the PR's own settings loads.
- **A large PR is reviewed in parts (#3134).** One call takes a prompt of about a million tokens
  at most, and a rollup past that used to fail with no review at all. The diff is built in `plan`
  from the checkout, never from GitHub's PR diff, which refuses a PR of over 300 files.
  `agent-review.sh shrink` leaves out what no reviewer reads: files marked `linguist-generated` in the base branch's
  `.gitattributes` (the PR's own marks do not count, so it cannot hide its files; a new generator needs no change here), media, lockfiles and the generated
  docs and screenshot paths. They are named in the review, under "Left out of the reviewed text". The reviewer is told about them too: its input lists each file with its lines added and removed, and says they are in the PR but not shown, so it does not report them as missing or not regenerated (#3654). On a re-review, whose diff holds only the latest push, it is also given the files the PR changed in earlier pushes, so a file added earlier is not reported as missing either (#3383).
  `agent-review.sh budget` turns a budget of 600,000 tokens (3 bytes a token) into the bytes of diff
  one call may take, after the skill, the catalog and the room the changed files and docs lines
  take. A diff past it goes through `agent-review.sh split`: files are grouped by area (the first two
  directories), whole areas packed into parts, and each part is its own `oneshot (oneshot-N)` job with
  its own call and the open threads on its files. One review merges every part's findings. A single
  file larger than a part is cut at the part's size and named under "Reviewed in part only". A diff
  that fits is one part named `oneshot`, as before. Each part is a model call, so at most 12 are
  reviewed. A diff that needs more is reviewed in its first 12 parts; the files of the rest are listed
  in the review as not reviewed, with their count, and the review opens with the same `not fully
  reviewed` blocking line, so the check stays red.
- **A part that returns nothing is named, not lost.** If a part's call fails (the prompt estimate
  is a byte count, so a very dense diff can still pass the limit), its job does not fail the
  run. It hands the review a result listing the files it held, and the review opens with
  `agent-review: N blocking · not fully reviewed`, lists those files as not read, and stays red (a comment, since
  there is no code finding to fix). The next push reviews the whole PR, not the changes since, and so does the `review:deep`
  label. A re-run of the same head does not: it already has a review (#2277).
- **Verify only when unsure.** A blocking finding the call could not trace to the end from the
  code it was shown is marked `verify`. Only then does a short read-only agent session (15 turns)
  read the code and run `go build`, `go vet` and `go test` to settle it. A finding it refutes is
  dropped. One it gives no word on still counts.
- **Same ruling.** Its findings go through the same review, carry-forward, ruling and
  five-round cap as the lenses'. A finding it raises on a thread it judged fixed in the same
  call is dropped, so it never blocks on what it just called fixed.
- **A deep review on request.** A maintainer adds the label `review:deep` to run the lens
  review on that PR, in either mode.
- **Shadow mode.** Run agent-review by hand (Actions, agent-review, Run workflow) with a PR
  number, and a past head of it if you like. It runs the one-shot review on that head, writes
  its findings and cost to the run's summary and an artifact, and posts nothing. That is how
  the replay on past PRs is run before `oneshot` becomes the default.

### Red or conflicted PRs wait

A push to a PR that conflicts with its base, or whose other checks already failed, gets no new
review. The `plan` job waits for the PR's other checks, 40 minutes at most, then reviews, or
holds: the check goes red and says why. Push a fix that turns the PR green, and that push is
reviewed. A `review:deep` label is never held.

### A reviewed head is not reviewed twice

agent-review runs on opened, synchronize, reopened, ready_for_review, labeled and a manual dispatch,
so the same head commit can come up more than once. Before any wait or model call, `plan` asks
`agent-review.sh seen` (#2277): is there a completed review on this head by an App bot (not pending,
not dismissed, carrying the round marker every review ends with)? If so the run makes no model call
and says so in its job summary, naming the review. A PR run then re-reads the reviewer's ruling, so the
required check still reports what the earlier review said; a manual run just stops.

A push of a new commit always reviews, since the new head has no review of its own. So do the
`review:deep` label and a manual run started with `force: true`. A draft that was skipped as a draft
has no review, so marking it ready reviews it.

## Trying a PR out

A maintainer adds `run:agent-test` to a PR. `agent-test.yml` builds the app from it, starts the app in the
[sealed sandbox](https://docs.omniglass.hyperscaleav.com/developer/contributing/lab/sandbox/), and has an
agent use it. It then posts one comment, and updates that comment on the next run. The label comes off as
the run starts, so adding it again is the retry
([ADR-3944](https://docs.omniglass.hyperscaleav.com/developer/architecture/decisions/adr-3944/)).

**What it tries**, three missions at most, in this order:

1. The PR body's `Try this` list: plain sentences under a line that says only "Try this". Lines it does not
   get to are named in the comment.
2. One ready-made mission from `web/e2e/explorer/missions.yaml`, when the diff touches the files it lists.
3. The agent's own, from the diff and the issue the PR closes (read only when one of the two teams wrote it).

Then up to four checks past the happy path: bad input, Escape, a reload, Back, a phone width, a read-only
person. It also opens every page and looks for errors, and it gives at most five opinions on how the changed
screens look and feel.

**How to read the comment**

| It says | It means |
| --- | --- |
| broke | it failed the same way twice, on two fresh copies, and not on the commit the PR branched from |
| worked on a second try | it failed once and not again, so it is not a finding |
| broken before this PR | the older commit fails the same way |
| no clear result | not a pass: the agent could not do it, or has a picture it will not show |
| checked | a check of who may do what, or of a secret; the result is never public |
| not tested | nothing was tried, and why: the build failed, the app did not start, time ran out |

It is a plain comment, so it blocks nothing and starts no `agent-fix`. A maintainer who agrees with a
finding asks for the fix with `@hyperscale-agent`. The pictures live on the PR's evidence ref, under
`agent-test/`, beside the PR's story. The run's summary has its time and cost.

A PR branched from before the sandbox (#3968) reads "not tested": merge main in and add the label again. A PR
that conflicts with main gets no run at all, because GitHub starts none.

**The model has no tools.** It returns text: scripts in the walkthrough format, a word on why one stopped, and
opinions. The default branch's own code checks that text and plays the scripts. So a PR that talks the model
round can only change what it says.

| Job | Holds | Runs the PR's code |
| --- | --- | --- |
| `plan` | the App's token | no: it reads the diff as text |
| `build` | nothing | yes: its build steps, with the internet |
| `test` | the model's token, only in the steps that ask it | yes: in the sandbox, in steps with no key |
| `post` | the App's token | no |
| `private` | the key of the sealed report, the App's token | no |

### A security finding stays private

The comment, the log, the artifacts and the evidence ref of a public repo are all public. So a check of access
reads "checked" whether it passed or failed. What was found goes into one encrypted file, `sealed.bin`, in the
run's `agent-test-out` artifact. Every run has one, and it is always the same size. The `private` job opens it and,
when something in it needs a person, opens a draft security advisory, which only maintainers can read. That
job always prints the same line, so when it cannot open the advisory nothing public says so. To read a run's
report by hand:

```bash
node web/e2e/agenttest.mjs unseal sealed.bin seal.key
```

Without the key, or without the App's permission to write advisories, nothing is tried and the comment says so.

## Asking for a fix

Mention `@hyperscale-agent` in a PR comment or a review comment, or submit a review that requests
changes, and an agent addresses that feedback and pushes to the PR's branch. `@claude` still works
too. The agent reads only the comment or review that started it. Write the ask the way you would to a colleague:

```text
@hyperscale-agent the retry in poller.go never backs off; add the backoff and a test for it
```

agent-fix reviews its own round before it pushes (#2600): `/adversarial-review` on the commits it made in
that run (not what a merge of `main` brought in), then the same neighbor check for every label, term, flag,
route or identifier those commits added, renamed or removed. One self-review per round, scoped to the round's
diff, so a fix does not add findings of its own and start another round.

agent-fix answers each point on one line in its status comment, `✅ <point> · Fixed in <sha>`
or `↩️ <point> · Not changed`, with its reasons collapsed under them. A point counts as fixed
only when its commit is one the run pushed.

agent-fix also answers each review thread it read, as the agent App, never a person (#2217). The
agent gives every thread its own point, including the open threads from earlier reviews, and the
workflow does the rest after the run:

- **Fixed.** A thread a commit this run pushed fixed gets `✅ Fixed in <sha>` and is resolved. A
  thread an earlier commit already fixed is not this run's to claim: it is left open, and the
  reviewer resolves it once a re-review no longer raises it.
- **Not changed.** A thread the agent read and left gets `↩️ Not changed: <reason>` and stays open
  for a person. The exception is an advisory finding (the reviewer's comment says
  `severity=advisory`) where the agent marks no change as the right answer: it gets
  `↩️ No change needed: <reason>` and is resolved. A blocking finding is never resolved this way.
- **One reply per thread.** Several points on one thread make one reply, and a fixed point wins.

A PR whose agent-review says ship and whose threads agents addressed can merge without anyone
resolving a thread by hand. The reviewer still resolves its own threads that a later review no
longer raises, as [above](#the-reviewer-on-its-threads).

When agent-review requests changes, agent-fix answers it automatically, up to five rounds per
PR. After the fifth the PR parks: it gets the `needs-fred` label and a comment, and waits for a
person to request changes, mention `@hyperscale-agent` or take it over. Fork PRs
are skipped.

## Green before it pushes

Both agents run `make preflight` before their last push, and before an agent-build PR is marked ready, and push the finished work only when it passes (agent-build's earlier pushes, [below](#work-survives-an-early-stop), need the step's own tests). It runs what
the PR's required checks run for the files the change touches: it pipes them through
`scripts/ci-changes.sh`, the rule CI's changes job uses, and runs `make gen` with a drift check
(gen area), the web tests (web), the Go and netadmin tests and the migration check against
`origin/main` (go), and the docs build (docs). A docs-only change runs no Go or web tests; a
path no area claims, or anything under `scripts/`, runs everything. The agent-config guard runs
on every push. The e2e tier and the image smoke stay CI-only.
`scripts/preflight_test.go` fails if the target and the workflows it mirrors drift apart.
Run it yourself before you push a PR by hand; it needs Docker and a fetched `origin/main`.

agent-fix merges `main` into the PR's branch before the agent starts, with
`scripts/agent-sync.sh merge`, and hands the agent any conflicts as its first job.
claude-code-action puts main's copies of the agents' own config (`CLAUDE.md`, `.claude/`,
`.mcp.json` and the like) into the work tree, and an agent PR must not commit them: `make
preflight` fails an agent's run that does, and after the run agent-fix puts main's copies
back in one commit if any slipped through. A ticket labeled `area:ci` may change that config;
a PR a person opens is never held to it.

## Work survives an early stop

The agent runs as `claude -p`, which exits the moment the model ends its turn, and the runner
is thrown away with whatever was not pushed. Run 44743523903 on #2223 ended at turn 142 of 200
with a commit and a worktree of edits, nothing pushed, and a green job. So the work is kept two
ways:

- **The agent commits as it goes.** After each completed step (code with its tests green, docs,
  screenshots) it commits, each commit ending `Refs #<issue>`, never `Fixes` or `Closes`.
  agent-build also pushes after each step: there is no PR yet, so no review starts. agent-fix
  pushes once, at the end, after its last commit and a green `make preflight`, because its PR
  exists and every push to it starts an agent-review. agent-build opens its draft PR once, after
  the last push. Neither ends its turn with work outstanding: they wait in the foreground, and
  `Monitor` is disallowed.
- **The workflow saves what is left.** After the agent, `scripts/agent-rescue.sh` reads the
  checkout in a step with no token (no git in the agent's tree beyond `ls-files`, with a scrubbed
  environment) and builds a bare repo holding the branch: its commits, plus any uncommitted files
  as one `wip: agent stopped before finishing, Refs #<issue>` commit. main's agent config is taken
  from the branch, never from the checkout. The next step pushes it with the fresh token, never
  with force, and refuses a branch that touches `.github/workflows`. agent-build also opens a draft
  PR that closes the issue when none exists, its body saying the agent stopped early and quoting
  its last message. agent-fix only pushes, once: the PR exists, that push is the only extra review, and a run whose
  only unpushed commit is the merge of `main` pushes nothing.

A rescued branch has not passed `make preflight`. Continue it with `@hyperscale-agent` on the PR.
A push to a branch with no PR starts no workflow: agent-review runs on `pull_request` only, and the
others run on pushes to `main` and `release/**` only (`scripts/agent_rescue_test.go` holds that).

## Seeing an agent at work

An agent run says so where it was started. agent-build posts one comment on the issue and
agent-fix posts one on the PR, each saying the agent is working, with a link to the run. When
the run stops, the same comment is edited to say what happened: the PR a build opened, the commit
a fix pushed, or that nothing was pushed, followed by the agent's own few lines on why. A run that
breaks says so in that comment too, with the reason its job gave (all its turns used, say) and how
to retry.

agent-fix also puts an `agent-fix` check on the PR's head. It stays in progress while the agent
works, then finishes as success when the run pushed, neutral when it pushed nothing, and failure
when the run broke. A run that pushed shows the finished check on the new head as well, since a
PR lists only its head's checks. The check is not required; it is there to be seen.

Every agent-build and agent-fix run also keeps what the agent did, as an artifact on the run
named `agent-transcript-<issue or PR>-<run id>`, for 14 days. It holds the action's transcript
and `agent-commands.json`: each shell command the agent ran with its exit code, then whether
`make preflight` and `make test` ran and how each last ended. This is how a red push is told apart
from a flake: an agent that never ran preflight shows it. The repo is public, so its artifacts
are too, so `scripts/agent-transcript.sh` keeps no tool output (each result is cut to its exit
code line) and masks secrets in what is left: the run's own tokens by value, with their base64
forms, then private keys, tokens, JWTs, Authorization headers and URL credentials by shape.

## PRs from a session

A Claude session that opens its PR with a person's token makes that person the author, and GitHub
never counts an author's approval, so the architect could only merge it by bypassing the rules.
Instead the session pushes its work to a `claude/` branch and dispatches `agent-open-pr.yml` with
the branch, a title and a body. The workflow opens the PR with the agents' App token, so the
author is `hyperscale-agent[bot]` and the architect's approval counts. A PR the App opens starts
agent-review and the required checks like any other.

Only a maintainer may dispatch it, only for a `claude/` branch that is already pushed and has no
open PR. The gate is `scripts/agent-trust.sh open`; a refusal fails the run with its reason.

## Who can start what

| Who | Can start |
| --- | --- |
| `maintainers` team | builds (`run:dev-gha`), fixes, tries (`run:agent-test`), PRs from a session's branch |
| `contributors` team | fixes, and their comments reach a building agent |
| anyone else | nothing; their comments never reach a model |

A team member also needs write access to the repo for a mention to run, because the action
itself refuses anyone without it. The gate is `scripts/agent-trust.sh`, tested in
`go test ./scripts/`.

## What keeps outside text away from the model

The repo is public, so anyone can open an issue or comment. Labels are not the risk (only
triage access can set them); text a model reads while holding a write token is. Layers, each
enforced in the workflow rather than asked of the model:

1. **The ticket arrives as a file.** The build reads a file the workflow writes: the issue body
   and only the two teams' comments. The fix reads only the feedback that started it.
2. **The conversation is locked** to collaborators while a build runs.
3. **No outside code runs next to a token.** `agent-test` runs a PR's code only in a job that holds nothing, or in
   the sandbox in a step that holds nothing. The workflows use `pull_request`, never
   `pull_request_target`, and skip forks. No bot is admitted but the agents' own App and the
   reviewer App.
4. **The token is narrow.** The agents' App has no Workflows permission, so an agent cannot edit
   these files, and both main rulesets still need the architect's approval to merge. The
   reviewer's lenses hold read-only tokens; only the `agent-review` job, which runs no model,
   can write a review.

The action also strips hidden content (HTML comments, invisible characters, image alt text,
hidden attributes) from what it hands the model.

## Setup

The workflows do nothing until the repo variable `AGENT_CI_ENABLED` is `true`. Before that, an
org owner:

- adds the secret `CLAUDE_CODE_OAUTH_TOKEN` (from `claude setup-token`; switching to an API key
  or Bedrock later is one input per workflow);
- adds the variable `AGENT_APP_CLIENT_ID` and the secret `AGENT_APP_PRIVATE_KEY` for the agents'
  GitHub App, which needs Contents, Pull requests and Issues write, Checks write (for the
  `agent-fix` check), Projects write (for the board), org Members read (for the team checks),
  and no Workflows permission;
- adds the variable `REVIEWER_APP_CLIENT_ID` and the secret `REVIEWER_APP_PRIVATE_KEY` for the
  reviewer App, `hyperscale-reviewer`, which needs only Contents read and Pull requests write;
  without them agent-review posts as the agents' App, as above;
- creates the `contributors` team (`maintainers` exists), and creates the `run:dev-gha` label;
- for [trying a PR out](#trying-a-pr-out): creates the `run:agent-test` label, gives the agents' App
  "Repository security advisories" write and accepts it on the installation, and makes the pair of keys below. The
  public half is the variable `AGENT_TEST_SEAL_PUBLIC_KEY` and the private half the secret
  `AGENT_TEST_SEAL_PRIVATE_KEY`. Keep a copy of the private half where only maintainers can reach it.

```bash
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out seal.key
openssl pkey -in seal.key -pubout -out seal.pub
gh variable set AGENT_TEST_SEAL_PUBLIC_KEY <seal.pub
gh secret set AGENT_TEST_SEAL_PRIVATE_KEY <seal.key
```

Every run draws on the subscription the token belongs to, and parallel runs share its limits. A
run that hits a limit fails and is retried by applying the label again.
