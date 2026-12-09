package outpost

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/delivery"
)

func diskBatch(id string, seq uint64, queued time.Time, data string) spooledBatch {
	return spooledBatch{id: id, seq: seq, boot: "boot-1", data: []byte(data), size: len(data),
		kinds: map[delivery.Kind]int{delivery.Metric: 2}, queued: queued}
}

func openStore(t *testing.T, dir string) (*diskStore, []spooledBatch, []string) {
	t.Helper()
	st, carried, problems, err := openDiskStore(dir)
	if err != nil {
		t.Fatalf("open the spool folder: %v", err)
	}
	t.Cleanup(st.close)
	return st, carried, problems
}

// A batch put on disk comes back after a restart with everything the spool
// needs to send it again: its id, boot, seq, items, when it was queued and its
// bytes. The spool lets go of the bytes once they are on disk (#3413).
func TestABatchOnDiskComesBackAfterARestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, carried, problems := openStore(t, dir)
	if len(carried) != 0 || len(problems) != 0 {
		t.Fatalf("a new folder carried %d batches and %v", len(carried), problems)
	}
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	a, b := diskBatch("id-a", 1, t0, "first"), diskBatch("id-b", 2, t0.Add(time.Second), "second")
	for _, x := range []*spooledBatch{&b, &a} { // put out of order: the queue order is when each was queued
		if err := st.put(x); err != nil {
			t.Fatalf("put %s: %v", x.id, err)
		}
		if x.data != nil || !x.onDisk {
			t.Fatalf("%s still holds its bytes in memory after the put", x.id)
		}
	}
	st.close()

	_, carried, problems = openStore(t, dir)
	if len(problems) != 0 {
		t.Fatalf("problems reading the folder back: %v", problems)
	}
	if len(carried) != 2 || carried[0].id != "id-a" || carried[1].id != "id-b" {
		t.Fatalf("carried %+v, want id-a then id-b", carried)
	}
	got := carried[0]
	if got.boot != "boot-1" || got.seq != 1 || got.size != 5 || !got.queued.Equal(t0) || got.kinds[delivery.Metric] != 2 || !got.carried || !got.onDisk {
		t.Fatalf("carried batch = %+v", got)
	}
	data, err := st.load(got)
	if err != nil || string(data) != "first" {
		t.Fatalf("load = %q, %v; want first", data, err)
	}
}

// A batch removed once a server has it is gone from disk, so it is not sent
// again after the next restart.
func TestARemovedBatchIsNotCarriedAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, _, _ := openStore(t, dir)
	a := diskBatch("id-a", 1, time.Now(), "first")
	if err := st.put(&a); err != nil {
		t.Fatal(err)
	}
	st.remove(a)
	st.close()
	if _, carried, _ := openStore(t, dir); len(carried) != 0 {
		t.Fatalf("carried %d batches after the remove, want none", len(carried))
	}
}

// What the outpost cannot read it says, and never drops quietly (#3413): a
// file from a newer outpost is left where it is for that outpost to send, a
// damaged one is moved aside for a person to look at, and a write cut short
// by a crash (never a queued batch) is cleared.
func TestTheSpoolSaysWhatItCannotRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, _, _ := openStore(t, dir)
	a := diskBatch("id-a", 1, time.Now(), "good")
	if err := st.put(&a); err != nil {
		t.Fatal(err)
	}
	st.close()
	newer := filepath.Join(dir, "00000000000000000001-id-new.batch")
	damaged := filepath.Join(dir, "00000000000000000002-id-bad.batch")
	partial := filepath.Join(dir, ".tmp-id-cut")
	for path, body := range map[string]string{
		newer:   "omniglass-spool 9\n{}\nxyz",
		damaged: "omniglass-spool 1\n{\"id\":\"id-bad\",\"size\":10}\nshort",
		partial: "omniglass-spool 1\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	_, carried, problems := openStore(t, dir)
	if len(carried) != 1 || carried[0].id != "id-a" {
		t.Fatalf("carried %+v, want only id-a", carried)
	}
	said := strings.Join(problems, "\n")
	for _, want := range []string{"id-new.batch", "format 9", "id-bad.batch", "cut short", "unreadable"} {
		if !strings.Contains(said, want) {
			t.Errorf("problems do not say %q:\n%s", want, said)
		}
	}
	if _, err := os.Stat(newer); err != nil {
		t.Errorf("the newer outpost's file was moved or removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "unreadable", filepath.Base(damaged))); err != nil {
		t.Errorf("the damaged file was not moved aside: %v", err)
	}
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Errorf("the cut-short write is still there: %v", err)
	}
}

// Two outposts on one folder would send each other's batches, so the second
// is refused the folder.
func TestASpoolFolderServesOneOutpostAtATime(t *testing.T) {
	t.Parallel()
	if !folderLocks {
		t.Skip("this platform takes no folder lock")
	}
	dir := t.TempDir()
	openStore(t, dir)
	if _, _, _, err := openDiskStore(dir); err == nil || !strings.Contains(err.Error(), "another outpost") {
		t.Fatalf("a second open = %v, want it refused as in use by another outpost", err)
	}
}

// The bytes on disk are the bytes the batch was minted with, so a batch sent
// again after a restart is the same batch to the server's receipt.
func TestABatchIsLoadedByteForByte(t *testing.T) {
	t.Parallel()
	st, _, _ := openStore(t, t.TempDir())
	data := []byte{0, 1, 2, '\n', 255, 10, 13}
	b := spooledBatch{id: "id-bin", seq: 7, boot: "b", data: append([]byte(nil), data...), size: len(data), queued: time.Now()}
	if err := st.put(&b); err != nil {
		t.Fatal(err)
	}
	got, err := st.load(b)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("load = %v, %v; want %v", got, err, data)
	}
}
