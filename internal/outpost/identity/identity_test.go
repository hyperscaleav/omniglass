package identity

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Two processes that start on one folder at once (an outpost and the simulator
// beside it) end with one key, so the token both hold works for both.
func TestProcessesOnOneFolderShareAKey(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "identity", "edge-1")
	const n = 8
	got := make([]*Identity, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := Open(dir, "edge-1", "secret")
			if err != nil {
				t.Error(err)
				return
			}
			got[i] = id
		}()
	}
	wg.Wait()
	for i := range got {
		if got[i] == nil || !got[i].key.Equal(got[0].key) {
			t.Fatalf("process %d has another key", i)
		}
	}
	other, err := Open(dir, "edge-1", "a new token")
	if err != nil {
		t.Fatal(err)
	}
	if other.key.Equal(got[0].key) {
		t.Error("a new token kept the old key")
	}
}

func TestTheKeyIsKeptPrivate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not Windows' way")
	}
	dir := filepath.Join(t.TempDir(), "identity")
	id, err := Open(dir, "edge-1", "the-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := id.KeepWhere("tls://bus:4222", []byte("ca")); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, id.path: 0o600} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s is %o, want %o", path, st.Mode().Perm(), want)
		}
	}
	b, err := os.ReadFile(id.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "the-secret") {
		t.Error("the folder keeps the token's secret")
	}
}

// A crash can leave a file cut short. It is replaced: nothing was enrolled with
// a key that was never kept.
func TestAFileCutShortIsReplaced(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	id, err := Open(dir, "edge-1", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(id.path, []byte(`{"key":"-----BEG`), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	again, err := Open(dir, "edge-1", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < halfWritten {
		t.Error("it did not wait for a writer to finish")
	}
	if again.key.Equal(id.key) {
		t.Error("the key came from nowhere")
	}
	if _, err := load(again.path); err != nil {
		t.Errorf("the file is still unreadable: %v", err)
	}
}

func TestAFolderWithNoCertificateSaysToUseTheToken(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, d := range []string{filepath.Join(dir, "missing"), dir} {
		if _, err := Kept(d, "edge-1"); !errors.Is(err, ErrNone) || !strings.Contains(err.Error(), "enrollment token") {
			t.Errorf("%s: %v, want ErrNone that says what to do", d, err)
		}
	}
	// A key that never enrolled is not a way in either.
	if _, err := Open(dir, "edge-1", "secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := Kept(dir, "edge-1"); !errors.Is(err, ErrNone) {
		t.Errorf("a key with no certificate: %v, want ErrNone", err)
	}
}

// Two outposts on one machine can be given one folder. Each keeps its own.
func TestTwoOutpostsInOneFolderKeepTheirOwn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a, err := Open(dir, "edge-1", "secret-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(dir, "edge-1-b", "secret-b")
	if err != nil {
		t.Fatal(err)
	}
	a.Forget()
	b.Forget()
	for name, id := range map[string]*Identity{"edge-1": a, "edge-1-b": b} {
		if again, err := load(id.path); err != nil || !again.key.Equal(id.key) {
			t.Errorf("%s lost its key: %v", name, err)
		}
	}
}

// A file that cannot be read for a reason of the disk's own is not a damaged
// one: the key in it is the only one the server knows.
func TestAFileThatCannotBeReadIsLeftAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	id, err := Open(dir, "edge-1", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(id.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(id.path, 0o700); err != nil { // reading it fails, and not as missing
		t.Fatal(err)
	}
	if _, err := Open(dir, "edge-1", "secret"); err == nil {
		t.Error("an unreadable identity was replaced")
	}
	if _, err := os.Stat(id.path); err != nil {
		t.Errorf("it was removed: %v", err)
	}
}
