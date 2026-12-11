package labfootprint

import (
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/closedloop"
)

// pollTargetsQuery lists every enabled poll task's endpoint with a component,
// by the outpost that holds it: the outpost's name, the component, the endpoint's
// transport, and the task's schedule. A driver poll's schedule is its baked
// function's every ("0s" when it declares none, so it runs each tick); any
// other spec is a reachability probe (empty), run at the outpost's probe
// interval. The driver test is driver.IsBaked's, and the join the outpost's
// worklist read.
const pollTargetsQuery = `select n.name, i.component, i.transport,
		case when coalesce(t.spec->>'driver', '') <> '' then coalesce(t.spec->'schedule'->>'every', '0s') else '' end
	from task t
	join endpoint i on i.id = t.endpoint_id
	join endpoint_placement pl on pl.endpoint_id = i.id
	join outpost n on n.user_id = pl.outpost_id
	where t.enabled and t.mode = 'poll' and i.component is not null
	order by 1, 2, 3`

// parsePollTargets reads pollTargetsQuery's rows into each outpost's targets,
// each at the interval its outpost actually runs it. An outpost with no cadence
// (not one of the lab's outpost containers) keeps the outpost's defaults.
func parsePollTargets(out string, cadence map[string]closedloop.OutpostCadence) (map[string][]closedloop.PollTarget, error) {
	targets := map[string][]closedloop.PollTarget{}
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		f := strings.Split(line, "|")
		if len(f) != 4 || f[0] == "" || f[1] == "" {
			return nil, fmt.Errorf("poll targets: want outpost|component|transport|every, got %q", line)
		}
		c, ok := cadence[f[0]]
		if !ok {
			c = ParseOutpostCadence(nil)
		}
		targets[f[0]] = append(targets[f[0]], closedloop.PollTarget{ComponentID: f[1], Transport: f[2], Interval: c.Interval(f[3])})
	}
	return targets, nil
}
