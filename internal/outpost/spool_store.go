package outpost

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/delivery"
)

// The spool's batches on disk (#3413). An outpost keeps every batch it mints
// in a folder of its own, one file a batch, until a server has it, so what it
// could not send survives a restart and an upgrade. A batch is written in full
// before it joins the queue (a temporary file, synced, then renamed into
// place), so a file with a batch's name is always a whole batch. The queue
// keeps what it needs to send a batch and reads the bytes back when it does,
// so the memory a long hold takes stays small.
//
// The file is a header line naming the format, a line of JSON with the
// batch's place in the queue, then the batch's bytes as they were minted:
//
//	omniglass-spool 1
//	{"id":"...","boot":"...","seq":7,"queued":"...","kinds":{"metric":3},"size":1234}
//	<the batch's bytes>
//
// A newer outpost may write a newer format. One that cannot read a file says
// which and why, and leaves it for an outpost that can; a damaged file is moved
// to unreadable/ for a person to look at. Nothing is dropped quietly.

// spoolFormat is the file format this outpost writes and reads.
const spoolFormat = 1

// spoolMagic opens every spool file, followed by the format.
const spoolMagic = "omniglass-spool "

// spoolSuffix names a whole batch's file; tmpPrefix a write not yet finished.
const (
	spoolSuffix = ".batch"
	tmpPrefix   = ".tmp-"
	lockName    = "lock"
	asideDir    = "unreadable"
)

// batchStore keeps the spool's batches. The memory spool has none: its
// batches live in the queue.
type batchStore interface {
	// put keeps b durably and lets go of its bytes; on an error b is
	// unchanged and stays in memory.
	put(b *spooledBatch) error
	// load reads a batch's bytes back.
	load(b spooledBatch) ([]byte, error)
	// remove forgets a batch a server has, or the spool dropped.
	remove(b spooledBatch)
	// setAsideBatch moves a batch whose file could not be read back out of
	// the way, so a later start does not read it again.
	setAsideBatch(b spooledBatch, why error) string
	// close lets the folder go.
	close()
}

// diskStore is a batchStore over one folder, held by one outpost at a time.
type diskStore struct {
	dir    string
	unlock func()
}

// batchMeta is a batch's place in the queue, as its file keeps it.
type batchMeta struct {
	ID     string                `json:"id"`
	Boot   string                `json:"boot"`
	Seq    uint64                `json:"seq"`
	Queued time.Time             `json:"queued"`
	Kinds  map[delivery.Kind]int `json:"kinds,omitempty"`
	Size   int                   `json:"size"`
}

// openDiskStore takes the folder dir for this outpost, creating it, and reads
// back the batches an earlier run left in it, in the order they were queued.
// problems says, one line each, what it could not read and what it did about
// it. It fails when the folder cannot be made or written, or another outpost
// holds it.
func openDiskStore(dir string) (*diskStore, []spooledBatch, []string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, nil, fmt.Errorf("make the spool folder %s: %w", dir, err)
	}
	unlock, err := lockFolder(filepath.Join(dir, lockName))
	if err != nil {
		return nil, nil, nil, err
	}
	probe := filepath.Join(dir, tmpPrefix+"probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		unlock()
		return nil, nil, nil, fmt.Errorf("write to the spool folder %s: %w", dir, err)
	}
	_ = os.Remove(probe)
	st := &diskStore{dir: dir, unlock: unlock}
	carried, problems := st.readBack()
	return st, carried, problems, nil
}

// readBack reads every batch file in the folder, clearing writes a crash cut
// short and setting aside what it cannot read.
func (s *diskStore) readBack() ([]spooledBatch, []string) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, []string{fmt.Sprintf("could not list the spool folder %s: %v", s.dir, err)}
	}
	var carried []spooledBatch
	var problems []string
	for _, e := range entries {
		name := e.Name()
		switch {
		case e.IsDir() || name == lockName:
		case strings.HasPrefix(name, tmpPrefix):
			// A write a crash cut short: its batch never joined the queue,
			// so the spool that minted it still held it in memory, and lost it
			// with the crash.
			if err := os.Remove(filepath.Join(s.dir, name)); err == nil {
				problems = append(problems, fmt.Sprintf("%s: a write cut short by a crash, cleared (it was never a queued batch)", name))
			}
		case strings.HasSuffix(name, spoolSuffix):
			b, keep, err := s.readMeta(name)
			switch {
			case err == nil:
				carried = append(carried, b)
			case keep:
				problems = append(problems, fmt.Sprintf("%s: %v; left in place for an outpost that can read it", name, err))
			default:
				problems = append(problems, s.setAside(name, err))
			}
		}
	}
	sort.SliceStable(carried, func(i, j int) bool {
		if !carried[i].queued.Equal(carried[j].queued) {
			return carried[i].queued.Before(carried[j].queued)
		}
		return carried[i].seq < carried[j].seq
	})
	return carried, problems
}

// setAside moves a file the outpost cannot read to unreadable/, so it stops
// coming up at every start and stays for a person to look at.
func (s *diskStore) setAside(name string, why error) string {
	aside := filepath.Join(s.dir, asideDir)
	if err := os.MkdirAll(aside, 0o700); err == nil {
		if err := os.Rename(filepath.Join(s.dir, name), filepath.Join(aside, name)); err == nil {
			return fmt.Sprintf("%s: %v; moved to %s", name, why, asideDir)
		}
	}
	return fmt.Sprintf("%s: %v; could not move it to %s, left in place", name, why, asideDir)
}

func (s *diskStore) setAsideBatch(b spooledBatch, why error) string {
	return s.setAside(filepath.Base(s.path(b)), why)
}

// readMeta reads a batch file's header and checks its size, not its bytes.
// keep is true for a file a newer outpost wrote, which this one must leave be.
func (s *diskStore) readMeta(name string) (b spooledBatch, keep bool, err error) {
	f, err := os.Open(filepath.Join(s.dir, name))
	if err != nil {
		return b, false, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	m, keep, err := readHeader(r)
	if err != nil {
		return b, keep, err
	}
	n, err := io.Copy(io.Discard, r)
	if err != nil {
		return b, false, err
	}
	if int(n) != m.Size {
		return b, false, fmt.Errorf("unreadable: cut short, %d of its %d bytes", n, m.Size)
	}
	return spooledBatch{id: m.ID, boot: m.Boot, seq: m.Seq, queued: m.Queued, kinds: m.Kinds, size: m.Size,
		onDisk: true, carried: true}, false, nil
}

// readHeader reads the format line and the batch's place in the queue.
func readHeader(r *bufio.Reader) (m batchMeta, keep bool, err error) {
	line, err := r.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, spoolMagic) {
		return m, false, errors.New("unreadable: not a spool file")
	}
	format, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, spoolMagic)))
	if err != nil {
		return m, false, errors.New("unreadable: no format on its first line")
	}
	if format != spoolFormat {
		return m, true, fmt.Errorf("written in spool format %d, and this outpost reads format %d", format, spoolFormat)
	}
	meta, err := r.ReadBytes('\n')
	if err != nil {
		return m, false, errors.New("unreadable: its header is cut short")
	}
	if err := json.Unmarshal(meta, &m); err != nil || m.ID == "" {
		return m, false, errors.New("unreadable: its header is damaged")
	}
	return m, false, nil
}

// path is the file a batch is kept in. Its name sorts in queue order.
func (s *diskStore) path(b spooledBatch) string {
	return filepath.Join(s.dir, fmt.Sprintf("%020d-%s%s", b.queued.UnixNano(), b.id, spoolSuffix))
}

func (s *diskStore) put(b *spooledBatch) error {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "%s%d\n", spoolMagic, spoolFormat)
	meta, err := json.Marshal(batchMeta{ID: b.id, Boot: b.boot, Seq: b.seq, Queued: b.queued, Kinds: b.kinds, Size: len(b.data)})
	if err != nil {
		return err
	}
	buf.Write(meta)
	buf.WriteByte('\n')
	buf.Write(b.data)
	if err := writeSynced(s.dir, tmpPrefix+b.id, s.path(*b), buf.Bytes()); err != nil {
		return err
	}
	b.size, b.data, b.onDisk = len(b.data), nil, true
	return nil
}

// writeSynced writes data to a temporary file in dir, syncs it, renames it to
// path and syncs the folder, so path is either absent or whole.
func writeSynced(dir, tmpName, path string, data []byte) error {
	tmp := filepath.Join(dir, tmpName)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func (s *diskStore) load(b spooledBatch) ([]byte, error) {
	f, err := os.Open(s.path(b))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	m, _, err := readHeader(r)
	if err != nil {
		return nil, err
	}
	if m.ID != b.id {
		return nil, fmt.Errorf("the file holds batch %s, not %s", m.ID, b.id)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if len(data) != m.Size {
		return nil, fmt.Errorf("cut short, %d of its %d bytes", len(data), m.Size)
	}
	return data, nil
}

func (s *diskStore) remove(b spooledBatch) {
	if err := os.Remove(s.path(b)); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("could not remove a sent batch from the spool folder; the next start sends it again, and the server keeps it once",
			"facility", "delivery", "batch", b.id, "error", err.Error())
	}
}

func (s *diskStore) close() {
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
}
