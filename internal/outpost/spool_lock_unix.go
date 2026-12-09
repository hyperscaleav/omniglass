//go:build unix

package outpost

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// folderLocks reports whether this platform holds the spool folder against a
// second outpost.
const folderLocks = true

// lockFolder takes an exclusive lock on path for as long as the process
// lives or until the returned func runs, so two outposts never share one
// spool folder and send each other's batches.
func lockFolder(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the spool folder's lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("the spool folder %s is in use by another outpost; give each outpost its own", path)
		}
		return nil, fmt.Errorf("lock the spool folder %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
