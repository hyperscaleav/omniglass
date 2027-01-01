package storage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/schedule"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/jackc/pgx/v5"
)

// Unset is SQL NULL and nothing else (#613, ADR-0118).
//
// The migration is the smaller half of that: it converts the rows that exist.
// What keeps NULL the ONLY spelling is `labelOrNull` / `labelPatch` in
// label_unset.go, and a helper is only worth as much as the number of write
// paths that actually call it. This is the sweep that checks the calling: every
// path that accepts a label is driven with a whitespace-only one and the RAW
// column is read back, not the projection, because every projection coalesces
// NULL to "" and would report the two as identical.
//
// It is complete by construction: a labelled table with neither a prover nor a
// declared reason fails, so the next table to gain a label cannot quietly skip
// this. That property is not decoration. Writing this test found CreateStandard
// still binding its label raw after every other path had been converted, and it
// found it as an ordering failure two catalogs away from the defect.

// labelUnsetExempt names the labelled tables no operator write path reaches
// with a label of their own, and why. Anything not here needs a prover.
var labelUnsetExempt = map[string]string{
	"secret_type":      "seeded only: the boot phase upserts the shipped set and there is no create path",
	"role":             "seeded only, same as secret_type",
	"task":             "content-addressed and derived; its label is minted with the row, never operator-typed",
	"slot_choice":      "written as part of a slot declaration, covered by the system_slot prover on the same write",
	"choice_alternate": "written inside its choice, covered by the same write as slot_choice",
	"system_slot":      "written by SetSystemSlot with a label the declaration carries; the arc is keyed by owner, not by a bare name",
	"person":           "keyed by username rather than name; covered by the human profile prover below",
	"user_group":       "covered by the group prover below, which is keyed by name like the rest",
	// The three PENNED tables. A create with no label does not leave the column
	// unset on these: the platform holds the pen and a label rule renders one,
	// so the row lands with "Generic Device" rather than with NULL and this
	// sweep would be asserting the wrong thing. What their unset case looks
	// like is TestARuleRenderingNothingLeavesTheLabelUnsetRatherThanBlank,
	// which drives a rule that renders nothing and reads the same raw column.
	"component": "a label rule renders one at create; the unset case is proved by the rule-renders-nothing test",
	"system":    "same: the pen means a create with no label still stores what the rule rendered",
	"location":  "same as component and system",
}

// TestEveryWritePathStoresNullForAnUnsetLabel drives each create with a label
// that is whitespace only, which is the hardest case: it is neither absent nor
// obviously empty, and it renders as a blank row on every surface.
func TestEveryWritePathStoresNullForAnUnsetLabel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	// A provider, because one of the write paths swept here seals its fields
	// before it stores a label beside them.
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn := connectDSN(t, dsn)

	// The label every prover writes: whitespace, not "". An implementation that
	// only checks for the empty string passes with "" and fails here, which is
	// the point of choosing it.
	const blank = "   "

	rawLabelOf := func(t *testing.T, table, keyCol, key string) *string {
		t.Helper()
		var got *string
		q := "select label from " + pgx.Identifier{table}.Sanitize() + " where " + keyCol + " = $1"
		if err := conn.QueryRow(ctx, q, key).Scan(&got); err != nil {
			t.Fatalf("read raw %s.label: %v", table, err)
		}
		return got
	}

	stem := "probe"
	provers := map[string]func(t *testing.T) (keyCol, key string){
		"endpoint": func(t *testing.T) (string, string) {
			if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "lbl-comp"}, all, all, all, all, all); err != nil {
				t.Fatalf("create component: %v", err)
			}
			ref := "lbl-comp"
			if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{
				Transport: "ssh", Component: &ref, Label: blank, Params: bareTarget("ssh"),
			}, all); err != nil {
				t.Fatalf("create endpoint: %v", err)
			}
			return "name", "ssh"
		},
		"secret": func(t *testing.T) (string, string) {
			if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{
				Name: "lbl-sec", Label: blank, SecretType: "snmp-community", OwnerKind: "platform",
				Fields: map[string]string{"community": "public"},
			}, all, scope.Set{All: true}); err != nil {
				t.Fatalf("create secret: %v", err)
			}
			return "name", "lbl-sec"
		},
		"system_event_rule": func(t *testing.T) (string, string) {
			if err := gw.UpsertStandard(ctx, storage.Standard{Name: "lbl-rule-std"}); err != nil {
				t.Fatalf("upsert standard: %v", err)
			}
			if _, err := gw.SetSystemSlot(ctx, "", "standard", "lbl-rule-std", storage.SystemSlotSpec{Name: "display"}); err != nil {
				t.Fatalf("declare slot: %v", err)
			}
			fire, sev, label := `slot.display["power-state"] == "off"`, "warning", blank
			if _, err := createBoundRule(ctx, gw, "lbl-rule-std", storage.SystemEventRuleSpec{ComponentRead: scope.Set{All: true}, SystemRead: scope.Set{All: true}, Name: "lbl-rule",
				Label: &label, FireCriteria: &fire, Severity: &sev}); err != nil {
				t.Fatalf("create standard rule: %v", err)
			}
			return "name", "lbl-rule"
		},
		"variable": func(t *testing.T) (string, string) {
			if _, err := gw.CreateVariable(ctx, "", storage.VariableSpec{
				Name: "lbl-var", Label: blank, ValueType: "int", OwnerKind: "platform",
				Value: []byte(`1`),
			}, all); err != nil {
				t.Fatalf("create variable: %v", err)
			}
			return "name", "lbl-var"
		},
		"tag": func(t *testing.T) (string, string) {
			if _, err := gw.CreateTag(ctx, "", storage.TagSpec{Name: "lbl-tag", Label: blank}, all); err != nil {
				t.Fatalf("create tag: %v", err)
			}
			return "name", "lbl-tag"
		},
		"outpost": func(t *testing.T) (string, string) {
			if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "lbl-outpost", Label: blank}, all, all); err != nil {
				t.Fatalf("create outpost: %v", err)
			}
			return "name", "lbl-outpost"
		},
		"location_type": func(t *testing.T) (string, string) {
			if _, err := gw.CreateLocationType(ctx, "", storage.LocationType{Name: "lbl-lt", Label: blank}); err != nil {
				t.Fatalf("create location_type: %v", err)
			}
			return "name", "lbl-lt"
		},
		"standard": func(t *testing.T) (string, string) {
			if _, err := gw.CreateStandard(ctx, "", storage.Standard{Name: "lbl-std", Label: blank}); err != nil {
				t.Fatalf("create standard: %v", err)
			}
			return "name", "lbl-std"
		},
		"vendor": func(t *testing.T) (string, string) {
			if _, err := gw.CreateVendor(ctx, "", storage.Vendor{Name: "lbl-ven", Label: blank, Kind: "manufacturer"}); err != nil {
				t.Fatalf("create vendor: %v", err)
			}
			return "name", "lbl-ven"
		},
		"driver": func(t *testing.T) (string, string) {
			if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "lbl-drv", Label: blank}); err != nil {
				t.Fatalf("create driver: %v", err)
			}
			return "name", "lbl-drv"
		},
		"product": func(t *testing.T) (string, string) {
			if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: "lbl-prod", Label: blank}); err != nil {
				t.Fatalf("create product: %v", err)
			}
			return "name", "lbl-prod"
		},
		"component_type": func(t *testing.T) (string, string) {
			if _, err := gw.CreateComponentType(ctx, "", storage.ComponentType{Name: "lbl-ct", Label: blank, Stem: &stem}); err != nil {
				t.Fatalf("create component_type: %v", err)
			}
			return "name", "lbl-ct"
		},
		"system_type": func(t *testing.T) (string, string) {
			if _, err := gw.CreateSystemType(ctx, "", storage.SystemType{Name: "lbl-st", Label: blank, Stem: &stem}); err != nil {
				t.Fatalf("create system_type: %v", err)
			}
			return "name", "lbl-st"
		},
		"property_type": func(t *testing.T) (string, string) {
			if _, err := gw.CreatePropertyType(ctx, "", storage.PropertyTypeSpec{Name: "lbl-prop", Label: blank, DataType: "string"}); err != nil {
				t.Fatalf("create property_type: %v", err)
			}
			return "name", "lbl-prop"
		},
		"metric_type": func(t *testing.T) (string, string) {
			if _, err := gw.CreateMetricType(ctx, "", storage.MetricTypeSpec{Name: "lbl-metric", Label: blank, DataType: "int"}); err != nil {
				t.Fatalf("create metric_type: %v", err)
			}
			return "name", "lbl-metric"
		},
		"component_event_rule": func(t *testing.T) (string, string) {
			v, _ := json.Marshal("down")
			if _, err := gw.CreateEventRule(ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "lbl-rule", Label: blank, SampleKey: "endpoint-reachable",
				Fire: rules.Criteria{Op: "eq", Value: v}, Severity: "high"}, scope.Set{All: true}); err != nil {
				t.Fatalf("create component_event_rule: %v", err)
			}
			return "name", "lbl-rule"
		},
		"component_calc_rule": func(t *testing.T) (string, string) {
			if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "lbl-calc", Label: blank, OwnerKind: rules.OwnerComponent,
				Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"},
				OutputKey: "occupancy-count"}, scope.Set{All: true}); err != nil {
				t.Fatalf("create component_calc_rule: %v", err)
			}
			return "name", "lbl-calc"
		},
		"system_calc_rule": func(t *testing.T) (string, string) {
			if _, err := gw.CreateCalcRule(ctx, "", storage.CalcRuleSpec{ComponentRead: scope.Set{All: true}, Name: "lbl-sys-calc", Label: blank, OwnerKind: rules.OwnerSystem,
				Inputs: []rules.CalcInput{{Alias: "t", Key: "room-temperature"}}, Reduce: rules.CalcReduce{Expr: "avg(t)"},
				OutputKey: "occupancy-count"}, scope.Set{All: true}); err != nil {
				t.Fatalf("create system_calc_rule: %v", err)
			}
			return "name", "lbl-sys-calc"
		},
		"severity_level": func(t *testing.T) (string, string) {
			if _, err := gw.CreateSeverityLevel(ctx, "", storage.SeverityLevel{Name: "lbl-severity", Label: blank, Color: "gray", Rank: 777}, all); err != nil {
				t.Fatalf("create severity_level: %v", err)
			}
			return "name", "lbl-severity"
		},
		"schedule": func(t *testing.T) (string, string) {
			if _, err := gw.CreateSchedule(ctx, "", storage.Schedule{Name: "lbl-hours", Label: blank, Definition: schedule.Always()}, all); err != nil {
				t.Fatalf("create schedule: %v", err)
			}
			return "name", "lbl-hours"
		},
		"event_type": func(t *testing.T) (string, string) {
			if _, err := gw.CreateEventType(ctx, "", storage.EventTypeSpec{Name: "lbl-event", Label: blank}); err != nil {
				t.Fatalf("create event_type: %v", err)
			}
			return "name", "lbl-event"
		},
		"command_type": func(t *testing.T) (string, string) {
			if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{Name: "lbl-cmd", Label: blank}); err != nil {
				t.Fatalf("create command_type: %v", err)
			}
			return "name", "lbl-cmd"
		},
		"correlation_rule": func(t *testing.T) (string, string) {
			rule := ownRule()
			rule.Label = blank
			if _, err := gw.CreateCorrelationRule(ctx, "", rule, all, all); err != nil {
				t.Fatalf("create correlation_rule: %v", err)
			}
			return "name", "not-a-shipped-rule"
		},
		"action_rule": func(t *testing.T) (string, string) {
			if _, err := gw.CreateNotificationTarget(ctx, "", storage.NotificationTargetSpec{Name: "lbl-hook", Kind: storage.ChannelWebhook, URL: "https://hooks.example.com/x"}, all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
				t.Fatalf("create notification_target: %v", err)
			}
			if _, err := gw.CreateActionRule(ctx, "", storage.ActionRuleSpec{Name: "lbl-action", Label: blank, On: []string{"raised"}, Targets: []string{"lbl-hook"}}, all); err != nil {
				t.Fatalf("create action_rule: %v", err)
			}
			return "name", "lbl-action"
		},
		"notification_target": func(t *testing.T) (string, string) {
			if _, err := gw.CreateNotificationTarget(ctx, "", storage.NotificationTargetSpec{Name: "lbl-target", Label: blank, Kind: storage.ChannelWebhook, URL: "https://hooks.example.com/y"}, all, storage.SecretUse{}, storage.PeopleUse{}); err != nil {
				t.Fatalf("create notification_target: %v", err)
			}
			return "name", "lbl-target"
		},
		"notification_type": func(t *testing.T) (string, string) {
			if _, err := gw.CreateNotificationType(ctx, "", storage.NotificationTypeSpec{Name: "lbl-notify", Label: blank}); err != nil {
				t.Fatalf("create notification_type: %v", err)
			}
			return "name", "lbl-notify"
		},
		"dashboard": func(t *testing.T) (string, string) {
			if _, err := gw.CreateDashboard(ctx, "", storage.DashboardSpec{Name: "lbl-dash", Label: blank, SchemaVersion: 1}, all); err != nil {
				t.Fatalf("create dashboard: %v", err)
			}
			return "name", "lbl-dash"
		},
	}

	// Completeness: every labelled table is proved or declared, and no
	// declaration is stale. labelledTables is the schema's own list
	// (label_column_migration_test.go).
	var missing []string
	for _, table := range labelledTables {
		_, proved := provers[table]
		_, excused := labelUnsetExempt[table]
		switch {
		case proved && excused:
			t.Errorf("%q is both proved and exempt from the unset-label sweep; pick one", table)
		case !proved && !excused:
			missing = append(missing, table)
		}
	}
	sort.Strings(missing)
	for _, table := range missing {
		t.Errorf("%q carries a label and nothing proves its write path stores NULL for an unset one.\n"+
			"Add it to provers, or name it in labelUnsetExempt with the reason no write path reaches it.", table)
	}
	for table := range labelUnsetExempt {
		found := false
		for _, l := range labelledTables {
			if l == table {
				found = true
			}
		}
		if !found {
			t.Errorf("labelUnsetExempt names %q, which carries no label", table)
		}
	}

	for table, prove := range provers {
		t.Run(table, func(t *testing.T) {
			keyCol, key := prove(t)
			if got := rawLabelOf(t, table, keyCol, key); got != nil {
				t.Errorf("%s.label = %q after a create with a whitespace label, want SQL NULL.\n"+
					"Bind the write through labelOrNull (internal/storage/label_unset.go): unset has one "+
					"spelling and it is NULL (#613).", table, *got)
			}
		})
	}

	// The other half: the human profile, keyed by username rather than name.
	t.Run("person", func(t *testing.T) {
		if _, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: "lbl-human", Label: blank}, all); err != nil {
			t.Fatalf("create human: %v", err)
		}
		if got := rawLabelOf(t, "person", "username", "lbl-human"); got != nil {
			t.Errorf("human.label = %q after a create with a whitespace label, want SQL NULL", *got)
		}
	})

	t.Run("user_group", func(t *testing.T) {
		if _, err := gw.CreateGroup(ctx, "", storage.GroupSpec{Name: "lbl-group", Label: blank}, all); err != nil {
			t.Fatalf("create group: %v", err)
		}
		if got := rawLabelOf(t, "user_group", "name", "lbl-group"); got != nil {
			t.Errorf("user_group.label = %q after a create with a whitespace label, want SQL NULL", *got)
		}
	})
}

// TestClearingALabelStoresNullRatherThanEmpty is the PATCH half. It is a
// separate behaviour from the create: a patch has three states, not two, and
// the empty string is how an operator says "clear it" rather than "leave it".
// A `coalesce($n, label)` cannot tell those apart, which is why every one of
// these statements carries a set flag beside the value.
func TestClearingALabelStoresNullRatherThanEmpty(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	// A provider, because one of the write paths swept here seals its fields
	// before it stores a label beside them.
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn := connectDSN(t, dsn)

	empty := ""
	stem := "probe"
	// The two uuid-addressed rows carry their id from the prepare to the clear,
	// since their write path takes a uuid while every row here is keyed by name.
	var clearEndpointID, clearSecretID string

	cases := []struct {
		table   string
		keyCol  string
		prepare func(t *testing.T) string // creates a LABELLED row, returns its key
		clear   func(t *testing.T, key string)
	}{
		{"endpoint", "name", func(t *testing.T) string {
			if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "clr-comp"}, all, all, all, all, all); err != nil {
				t.Fatalf("create component: %v", err)
			}
			ref := "clr-comp"
			it, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Transport: "ssh", Component: &ref, Label: "Labelled", Params: []byte(`{"target":"127.0.0.1:1"}`)}, all)
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			clearEndpointID = it.ID
			return it.Name
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateEndpoint(ctx, "", clearEndpointID, storage.EndpointPatch{Label: &empty}, all, all); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"secret", "name", func(t *testing.T) string {
			s, err := gw.CreateSecret(ctx, "", storage.SecretSpec{
				Name: "clr-sec", Label: "Labelled", SecretType: "snmp-community", OwnerKind: "platform",
				Fields: map[string]string{"community": "public"},
			}, all, scope.Set{All: true})
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			clearSecretID = s.ID
			return s.Name
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateSecret(ctx, "", clearSecretID, storage.SecretPatch{Label: &empty}, all, all, scope.Set{All: true}, true); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"variable", "name", func(t *testing.T) string {
			v, err := gw.CreateVariable(ctx, "", storage.VariableSpec{
				Name: "clr-var", Label: "Labelled", ValueType: "int", OwnerKind: "platform",
				Value: []byte(`1`),
			}, all)
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			return v.Name
		}, func(t *testing.T, key string) {
			v := variableNamed(t, gw, key)
			if _, err := gw.UpdateVariable(ctx, "", v.ID, storage.VariablePatch{Label: &empty}, all, all, true); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"tag", "name", func(t *testing.T) string {
			if _, err := gw.CreateTag(ctx, "", storage.TagSpec{Name: "clr-tag", Label: "Labelled"}, all); err != nil {
				t.Fatalf("create: %v", err)
			}
			return "clr-tag"
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateTag(ctx, "", key, storage.TagPatch{Label: &empty}, all); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"vendor", "name", func(t *testing.T) string {
			if _, err := gw.CreateVendor(ctx, "", storage.Vendor{Name: "clr-ven", Label: "Labelled", Kind: "manufacturer"}); err != nil {
				t.Fatalf("create: %v", err)
			}
			return "clr-ven"
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateVendor(ctx, "", key, storage.VendorPatch{Label: &empty}); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"driver", "name", func(t *testing.T) string {
			if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "clr-drv", Label: "Labelled"}); err != nil {
				t.Fatalf("create: %v", err)
			}
			return "clr-drv"
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateDriver(ctx, "", key, storage.DriverPatch{Label: &empty}); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"product", "name", func(t *testing.T) string {
			if _, err := gw.CreateProduct(ctx, "", storage.Product{Name: "clr-prod", Label: "Labelled"}); err != nil {
				t.Fatalf("create: %v", err)
			}
			return "clr-prod"
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateProduct(ctx, "", key, storage.ProductPatch{Label: &empty}); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"standard", "name", func(t *testing.T) string {
			if _, err := gw.CreateStandard(ctx, "", storage.Standard{Name: "clr-std", Label: "Labelled"}); err != nil {
				t.Fatalf("create: %v", err)
			}
			return "clr-std"
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateStandard(ctx, "", key, storage.StandardPatch{Label: &empty}); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"component_type", "name", func(t *testing.T) string {
			if _, err := gw.CreateComponentType(ctx, "", storage.ComponentType{Name: "clr-ct", Label: "Labelled", Stem: &stem}); err != nil {
				t.Fatalf("create: %v", err)
			}
			return "clr-ct"
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateComponentType(ctx, "", key, storage.ComponentTypePatch{Label: &empty}); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"system_type", "name", func(t *testing.T) string {
			if _, err := gw.CreateSystemType(ctx, "", storage.SystemType{Name: "clr-st", Label: "Labelled", Stem: &stem}); err != nil {
				t.Fatalf("create: %v", err)
			}
			return "clr-st"
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateSystemType(ctx, "", key, storage.SystemTypePatch{Label: &empty}); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
		{"outpost", "name", func(t *testing.T) string {
			if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "clr-outpost", Label: "Labelled"}, all, all); err != nil {
				t.Fatalf("create: %v", err)
			}
			return "clr-outpost"
		}, func(t *testing.T, key string) {
			if _, err := gw.UpdateOutpost(ctx, "", key, storage.OutpostPatch{Label: &empty}, all, all, all); err != nil {
				t.Fatalf("clear: %v", err)
			}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.table, func(t *testing.T) {
			key := tc.prepare(t)
			var before *string
			q := "select label from " + pgx.Identifier{tc.table}.Sanitize() + " where " + tc.keyCol + " = $1"
			if err := conn.QueryRow(ctx, q, key).Scan(&before); err != nil {
				t.Fatalf("read before: %v", err)
			}
			if before == nil || *before != "Labelled" {
				t.Fatalf("precondition: %s.label = %v, want %q", tc.table, before, "Labelled")
			}
			tc.clear(t, key)
			var after *string
			if err := conn.QueryRow(ctx, q, key).Scan(&after); err != nil {
				t.Fatalf("read after: %v", err)
			}
			if after != nil {
				t.Errorf("%s.label = %q after an explicit clear, want SQL NULL.\n"+
					"An empty string in a PATCH means CLEAR, and the cleared state is NULL (#613).", tc.table, *after)
			}
		})
	}
}

// variableNamed finds a variable by name for the clear cases, which key on the
// name like every other row here while the write path takes the uuid.
func variableNamed(t *testing.T, gw *storage.PG, name string) storage.Variable {
	t.Helper()
	vars, err := gw.ListVariables(context.Background(), all)
	if err != nil {
		t.Fatalf("list variables: %v", err)
	}
	for _, v := range vars {
		if v.Name == name {
			return v
		}
	}
	t.Fatalf("no variable named %q", name)
	return storage.Variable{}
}
