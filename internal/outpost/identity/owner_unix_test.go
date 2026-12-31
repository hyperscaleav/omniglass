//go:build !windows

package identity

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestRootLeavesTheFolderToItsOwner: a simulator that runs as root shares the
// folder of an outpost that does not. What it writes there stays the outpost's.
func TestRootLeavesTheFolderToItsOwner(t *testing.T) {
	t.Parallel()
	if os.Geteuid() != 0 {
		t.Skip("only root can give a file away")
	}
	data := t.TempDir()
	const nonroot = 65532
	if err := os.Chown(data, nonroot, nonroot); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(data, "identity", "edge-1")
	id, err := Open(dir, "edge-1", "secret")
	if err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		for _, p := range []string{filepath.Dir(dir), dir, id.path} {
			st, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if o := st.Sys().(*syscall.Stat_t); o.Uid != nonroot || o.Gid != nonroot {
				t.Errorf("%s: %s belongs to %d:%d, want %d", when, p, o.Uid, o.Gid, nonroot)
			}
		}
	}
	check("made")
	if err := id.KeepWhere("tls://bus:4222", []byte("ca")); err != nil {
		t.Fatal(err)
	}
	check("written again")
}
