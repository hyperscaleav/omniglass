package labfootprint

import (
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/lab"
)

// labEnviron is this process's environment as a measured lab gets it: without
// the owner's password (#4375), since a measurement signs in with the
// well-known login.
func labEnviron(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(e string) bool { return strings.HasPrefix(e, lab.OwnerPasswordEnv+"=") })
}
