# CI and review lessons from bug sweeps

Each is a failure that looks like a broken PR but is not, and what to do.

## Lint read an old body

The `pr-body` check reads the PR body as it was when the run started. A PR opened before its
story was published fails lint for a missing clip even after the clip is in the body. Rerunning
the failed job reuses that old body. Edit the body (any small change) to start a fresh run.

## The review waits for green checks

agent-review does not review while any check on the head is red, including a check that was
cancelled and replaced by a newer passing run. Rerun the review once the newest run of every
check is green.

## A rerun reuses old context

Rerunning agent-review's failed jobs reviews with the context it had before: the issue text and
the body as they were. After you change the issue or the body, push a new head (merge `main`
in, never an empty commit) to get a review that reads the new text.

## A review held for a red lint stays red on rerun

When agent-review's plan runs while lint is red (most often a body still waiting for its
story), it fails with "no review while lint failed". Rerunning the run's failed jobs fails the
same way, even after a newer lint run passes: only the final job reruns, on the plan's old
answer. A body edit does not help either, since the review starts only on a push, a label or
a manual run. Once every check is green, rerun the plan job itself
(`gh api -X POST repos/<owner>/<repo>/actions/jobs/<plan job id>/rerun`), as the workflow's
own header says, or add the `review:deep` label.

## A grouped PR reads as scope creep

The reviewer checks each change against the issues the PR closes, and a sweep issue's
out-of-scope line usually says the other findings have their own issues. On a PR that closes
several sweep issues, it flags the other issues' fixes as unrelated, then withdraws once told
the grouping was approved. Say so near the top of the body so the finding never comes up.

## Write the ruling into the issue

When the architect picks an option that differs from the issue's acceptance criteria, edit the
criteria to the ruling before the PR's review runs. The reviewer checks the PR against the
issue; a mismatch is a blocking finding, and a blocking finding starts agent-fix, which tries to
make the PR match the old wording. If agent-fix starts anyway, ask the architect before
cancelling its run, then reply on the review thread pointing at the updated issue.

## A new failure may depend on the time of day

A test that reads the real clock through some path can fail only inside one window of the day.
Inside that window it fails for every commit you try, so checking commits one by one points at
the wrong one. Note when the failing run started, and rerun outside that window before
bisecting. A rerun that passes there is the clue.

## Sweep PRs collide in the queue

Two sweep PRs that edit one file (a shared script, a big test file) can both be green and still
conflict once one merges. The other drops out of the merge queue. Merge `main` into it, keep
both changes, rerun what the conflict touched, push, and tell the architect: the push clears
the approval, so it needs approving and queueing again.

Most of these are two new tests added at the end of the same file. Put a new test beside the
ones it is closest to, not at the end, and the two merge cleanly. When you resolve such a
conflict, move the block there too, so it does not collide with the next sibling.

## A merge can outdate a test that was right

After you merge `main` in, a test can fail because its fake server lacks a route the page now reads,
or because an access change took away the right the test relied on. Fix what the test sets up. Do not
loosen what it checks.

## One run does not measure a CI split

Runners differ in speed. When you split a slow job into parts, time the parts on several runs before
you call them even.

## Only one rerun

A failed job gets at most one rerun. A second failure is a finding: read the log, fix it or
file it.
