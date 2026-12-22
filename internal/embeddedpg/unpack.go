package embeddedpg

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"

	"github.com/xi2/xz"
	"golang.org/x/sync/errgroup"
)

// ErrNotBundled is what a start with no database configured gets from a binary
// that carries no Postgres: the container image, a platform with no upstream
// build, or a build made without fetching it.
var ErrNotBundled = errors.New("no database is set, and this build of omniglass does not bring its own Postgres. " +
	"Set OMNIGLASS_DSN to a PostgreSQL database you run, or use a release binary " +
	"(from source: go generate ./internal/embeddedpg, then build again)")

// Bundled reports whether this binary carries a Postgres.
func Bundled() bool {
	f, err := openBundle()
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func openBundle() (fs.File, error) {
	f, err := bundleFS.Open(path.Join("bundle", runtime.GOOS+"_"+runtime.GOARCH, BundleName(PostgresVersion)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotBundled
	}
	return f, err
}

// unpackBundle puts the bundled Postgres under dir/server/<version>, once, and
// returns its bin folder.
func unpackBundle(dir string) (string, error) {
	home := filepath.Join(dir, "server", PostgresVersion)
	bin := filepath.Join(home, "bin")
	if _, err := os.Stat(home); err == nil {
		return bin, nil
	}
	f, err := openBundle()
	if err != nil {
		return "", err
	}
	defer f.Close()
	// Unpacked beside its final name and renamed, so a start cut short never
	// leaves half a Postgres that looks whole.
	tmp := home + ".partial"
	if err := os.RemoveAll(tmp); err != nil {
		return "", fmt.Errorf("unpack postgres: %w", err)
	}
	if err := unpack(f, tmp); err != nil {
		return "", fmt.Errorf("unpack postgres: %w", err)
	}
	if err := os.Rename(tmp, home); err != nil {
		return "", fmt.Errorf("unpack postgres: %w", err)
	}
	return bin, nil
}

// unpack writes the tar.xz archive r into dir. It goes through os.Root, which
// refuses an entry that would land outside dir.
func unpack(r io.Reader, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	x, err := xz.NewReader(r, 0)
	if err != nil {
		return err
	}
	// Each file is on disk for good before this returns, so a power cut after
	// the rename cannot leave empty programs under a folder that says they are
	// all there. Many at once, since a disk settles a batch in one write.
	var syncs errgroup.Group
	syncs.SetLimit(64)
	err = unpackEntries(tar.NewReader(x), root, &syncs)
	return errors.Join(err, syncs.Wait())
}

func unpackEntries(tr *tar.Reader, root *os.Root, syncs *errgroup.Group) error {
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(filepath.FromSlash(h.Name))
		if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o700)
		case tar.TypeSymlink:
			err = root.Symlink(h.Linkname, name)
		case tar.TypeReg:
			err = unpackFile(root, name, h.FileInfo().Mode().Perm()&0o700|0o600, tr, syncs)
		default:
			err = fmt.Errorf("unexpected entry type %q", h.Typeflag)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
	}
}

func unpackFile(root *os.Root, name string, mode fs.FileMode, r io.Reader, syncs *errgroup.Group) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	syncs.Go(func() error { return errors.Join(f.Sync(), f.Close()) })
	return err
}
