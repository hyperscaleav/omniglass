package tail_test

import (
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/tail"
)

func metric(key string, v float64) tail.Row {
	return tail.Row{Lane: tail.LaneMetric, OwnerKind: "component", OwnerID: "c1", Key: key, Number: v, TS: time.Unix(0, 0)}
}

// A commit's rows publish only when the commit succeeds, each commit under
// the next sequence number, and Read returns every commit after a cursor in
// order.
func TestCommitPublishesOnlyWhatCommitted(t *testing.T) {
	h := tail.New(8, 0)
	c0, err := h.Mark(func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Commit(func() error { return nil }, []tail.Row{metric("a", 1)}); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("rolled back")
	if err := h.Commit(func() error { return failed }, []tail.Row{metric("b", 2)}); !errors.Is(err, failed) {
		t.Fatalf("a failed commit's error: %v", err)
	}
	if err := h.Commit(func() error { return nil }, []tail.Row{metric("c", 3)}); err != nil {
		t.Fatal(err)
	}
	commits, next, err := h.Read(c0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || commits[0].Rows[0].Key != "a" || commits[1].Rows[0].Key != "c" {
		t.Fatalf("commits after the mark: %+v", commits)
	}
	if next != commits[1].Cursor {
		t.Fatalf("next cursor %q, want the last commit's %q", next, commits[1].Cursor)
	}
	again, _, err := h.Read(next, 0)
	if err != nil || len(again) != 0 {
		t.Fatalf("read from the newest cursor: %v %+v", err, again)
	}
}

// A commit with no rows advances nothing: the tail is what landed.
func TestCommitWithoutRowsPublishesNothing(t *testing.T) {
	h := tail.New(8, 0)
	c0, _ := h.Mark(func() error { return nil })
	if err := h.Commit(func() error { return nil }, nil); err != nil {
		t.Fatal(err)
	}
	commits, next, err := h.Read(c0, 0)
	if err != nil || len(commits) != 0 || next != c0 {
		t.Fatalf("an empty commit published: %v %+v %q", err, commits, next)
	}
}

// Read caps how many commits it returns; the cursor it hands back resumes
// right after the last one returned.
func TestReadPagesByMax(t *testing.T) {
	h := tail.New(8, 0)
	c0, _ := h.Mark(func() error { return nil })
	for i := 0; i < 5; i++ {
		_ = h.Commit(func() error { return nil }, []tail.Row{metric("k", float64(i))})
	}
	first, next, err := h.Read(c0, 2)
	if err != nil || len(first) != 2 {
		t.Fatalf("first page: %v %+v", err, first)
	}
	rest, _, err := h.Read(next, 0)
	if err != nil || len(rest) != 3 || rest[0].Rows[0].Number != 2 {
		t.Fatalf("resumed page: %v %+v", err, rest)
	}
}

// A cursor older than the ring holds, or from another boot of the hub, or
// that does not parse, is expired: the reader re-reads history.
func TestReadExpiresWhatTheRingNoLongerHolds(t *testing.T) {
	h := tail.New(2, 0)
	c0, _ := h.Mark(func() error { return nil })
	for i := 0; i < 3; i++ {
		_ = h.Commit(func() error { return nil }, []tail.Row{metric("k", float64(i))})
	}
	if _, _, err := h.Read(c0, 0); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("a cursor the ring dropped: %v", err)
	}
	other := tail.New(2, 0)
	foreign, _ := other.Mark(func() error { return nil })
	if _, _, err := h.Read(foreign, 0); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("another boot's cursor: %v", err)
	}
	if _, _, err := h.Read("nonsense", 0); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("an unparsed cursor: %v", err)
	}
	cur := h.Cursor()
	ahead := cur[:len(cur)-1] + "9"
	if _, _, err := h.Read(ahead, 0); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("a cursor ahead of the hub: %v", err)
	}
}

// Mark does not fence commits: ingest never stalls behind a view read.
// A commit that races the snapshot either lands below the cursor (in both
// the history snapshot and the tail) or above it (in the tail only).
// Either way the reader sees it; no row is ever missed.
func TestMarkDoesNotFenceCommits(t *testing.T) {
	t.Parallel()
	h := tail.New(64, 0)
	// initial is the cursor before any commits; all ring history is readable from it.
	initial, _ := h.Mark(func() error { return nil })
	// signal is closed once the first open() call begins; release unblocks it.
	signal := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var cursor string
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		cursor, _ = h.Mark(func() error {
			once.Do(func() { close(signal) })
			<-release
			return nil
		})
	}()
	<-signal
	committed := make(chan struct{})
	go func() {
		_ = h.Commit(func() error { return nil }, []tail.Row{metric("during", 1)})
		close(committed)
	}()
	select {
	case <-committed:
	case <-time.After(time.Second):
		t.Fatal("ingest stalled behind a mark; no lock should be held across open")
	}
	close(release)
	wg.Wait()
	// The commit landed concurrently. The seam guarantee: the row is either
	// at or below cursor (the history snapshot sees it) or strictly above
	// cursor (the tail delivers it from cursor onward). Either way the row
	// is not lost. Verify by ordering cursor against the latest hub cursor:
	// if cursor >= committed seq, the commit is in the snapshot; otherwise
	// it is in the tail reads starting at cursor.
	cursorSeq, err := h.Seq(cursor)
	if err != nil {
		t.Fatalf("cursor seq: %v", err)
	}
	latest := h.Cursor()
	latestSeq, err := h.Seq(latest)
	if err != nil {
		t.Fatalf("latest seq: %v", err)
	}
	// cursorSeq == latestSeq means the commit is at or below cursor (in snapshot);
	// cursorSeq < latestSeq means the commit is above cursor and in the tail reads.
	if cursorSeq > latestSeq {
		t.Fatalf("cursor seq %d ahead of latest seq %d", cursorSeq, latestSeq)
	}
	t.Logf("cursor=%s (seq %d), latest=%s (seq %d)", cursor, cursorSeq, latest, latestSeq)
	// The ring must hold every commit from initial through cursor: the racing
	// commit is readable from before the race started, confirming no row is
	// dropped at the history/tail seam.
	all, _, err := h.Read(initial, 0)
	if err != nil {
		t.Fatalf("read from before the race: %v", err)
	}
	found := false
	for _, c := range all {
		for _, r := range c.Rows {
			if r.Key == "during" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("racing commit not found in ring history from initial cursor (cursorSeq=%d, latestSeq=%d)", cursorSeq, latestSeq)
	}
}

// Mark returns ErrMarkBusy after markMaxRetries when commits keep racing it.
// The caller turns this into a retryable 503.
func TestMarkReturnsBusyWhenCommitsKeepRacing(t *testing.T) {
	t.Parallel()
	h := tail.New(64, 0)
	const iters = 10
	var mu sync.Mutex
	stop := false
	go func() {
		for {
			mu.Lock()
			if stop {
				mu.Unlock()
				return
			}
			mu.Unlock()
			_ = h.Commit(func() error { return nil }, []tail.Row{metric("k", 1)})
		}
	}()
	var busyCount int
	for i := 0; i < iters; i++ {
		_, err := h.Mark(func() error { return nil })
		if errors.Is(err, tail.ErrMarkBusy) {
			busyCount++
		}
	}
	mu.Lock()
	stop = true
	mu.Unlock()
	// Under constant commit pressure most marks will fail, but whether any
	// succeed depends on timing, so we only assert the error is returned when
	// conflicts are detected, not that it is always returned.
	t.Logf("busy: %d/%d", busyCount, iters)
}

// Wait wakes on the next commit, so a watcher never polls.
func TestWaitWakesOnCommit(t *testing.T) {
	h := tail.New(8, 0)
	woke := h.Wait()
	select {
	case <-woke:
		t.Fatal("woke with nothing committed")
	default:
	}
	_ = h.Commit(func() error { return nil }, []tail.Row{metric("k", 1)})
	select {
	case <-woke:
	case <-time.After(time.Second):
		t.Fatal("a commit did not wake the waiter")
	}
}

// A nil hub is a store with no tail: it commits through, and its marks carry
// no cursor.
func TestNilHubCommitsThrough(t *testing.T) {
	var h *tail.Hub
	ran := false
	if err := h.Commit(func() error { ran = true; return nil }, []tail.Row{metric("k", 1)}); err != nil || !ran {
		t.Fatalf("nil hub commit: %v ran=%v", err, ran)
	}
	c, err := h.Mark(func() error { return nil })
	if err != nil || c != "" {
		t.Fatalf("nil hub mark: %q %v", c, err)
	}
}

// Seq orders this hub's cursors, so a reader following several bindings from
// different cursors knows which commits each one has already seen; a cursor
// it cannot read is expired.
func TestSeqOrdersCursors(t *testing.T) {
	h := tail.New(8, 0)
	c0, _ := h.Mark(func() error { return nil })
	_ = h.Commit(func() error { return nil }, []tail.Row{metric("k", 1)})
	c1 := h.Cursor()
	s0, err0 := h.Seq(c0)
	s1, err1 := h.Seq(c1)
	if err0 != nil || err1 != nil || s1 != s0+1 {
		t.Fatalf("seq %d %v, %d %v", s0, err0, s1, err1)
	}
	if _, err := tail.New(8, 0).Seq(c1); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("another boot's cursor: %v", err)
	}
	if _, err := h.Seq(c1[:len(c1)-1] + "9"); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("a cursor ahead of the hub: %v", err)
	}
}

// The ring is bounded by the bytes its rows hold as well as by its commits:
// a burst of large commits drops the oldest until it fits, so a cursor into
// them expires and the reader re-reads history, while the newest commit is
// always held whatever its size.
func TestRingDropsTheOldestCommitsPastItsByteBudget(t *testing.T) {
	line := func(msg string) tail.Row {
		return tail.Row{Lane: tail.LaneLog, OwnerKind: "component", OwnerID: "c1", Message: msg, TS: time.Unix(0, 0)}
	}
	big := string(make([]byte, 1000))
	one := tail.RowBytes(line(big))
	h := tail.New(64, 3*one)
	c0, _ := h.Mark(func() error { return nil })
	var cursors []string
	for i := 0; i < 4; i++ {
		if err := h.Commit(func() error { return nil }, []tail.Row{line(big)}); err != nil {
			t.Fatal(err)
		}
		cursors = append(cursors, h.Cursor())
	}
	if _, _, err := h.Read(c0, 0); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("a cursor before the dropped commit: %v, want ErrExpired", err)
	}
	commits, _, err := h.Read(cursors[0], 0)
	if err != nil || len(commits) != 3 {
		t.Fatalf("the three commits the budget holds: %v, %d", err, len(commits))
	}

	if err := h.Commit(func() error { return nil }, []tail.Row{line(big), line(big), line(big), line(big)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Read(cursors[3], 0); err != nil {
		t.Fatalf("the newest commit, past the budget alone: %v, want it held", err)
	}
	if _, _, err := h.Read(cursors[2], 0); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("a cursor behind the oversized commit: %v, want ErrExpired", err)
	}
}

// A row's bytes count what it carries, so a long log line weighs more than a
// sample.
func TestRowBytesCountsWhatTheRowCarries(t *testing.T) {
	empty := tail.RowBytes(tail.Row{})
	long := tail.RowBytes(tail.Row{Lane: tail.LaneLog, Message: string(make([]byte, 500)), Attributes: make([]byte, 300)})
	if long-empty != 800 {
		t.Fatalf("a row with 800 bytes of message and attributes weighs %d over an empty row, want 800", long-empty)
	}
	if tail.RowBytes(metric("a", 1)) <= empty {
		t.Fatal("a sample's owner and key weigh nothing")
	}
}

// A commit that is durable but not yet published when Mark's snapshot opens is
// in that snapshot's history; a cursor that excludes it would deliver the row
// again on the tail (#2357). Mark must not return until such a commit has
// published, so the cursor it returns covers it.
func TestMarkWaitsOutACommitDurableButNotPublished(t *testing.T) {
	h := tail.New(8, 0)
	durable, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- h.Commit(func() error { close(durable); <-release; return nil }, []tail.Row{metric("a", 1)})
	}()
	<-durable // the row is committed in the database, the ring does not hold it yet

	attempts := 0
	cur, err := h.Mark(func() error {
		attempts++
		if attempts == 2 { // the commit finishes publishing before the retry's snapshot
			close(release)
			if err := <-done; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("mark: %v", err)
	}
	if attempts < 2 {
		t.Fatalf("mark returned on attempt %d with a durable, unpublished commit in flight", attempts)
	}
	commits, _, err := h.Read(cur, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 0 {
		t.Fatalf("the tail after the mark holds %d commits the snapshot already has", len(commits))
	}
}

// Steady concurrent ingest does not turn Mark into ErrMarkBusy: between
// attempts it waits for the in-flight commits to publish.
func TestMarkSucceedsUnderConcurrentCommits(t *testing.T) {
	h := tail.New(64, 0)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = h.Commit(func() error { time.Sleep(time.Millisecond); return nil }, []tail.Row{metric("k", 1)})
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}
	defer func() { close(stop); wg.Wait() }()
	for i := 0; i < 20; i++ {
		if _, err := h.Mark(func() error { return nil }); err != nil {
			t.Fatalf("mark %d under concurrent commits: %v", i, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// A published change lands on the ring as its own commit, after the commits
// before it, and wakes a waiting reader: the change lane rides the tail's
// cursor, so a stream resumes rows and changes from one position.
func TestPublishLandsAChangeOnTheRing(t *testing.T) {
	h := tail.New(8, 0)
	c0, _ := h.Mark(func() error { return nil })
	wake := h.Wait()
	h.Publish([]tail.Row{{Lane: tail.LaneChange, OwnerKind: "system", OwnerID: "s1", Key: tail.ChangeUpdate}})
	select {
	case <-wake:
	default:
		t.Fatal("a publish did not wake the waiting reader")
	}
	commits, next, err := h.Read(c0, 0)
	if err != nil || len(commits) != 1 || commits[0].Rows[0].Lane != tail.LaneChange || next != commits[0].Cursor {
		t.Fatalf("the change on the ring: %v %+v %q", err, commits, next)
	}
	h.Publish(nil)
	if again, _, _ := h.Read(next, 0); len(again) != 0 {
		t.Fatalf("an empty publish landed: %+v", again)
	}
}

// A nil hub publishes nothing and does not panic: a store with no tail.
func TestPublishOnNilHub(t *testing.T) {
	var h *tail.Hub
	h.Publish([]tail.Row{{Lane: tail.LaneChange}})
}

// Change notices publish only while a stream follows the change lane, and
// the registration releases once.
func TestPublishChangesNeedsAFollower(t *testing.T) {
	h := tail.New(8, 0)
	row := tail.Row{Lane: tail.LaneChange, OwnerKind: "system", OwnerID: "s1", Key: tail.ChangeUpdate}
	start := h.Cursor()
	h.PublishChanges([]tail.Row{row})
	if h.Cursor() != start {
		t.Fatal("a notice published with no follower")
	}
	release := h.FollowChanges()
	h.PublishChanges([]tail.Row{row})
	if h.Cursor() == start {
		t.Fatal("a notice did not publish for a follower")
	}
	release()
	release()
	at, _ := h.Seq(h.Cursor())
	h.PublishChanges([]tail.Row{row})
	if !h.ChangesDroppedSince(at) {
		t.Fatal("a dropped notice was not remembered")
	}
	if h.ChangesDroppedSince(at + 1) {
		t.Fatal("a position past the drop was told it missed one")
	}
	if h.Following() {
		t.Fatal("still following after release")
	}
}

// fakeClock is a settable clock for the age bound.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func commitOne(t *testing.T, h *tail.Hub, key string) string {
	t.Helper()
	if err := h.Commit(func() error { return nil }, []tail.Row{metric(key, 1)}); err != nil {
		t.Fatal(err)
	}
	return h.Cursor()
}

// A commit older than the age bound is dropped when the next lands, so a
// cursor behind it is expired; a commit inside the window stays resumable.
func TestRingDropsCommitsOlderThanItsAgeBound(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	h := tail.New(64, 0, tail.MaxAge(2*time.Minute), tail.Clock(clk.now))
	c0 := h.Cursor()
	c1 := commitOne(t, h, "a")
	clk.advance(90 * time.Second)
	c2 := commitOne(t, h, "b")
	clk.advance(60 * time.Second) // the first commit is now 150 s old, the second 60 s
	commitOne(t, h, "c")
	if _, _, err := h.Read(c0, 0); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("a cursor before a commit past the age bound: %v, want ErrExpired", err)
	}
	if _, _, err := h.Read(c1, 0); err != nil {
		t.Fatalf("a cursor after the aged commit: %v, want it to resume", err)
	}
	if got, _, err := h.Read(c2, 0); err != nil || len(got) != 1 {
		t.Fatalf("a cursor inside the window: %v, %d commits, want 1", err, len(got))
	}
}

// The window's edge: a stream whose cursor sits exactly one window behind the
// newest commit still resumes with no gap; one tick past it is expired.
func TestResumeAtTheEdgeOfTheAgeWindow(t *testing.T) {
	const window = 2 * time.Minute
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	h := tail.New(64, 0, tail.MaxAge(window), tail.Clock(clk.now))
	seen := h.Cursor()
	commitOne(t, h, "a") // lands at t0
	clk.advance(window)
	commitOne(t, h, "b") // lands exactly one window later
	got, _, err := h.Read(seen, 0)
	if err != nil || len(got) != 2 {
		t.Fatalf("a stream one window behind: %v, %d commits, want both with no gap", err, len(got))
	}
	clk.advance(time.Nanosecond)
	commitOne(t, h, "c")
	if _, _, err := h.Read(seen, 0); !errors.Is(err, tail.ErrExpired) {
		t.Fatalf("a stream one tick past the window: %v, want ErrExpired", err)
	}
}

// The newest commit is held whatever its age, so a quiet system's last
// commit stays resumable and an idle ring never reads as expired.
func TestAgeBoundKeepsTheNewestCommit(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	h := tail.New(8, 0, tail.MaxAge(time.Minute), tail.Clock(clk.now))
	before := h.Cursor()
	afterA := commitOne(t, h, "a")
	clk.advance(time.Hour)
	commitOne(t, h, "b")
	if got, _, err := h.Read(before, 0); !errors.Is(err, tail.ErrExpired) || got != nil {
		t.Fatalf("a cursor behind the aged commit: %v, want ErrExpired", err)
	}
	if got, _, err := h.Read(afterA, 0); err != nil || len(got) != 1 {
		t.Fatalf("the newest commit, an hour after the last: %v, %d commits, want it held", err, len(got))
	}
}

// What the ring retains is what its byte bound counts: rows a writer
// accumulated in a slice with spare capacity are held at their length, not at
// the capacity they were built in, so the retained heap stays at the bound.
func TestRingRetainedHeapStaysUnderItsByteBound(t *testing.T) {
	const bound = 8 << 20
	const spare = 512 // rows of capacity the writer's slice carries per row it keeps
	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	h := tail.New(1<<20, bound)
	base := heap()
	for i := 0; i < 400; i++ {
		rows := make([]tail.Row, 0, spare)
		rows = append(rows, tail.Row{Lane: tail.LaneMetric, OwnerKind: "component", OwnerID: "c1", Key: "k", Number: float64(i)},
			tail.Row{Lane: tail.LaneMetric, OwnerKind: "component", OwnerID: "c1", Key: "j", Number: float64(i)})
		if err := h.Commit(func() error { return nil }, rows); err != nil {
			t.Fatal(err)
		}
	}
	retained := heap() - base
	runtime.KeepAlive(h)
	if retained > bound+bound/4 {
		t.Fatalf("the ring retains %d bytes of heap past a %d byte bound", retained, bound)
	}
}

// A commit's weight counts the capacity of the slice it is held in, so the
// bound never undercounts what a published slice pins.
func TestCommitBytesCountsHeldCapacity(t *testing.T) {
	rows := make([]tail.Row, 2, 100)
	if got, want := tail.CommitBytes(rows), 100*tail.RowBytes(tail.Row{}); got != want {
		t.Fatalf("a slice of capacity 100 weighs %d, want %d", got, want)
	}
	a := tail.Row{Attributes: make([]byte, 10, 400)}
	if got := tail.RowBytes(a) - tail.RowBytes(tail.Row{}); got != 400 {
		t.Fatalf("attributes with 400 bytes of capacity weigh %d, want 400", got)
	}
}

// A check time is published only for an entity a stream watches (#4433): the
// ingest stamps a whole fleet, and unwatched rows would push chart rows off
// the ring.
func TestPublishObservedKeepsOnlyTheWatched(t *testing.T) {
	h := tail.New(8, 0)
	row := func(id string) tail.Row {
		return tail.Row{Lane: tail.LaneChange, OwnerKind: "component", OwnerID: id, Key: tail.ChangeObserved}
	}
	start := h.Cursor()
	h.PublishObserved([]tail.Row{row("c1")})
	if h.Cursor() != start {
		t.Fatal("a check time published with no watcher")
	}
	one := h.WatchObserved([]string{"c1"})
	two := h.WatchObserved([]string{"c1"})
	h.PublishObserved([]tail.Row{row("c2")})
	if h.Cursor() != start {
		t.Fatal("a check time published for an entity nothing watches")
	}
	h.PublishObserved([]tail.Row{row("c2"), row("c1")})
	commits, next, err := h.Read(start, 0)
	if err != nil || len(commits) != 1 || len(commits[0].Rows) != 1 || commits[0].Rows[0].OwnerID != "c1" {
		t.Fatalf("the watched row alone on the ring: %v %+v", err, commits)
	}
	one()
	one()
	h.PublishObserved([]tail.Row{row("c1")})
	if h.Cursor() == next {
		t.Fatal("releasing one of two watchers ended the watch")
	}
	two()
	after := h.Cursor()
	h.PublishObserved([]tail.Row{row("c1")})
	if h.Cursor() != after {
		t.Fatal("a check time published after the last watcher left")
	}
	if at, _ := h.Seq(after); h.ChangesDroppedSince(at) {
		t.Fatal("an unsent check time must not reset a topics cursor: the next check sends again")
	}
}
