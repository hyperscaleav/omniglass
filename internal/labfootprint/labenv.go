package labfootprint

import (
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/lab"
)

// labEnviron is this process's environment as a measured lab gets it: without
// the owner's password (#4375), since a measurement signs in with the
// well-known login, and on UTC (#4301), the clock the baselines' office hours
// were measured on. The zone is a variable, not a flag, so an older binary under
// measurement still starts.
func labEnviron(environ []string) []string {
	kept := slices.DeleteFunc(slices.Clone(environ), func(e string) bool {
		return strings.HasPrefix(e, lab.OwnerPasswordEnv+"=") || strings.HasPrefix(e, lab.TimeZoneEnv+"=")
	})
	return append(kept, lab.TimeZoneEnv+"=UTC")
}
