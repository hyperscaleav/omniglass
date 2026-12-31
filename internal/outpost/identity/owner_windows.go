package identity

import "os"

// ownAs does nothing: a file takes its folder's access rules on Windows.
func ownAs(string, string) error { return nil }

func makeFolder(dir string) error { return os.MkdirAll(dir, 0o700) }
