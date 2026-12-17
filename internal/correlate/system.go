package correlate

import (
	"slices"
	"strings"
	"time"
)

// MemberRoot is one failing member's root, as a system alarm on its slot
// reads it (#3656): the root the member's earliest open outage-level alarm
// stands under, or that alarm itself when it is a root. Outside is whether
// the root is outside the system: not on the system, a member of it, a
// system inside it at any depth, or a member of one of those.
type MemberRoot struct {
	ID      string
	Since   time.Time
	Outside bool
}

// ChooseSystem is the root a system alarm is a consequence of, and whether
// it has one, by the one precedence: its failing members' roots first (as a
// relationship root comes first for a component's alarm), then the open
// alarms of the rules that explain its rule (Choose). The alarm is a
// consequence of an outside root only when every failing member's root is
// outside: then it names the earliest of them. Otherwise it names the
// earliest root inside, so one member dead on its own keeps the trouble the
// system's own, whichever failed first. Pure.
func ChooseSystem(members []MemberRoot, explaining []Alarm) (string, bool) {
	if len(members) > 0 {
		inside := slices.DeleteFunc(slices.Clone(members), func(m MemberRoot) bool { return m.Outside })
		if len(inside) == 0 {
			inside = members
		}
		return slices.MinFunc(inside, func(a, b MemberRoot) int {
			if c := a.Since.Compare(b.Since); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		}).ID, true
	}
	return Choose(nil, explaining)
}
