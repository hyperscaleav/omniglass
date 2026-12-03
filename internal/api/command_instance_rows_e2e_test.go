package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A command's instance param is checked against the rows its target's table
// read holds, not a fixed range (the architect's ruling of 2026-11-30 on
// #2910): set-outlet's schema bounded its outlet to 1..4, so a larger PDU
// refused outlet 5. The instance must name a row the table holds, live or
// missing; an unknown or ended row is a 422 naming the rows; before any
// complete read the rows are unknown, so nothing is refused.

// outletCommand gives the fixture a set-outlet-shaped command type: the
// outlet an integer from 1, its instance; the state its value, on
// outlet-state.
func (f *tableFixture) outletCommand(t *testing.T) {
	t.Helper()
	if _, err := f.gw.CreateCommandType(f.ctx, "", storage.CommandTypeSpec{
		Name: "switch-outlet",
		ParamsSchema: []byte(`{"type": "object", "required": ["outlet", "state"], "properties": {
			"outlet": {"type": "integer", "minimum": 1}, "state": {"type": "string", "enum": ["on", "off"]}}}`),
		InstanceParam: "outlet", ValueParam: "state", TargetPropertyType: "outlet-state", SettleWindowSeconds: 60,
	}); err != nil {
		t.Fatalf("create switch-outlet: %v", err)
	}
}

// issueOutlet issues switch-outlet on outlet n as the owner, wanting status.
func (f *tableFixture) issueOutlet(t *testing.T, n, want int) string {
	t.Helper()
	return string(f.c.do(f.owner, http.MethodPost, "/components/"+f.comp+"/commands:issue", map[string]any{
		"command_type": "switch-outlet", "params": map[string]any{"outlet": n, "state": "off"},
	}, want))
}

func TestACommandsInstanceIsCheckedAgainstItsTablesRows(t *testing.T) {
	t.Parallel()
	f := newTableFixtureSpec(t, outletTableSpec)
	f.outletCommand(t)
	// Before any complete read the rows are unknown: nothing is refused.
	f.issueOutlet(t, 9, http.StatusOK)

	all := map[string]string{}
	var order []string
	for i := 1; i <= 8; i++ {
		all[fmt.Sprint(i)] = "on"
		order = append(order, fmt.Sprint(i))
	}
	f.readOutlets(t, all, order...)
	// Outlet 5 of an eight-outlet PDU: no fixed range refuses it.
	f.issueOutlet(t, 5, http.StatusOK)
	// Outlet 9 is no row the table holds: refused, the rows named.
	body := f.issueOutlet(t, 9, http.StatusUnprocessableEntity)
	if !strings.Contains(body, "outlet-state") || !strings.Contains(body, "1, 2, 3, 4, 5, 6, 7, 8") {
		t.Fatalf("outlet 9 refused: want the key and the rows named, got %s", body)
	}
	// Outlet 3 goes missing: still accepted, the remedy case (switch it back).
	f.readOutlets(t, all, "1", "2", "4", "5", "6", "7", "8")
	f.issueOutlet(t, 3, http.StatusOK)
	// Outlet 3 removed (ended): refused like an unknown one.
	f.c.do(f.owner, http.MethodDelete, f.endPath(f.comp, "3"), nil, http.StatusNoContent)
	body = f.issueOutlet(t, 3, http.StatusUnprocessableEntity)
	if strings.Contains(body, "1, 2, 3,") {
		t.Fatalf("an ended row listed among the rows the table holds: %s", body)
	}
}
