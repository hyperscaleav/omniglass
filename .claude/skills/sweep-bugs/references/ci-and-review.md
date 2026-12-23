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

## Write the ruling into the issue

When the architect picks an option that differs from the issue's acceptance criteria, edit the
criteria to the ruling before the PR's review runs. The reviewer checks the PR against the
issue; a mismatch is a blocking finding, and a blocking finding starts agent-fix, which tries to
make the PR match the old wording. If agent-fix starts anyway, ask the architect before
cancelling its run, then reply on the review thread pointing at the updated issue.

## A new failure may depend on the time of day

A test that reads the real clock through some path can fail only inside one window of the day.
Before blaming a commit, note when the failing run started. Checking commits one by one inside
that window makes every commit after the real cause look guilty, and every one before it too.
Rerun outside the window; a rerun that passes is the clue.

## Sweep PRs collide in the queue

Two sweep PRs that edit one file (a shared script, a big test file) can both be green and still
conflict once one merges. The other drops out of the merge queue. Merge `main` into it, keep
both changes, rerun what the conflict touched, push, and tell the architect: the push clears
the approval, so it needs approving and queueing again.

## Only one rerun

A failed job gets at most one rerun. A second failure is a finding: read the log, fix it or
file it.
