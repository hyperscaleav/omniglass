//go:build !windows

package identity

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// ownAs gives path the owner that like has. A simulator that runs as root beside
// an outpost that does not shares its folder, and must not leave files there the
// outpost cannot read. Only root can give a file away, so anyone else keeps it.
func ownAs(path, like string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	st, err := os.Stat(like)
	if err != nil {
		return err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return os.Chown(path, int(owner.Uid), int(owner.Gid))
}

// makeFolder makes dir and what is missing above it, each owned as the folder
// that was there is.
func makeFolder(dir string) error {
	if st, err := os.Stat(dir); err == nil && !st.IsDir() {
		return &fs.PathError{Op: "mkdir", Path: dir, Err: syscall.ENOTDIR}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(dir)
	if err := makeFolder(parent); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); errors.Is(err, fs.ErrExist) {
		return nil
	} else if err != nil {
		return err
	}
	return ownAs(dir, parent)
}
