package lab

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// defaultStallAfter is how long the wait for the simulated components goes
// with nothing new coming up before the lab says where it is stuck. A lab that
// is only slow brings something up well inside it.
const defaultStallAfter = 2 * time.Minute

const (
	// stallLogTail is how much of an outpost's log is read for its warnings.
	stallLogTail = 300
	// warningsShown is how many different warnings an outpost's part shows,
	// the latest, and warningShown the characters each keeps.
	warningsShown = 5
	warningShown  = 600
	// warningKey is how much of a warning's message tells it from another.
	warningKey = 40
)

// sayStalled says where a lab that stopped coming up is stuck: each site not
// up, what of it is not, and what its outpost last warned of. The lab may be
// removed at its timeout, its logs with it, so this is where the cause is kept.
func (r *Runner) sayStalled(ctx context.Context, lab *Lab, after time.Duration, states []SiteState) {
	var b strings.Builder
	fmt.Fprintf(&b, "nothing new has come up for %s, still waiting. Not up:%s", after, FormatSitesNotUp(states))
	for _, s := range states {
		if s.Ready() {
			continue
		}
		logs, err := r.Engine.Logs(ctx, lab.ID(s.Outpost), stallLogTail)
		if err != nil {
			continue
		}
		if warnings := lastWarnings(logs); len(warnings) > 0 {
			fmt.Fprintf(&b, "\n  %s last warned:\n%s", s.Outpost, indent(strings.Join(warnings, "\n")))
		}
	}
	r.step("stalled", printable(b.String()))
}

// lastWarnings is the last line of each different warning or error in a log,
// oldest first, a long one cut short: a warning said on every retry reads once.
func lastWarnings(logs string) []string {
	var keys, lines []string
	for l := range strings.Lines(logs) {
		l = strings.TrimSpace(l)
		// The simulator beside an outpost writes its level inside the message.
		if !strings.Contains(l, "level=WARN") && !strings.Contains(l, "level=ERROR") &&
			!strings.Contains(l, `msg="WARN `) && !strings.Contains(l, `msg="ERROR `) {
			continue
		}
		key := cutShort(messageOf(l), warningKey)
		if i := slices.Index(keys, key); i >= 0 {
			keys, lines = slices.Delete(keys, i, i+1), slices.Delete(lines, i, i+1)
		}
		keys, lines = append(keys, key), append(lines, cutShort(l, warningShown))
	}
	return lines[max(0, len(lines)-warningsShown):]
}

// messageOf is a log line's message, up to its first quote inside.
func messageOf(line string) string {
	_, msg, _ := strings.Cut(line, "msg=")
	end := " "
	if quoted, ok := strings.CutPrefix(msg, `"`); ok {
		msg, end = quoted, `"`
	}
	msg, _, _ = strings.Cut(msg, end)
	return msg
}

// cutShort is s, or its first n characters and an ellipsis when it is longer.
func cutShort(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
