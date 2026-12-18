//go:build labintegration

package lab

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// An outlet that powers a component reads off (#3634): on the corporate lab, a
// conference system's display is fed by its rack's PDU, outlet 1. The outlet is
// switched off on the PDU, a simulated component on a real daemon, and the
// display goes dark with it. The PDU raises one alarm about outlet 1, the root of
// the display's own alarm, and both clear once the outlet is on again.
func TestIntegrationCorporateOutletOffAlarmsOnThePDU(t *testing.T) {
	ctx := context.Background()
	const systems = 20
	_, names := conferenceSystem(t, systems, "power", "main-display")
	pdu, display := names["power"], names["main-display"]
	base, client := startCorporateLabWith(t, "outletoff", systems)
	api := base + "/api/v1"
	project := fmt.Sprintf("omniglass-%s-it-%d", "outletoff", os.Getpid())
	psql := func(query string) string {
		t.Helper()
		out, err := exec.Command("docker", "exec", project+"-db-1", "psql", "-U", "omniglass", "-d", "omniglass", "-tAc", query).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", query, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	post := func(path, body string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, api+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 300 {
			t.Fatalf("POST %s: %s %s", path, resp.Status, b)
		}
	}

	waitUntil(t, 8*time.Minute, pdu+" lists outlet 1", func() bool {
		return psql(fmt.Sprintf(`select count(*) from table_instance ti join endpoint e on e.id = ti.endpoint_id join component c on c.id = e.component
			where c.name = '%s' and ti.instance = '1' and ti.ended_at is null and ti.missing_since is null`, pdu)) != "0"
	})
	// The lab relates the display to its outlet; one made by hand stands in if it did not.
	if psql(fmt.Sprintf(`select count(*) from power_relationship r join component u on u.id = r.upstream_component_id
		join component d on d.id = r.downstream_component_id where u.name = '%s' and d.name = '%s' and r.upstream_instance = '1' and r.ended_at is null`, pdu, display)) == "0" {
		post("/relationships", fmt.Sprintf(`{"type": "power", "upstream": %q, "upstream_instance": "1", "downstream_kind": "component", "downstream": %q}`, pdu, display))
	}
	// Switching an outlet off by hand holds its alarm for the command type's
	// hold, five minutes as shipped: shortened here so the test does not wait it out.
	// set-outlet is official and so read-only over the API, and no setting holds it,
	// so the test writes the row.
	psql(`update command_type set hold_seconds = 20 where name = 'set-outlet'`)
	post("/components/"+url.PathEscape(pdu)+"/commands:issue", `{"command_type": "set-outlet", "params": {"outlet": 1, "state": "off"}}`)

	type root struct {
		ID string `json:"id"`
	}
	type alarm struct {
		ID        string `json:"id"`
		Component string `json:"component"`
		Rule      string `json:"raised_by_rule"`
		Instance  string `json:"instance"`
		Root      *root  `json:"root_alarm"`
	}
	open := func() (outlet *alarm, onDisplay []alarm) {
		var l struct {
			Alarms []alarm `json:"alarms"`
		}
		if err := getJSON(ctx, client, api+"/alarms", &l); err != nil {
			return nil, nil
		}
		for i, a := range l.Alarms {
			switch {
			case a.Component == pdu && a.Rule == "outlet-power-off" && a.Instance == "1":
				outlet = &l.Alarms[i]
			case a.Component == display:
				onDisplay = append(onDisplay, a)
			}
		}
		return outlet, onDisplay
	}
	var outlet *alarm
	var onDisplay []alarm
	waitUntil(t, 5*time.Minute, "an alarm on outlet 1 of "+pdu+" and one on "+display, func() bool {
		outlet, onDisplay = open()
		return outlet != nil && len(onDisplay) > 0
	})
	if outlet.Root != nil {
		t.Errorf("the outlet's alarm is caused by %s, want it the root", outlet.Root.ID)
	}
	for _, a := range onDisplay {
		if a.Root == nil || a.Root.ID != outlet.ID {
			t.Errorf("%s's alarm from %s has root %v, want the outlet's alarm %s", display, a.Rule, a.Root, outlet.ID)
		}
	}

	post("/components/"+url.PathEscape(pdu)+"/commands:issue", `{"command_type": "set-outlet", "params": {"outlet": 1, "state": "on"}}`)
	waitUntil(t, 5*time.Minute, "the alarms of outlet 1 and "+display+" to clear", func() bool {
		outlet, onDisplay = open()
		return outlet == nil && len(onDisplay) == 0
	})
}
