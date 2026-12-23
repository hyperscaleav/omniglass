package embeddedpg

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A clean clone has no Postgres to embed, and says so rather than fail oddly.
func TestABuildWithoutPostgresSaysSo(t *testing.T) {
	if Bundled() {
		t.Skip("this build carries Postgres")
	}
	if _, err := unpackBundle(t.TempDir()); !errors.Is(err, ErrNotBundled) {
		t.Fatalf("unpack = %v, want ErrNotBundled", err)
	}
	if _, err := Open(t.Context(), Options{Dir: t.TempDir()}); !errors.Is(err, ErrNotBundled) {
		t.Fatalf("open = %v, want ErrNotBundled", err)
	}
}

func TestTheBundledPostgresUnpacksAndRuns(t *testing.T) {
	if !Bundled() {
		t.Skip("run go generate ./internal/embeddedpg first")
	}
	dir := t.TempDir()
	// What a start cut short leaves is replaced, not trusted.
	partial := filepath.Join(dir, "server", PostgresVersion+".partial", "bin")
	if err := os.MkdirAll(partial, 0o700); err != nil {
		t.Fatal(err)
	}
	bin, err := unpackBundle(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"postgres", "initdb", "pg_ctl"} {
		out, err := exec.Command(filepath.Join(bin, name+exeSuffix), "--version").CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	if _, err := os.Stat(filepath.Dir(partial)); !os.IsNotExist(err) {
		t.Error("the half-unpacked folder is still there")
	}
}
