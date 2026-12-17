//go:build labintegration

package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// A component is power cycled through what feeds it (#3634). On the corporate
// lab, a conference system's display is fed by its rack's PDU, outlet 1, and its
// camera by its switch's port ge2. The lab seeds the display's power relationship, and the test
// makes the camera's by SQL if it is not there. The cycle is asked of the display or the
// camera, and the PDU or switch, a simulated component on a real daemon, sends it, cuts
// the outlet or port and brings it back. The command stays on the component
// and settles when the PDU or switch reads the outlet or port off and then on.

// conferenceSystem is the first conference system of the headquarters that holds
// every component the cycle needs, by the world's own naming.
func conferenceSystem(t *testing.T, systems int, slots ...string) (system string, name map[string]string) {
	t.Helper()
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, systems)
	if err != nil {
		t.Fatal(err)
	}
	w, err := scenario.SiteWorld(m, cat, plan, "hq")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range w.Sites {
		for _, r := range s.Rooms {
			if r.Standard != "divisible-conference" {
				continue
			}
			found := map[string]string{}
			for _, d := range r.Components {
				for _, slot := range slots {
					if found[slot] == "" && strings.HasPrefix(d.Name, r.System+"-"+slot+"-") {
						found[slot] = d.Name
					}
				}
			}
			if len(found) == len(slots) {
				return r.System, found
			}
		}
	}
	t.Fatalf("the headquarters holds no conference system with %v", slots)
	return "", nil
}

func cycleOverTheLab(t *testing.T, name, upstreamSlot, downstreamSlot, instance, commandType, stateKey string) {
	ctx := context.Background()
	const systems = 20
	_, names := conferenceSystem(t, systems, upstreamSlot, downstreamSlot)
	upstream, downstream := names[upstreamSlot], names[downstreamSlot]
	base, client := startCorporateLabWith(t, name, systems)
	api := base + "/api/v1"
	project := fmt.Sprintf("omniglass-%s-it-%d", name, os.Getpid())
	psql := func(query string) string {
		t.Helper()
		out, err := exec.Command("docker", "exec", project+"-db-1", "psql", "-U", "omniglass", "-d", "omniglass", "-tAc", query).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", query, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// The upstream lists the outlet or port in a complete read of its table.
	waitUntil(t, 8*time.Minute, upstream+" lists "+instance, func() bool {
		return psql(fmt.Sprintf(`select count(*) from table_instance ti join endpoint e on e.id = ti.endpoint_id join component c on c.id = e.component
			where c.name = '%s' and ti.instance = '%s' and ti.ended_at is null and ti.missing_since is null`, upstream, instance)) != "0"
	})
	// The lab feeds several components from outlet 1, and cutting an outlet
	// cuts them all, so the cycle is refused. The test ends the others, as the
	// refusal says to do, and keeps the one it cycles.
	psql(fmt.Sprintf(`update power_relationship r set ended_at = now() from component u, component d
		where u.name = '%s' and d.name = '%s' and r.upstream_component_id = u.id and r.upstream_instance = '%s'
		  and r.downstream_component_id <> d.id and r.ended_at is null`, upstream, downstream, instance))
	psql(fmt.Sprintf(`insert into power_relationship (upstream_component_id, upstream_instance, downstream_component_id, by)
		select u.id, '%s', d.id, 'hand' from component u, component d where u.name = '%s' and d.name = '%s'
		on conflict do nothing`, instance, upstream, downstream))

	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, api+"/components/"+url.PathEscape(downstream)+"/commands:issue?wait=true&wait_timeout=100",
		strings.NewReader(fmt.Sprintf(`{"command_type":%q}`, commandType)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		t.Fatalf("issuing %s on %s: %s %s", commandType, downstream, resp.Status, b)
	}
	var cmd struct {
		ID        int    `json:"id"`
		Component string `json:"component"`
		Status    string `json:"status"`
		Reason    string `json:"reason"`
		Via       *struct {
			Component        string `json:"component"`
			RelationshipType string `json:"relationship_type"`
		} `json:"via"`
	}
	if err := json.Unmarshal(b, &cmd); err != nil {
		t.Fatalf("reading the command answer %s: %v", b, err)
	}
	if cmd.Via == nil || cmd.Via.Component != upstream || cmd.Via.RelationshipType != "power" || cmd.Component != downstream {
		t.Fatalf("the cycle = %s, want it on %s, sent through %s by power", b, downstream, upstream)
	}
	waitUntil(t, 2*time.Minute, "the cycle of "+downstream+" to settle", func() bool {
		if err := getJSON(ctx, client, api+"/components/"+url.PathEscape(downstream)+"/commands/"+fmt.Sprint(cmd.ID), &cmd); err != nil {
			return false
		}
		return cmd.Status == "settled" || cmd.Status == "failed" || cmd.Status == "timed-out"
	})
	if cmd.Status != "settled" {
		t.Fatalf("the cycle of %s ended %q: %s", downstream, cmd.Status, cmd.Reason)
	}
	// The want and the outcome are the outlet's or the port's; the timeline is the component's.
	if got := psql(fmt.Sprintf(`select count(*) from property p join command c on c.id = p.command_id join component u on u.id = p.component_id
		where c.id = %d and u.name = '%s' and p.instance = '%s' and p.provenance = 'intended'`, cmd.ID, upstream, instance)); got != "1" {
		t.Errorf("%s holds %s intended rows of the cycle at %s %s, want 1", upstream, got, stateKey, instance)
	}
	if got := psql(fmt.Sprintf(`select count(*) from event e join component c on c.id = e.component_id where e.source = 'command' and c.name = '%s'`, downstream)); got == "0" || got == "1" {
		t.Errorf("%s's timeline holds %s command events, want its issue and its settle", downstream, got)
	}
	if got := psql(fmt.Sprintf(`select count(*) from event e join component c on c.id = e.component_id where e.source = 'command' and c.name = '%s'`, upstream)); got != "0" {
		t.Errorf("%s's timeline holds %s command events, want none", upstream, got)
	}
	if got := psql(fmt.Sprintf(`select count(*) from command_hold h join component c on c.id = h.component_id where h.command_id = %d and c.name = '%s'`, cmd.ID, downstream)); got != "1" {
		t.Errorf("%s is held %s times for the cycle, want once", downstream, got)
	}
}

// The display is fed by the rack's PDU, outlet 1.
func TestIntegrationCorporatePDUCyclesADisplay(t *testing.T) {
	cycleOverTheLab(t, "pdupower", "power", "main-display", "1", "power-cycle", "outlet-state")
}

// The camera is fed by the rack switch's port ge2.
func TestIntegrationCorporateSwitchCyclesACamera(t *testing.T) {
	cycleOverTheLab(t, "poepower", "network-switch", "camera", "ge2", "poe-cycle", "poe-state")
}
