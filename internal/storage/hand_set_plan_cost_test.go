package storage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/db"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycost"
)

// A plan that sets a value by hand on each new component holds no rule's series
// lock, so its locks do not grow with components times rules.
func TestQueryCostOfAPlanOfValuesSetByHand(t *testing.T) {
	t.Parallel()
	const name = "plan many components with a value set by hand under three rules"
	querycost.Check(t, querycost.Path{
		Name:         name,
		LogEveryPlan: true,
		Items:        200,
		PerItem:      map[string]string{"": "a plan writes each component it creates, one at a time"},
		// A plan holds each component it creates until it commits, one lock
		// apiece. A rule's series lock for each would pass 1,000.
		LocksUpTo: 600,
		Setup: func(t testing.TB, db *querycost.DB, items int) func() error {
			ctx := context.Background()
			gw := db.Gateway(t)
			if err := seed.Run(ctx, gw); err != nil {
				t.Fatal(err)
			}
			gw.EventKicks()
			storage.ExportStopRecordValues(gw)
			for _, rule := range []string{"off", "off-too", "off-again"} {
				if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{Name: rule, SampleKey: "power-state",
					Fire: exprCriteria(`value == "off"`), Severity: "high", FireEventType: "rule-fired"}, all); err != nil {
					t.Fatal(err)
				}
				bindEverywhere(t.(*testing.T), gw, rule)
			}
			var product string
			if err := db.Conn.QueryRow(ctx, `select name from product order by name limit 1`).Scan(&product); err != nil {
				t.Fatal(err)
			}
			var plan storage.Plan
			for i := range items {
				plan.Components = append(plan.Components, storage.PlannedComponent{
					Component:  storage.ComponentSpec{Name: fmt.Sprintf("new-%d", i), ProductName: &product},
					Properties: []storage.PlannedValue{{Name: "power-state", Value: json.RawMessage(`"off"`)}},
				})
			}
			return func() error {
				_, err := gw.CreatePlan(ctx, "", plan, storage.NewPlanScopes(func(string, string, ...string) scope.Set { return all }))
				return err
			}
		},
	})
}

// The upgrade finds whose value set by hand stands with one probe a property,
// however often each was set and however much was observed.
func TestQueryCostOfTheUpgradeThatFindsValuesSetByHand(t *testing.T) {
	t.Parallel()
	raw, err := db.FS.ReadFile("migrations/" + handSetLookAgainFile)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- migrate:down")
	const name = "upgrade over a long history of a value set by hand"
	r := querycost.Check(t, querycost.Path{
		Name:         name,
		LogEveryPlan: true,
		// Items is the values tv has had of each kind.
		Items: 20000,
		Setup: func(t testing.TB, d *querycost.DB, items int) func() error {
			handSetRack(t, d, items)
			pool := d.Pool(t)
			return func() error {
				for _, statement := range strings.Split(up, ";\n") {
					if !strings.Contains(statement, "INSERT") {
						continue
					}
					if _, err := pool.Exec(context.Background(), statement); err != nil {
						return err
					}
				}
				return nil
			}
		},
		Verify: func(t testing.TB, d *querycost.DB, _ int) {
			var n int
			if err := d.Conn.QueryRow(context.Background(), `select count(*) from record_value_move`).Scan(&n); err != nil || n != 1 {
				t.Errorf("%d owners written down (%v), want tv alone", n, err)
			}
		},
	})
	for _, c := range r.Large.Costs {
		if strings.Contains(c.SQL, "record_value_move") {
			t.Logf("rows read %d\n%s", c.Read, c.Plan)
		}
	}
}
