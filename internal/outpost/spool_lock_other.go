//go:build !unix

package outpost

// folderLocks reports whether this platform holds the spool folder against a
// second outpost. This one does not: run one outpost per folder.
const folderLocks = false

// lockFolder takes no lock here.
func lockFolder(string) (func(), error) { return func() {}, nil }
