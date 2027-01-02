package storage_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// valueStores is every table that holds something about one series or one owner
// under a type or a rule, so it may hold something worked out from a value, and
// what a change of a value's subject does to it (#3820). record_subject.go tells
// the same by kind.
var valueStores = map[string]string{
	// The values themselves, and what carries them.
	"metric_series":     "changes subject whole, in giveSubject",
	"metric":            "goes with its series; samples on the wrong side of a link's start are carried by moveSamples",
	"metric_declared":   "a command's own rows, about what it was sent to: never a service's",
	"property":          "changes subject in newestProperties and moveRows",
	"event":             "changes subject in moveRows",
	"log_line":          "changes subject in moveRows",
	"record_value_move": "what is still to change",

	// Worked out from values.
	"metric_block":                  "goes with its series; a split one is dropped for the raw rows, in moveSamples",
	"metric_trend":                  "goes with its series; a split hour is folded again, in moveSamples",
	"metric_trend_dirty":            "the hours moveSamples has folded again",
	"calc_fold_dirty":               "the owners' kept hours to read again, written by giveSubject and moveSamples",
	"component_calc_rule_fold_hour": "read again by calc_fold_dirty",
	"system_calc_rule_fold_hour":    "read again by calc_fold_dirty",
	"property_state_trend":          "folded again by property_state_trend_dirty",
	"property_state_trend_dirty":    "the hours a property row leaves or joins, written by rowLaneOf",
	"property_state_trend_end":      "a series deleted whole, which a change of subject is not",
	"property_observed":             "stamped for the new subject by startProperties, let go of by heldByLeft",
	"component_calc_rule_pending":   "marked by wakeOwners",
	"component_calc_rule_state":     "computed again from its mark",
	"system_calc_rule_pending":      "marked by wakeOwners",
	"system_calc_rule_state":        "computed again from its mark",
	"value_lost":                    "what an owner lost with a link, written by noteLost and taken back by foundAgain",
	"component_event_due":           "marked by wakeOwners",
	"component_event_rule_state":    "evaluated again from its mark, or let go of by lookAgain",
	"component_event_rule_firing":   "evaluated again from its mark, or let go of by lookAgain",
	"system_event_rule_firing":      "evaluated again once wakeOwners marks the system",
	"system_event_rule_state":       "evaluated again once wakeOwners marks the system",
	"alarm":                         "cleared with what raised it, by lookAgain; a closed one stays as it was (#3987)",
	"notification":                  "follows its alarm",
	"correlation_link":              "each end's component or system follows its event, in moveRows",

	// Not worked out from a service's value.
	"match_value":                  "what a component says of itself; a service's value is never in it",
	"match_due":                    "follows match_value",
	"match_ended":                  "a person's act",
	"component_calc_rule_binding":  "a person's write",
	"component_event_rule_binding": "a person's write",
	"system_calc_rule_binding":     "a person's write",
	"system_event_rule_binding":    "a person's write",
}

// A table that holds something worked out from a value must hear when the value
// is about something else. A new one that could be is on neither side of the
// list until someone says which.
func TestEveryStoreOfAValueIsAccountedFor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `select c.relname from pg_class c
		where c.relkind in ('r', 'p') and not c.relispartition and c.relnamespace = 'public'::regnamespace
			and exists (select 1 from pg_attribute a where a.attrelid = c.oid and a.attnum > 0 and not a.attisdropped and a.attname in ('component_id', 'system_id', 'owner_id', 'series_id'))
			and exists (select 1 from pg_attribute a where a.attrelid = c.oid and a.attnum > 0 and not a.attisdropped
				and a.attname in ('series_id', 'metric_type_id', 'property_type_id', 'event_type_id', 'type_id', 'key_id', 'rule_id', 'key', 'raised_by_rule_id', 'record_id'))
		order by 1`)
	if err != nil {
		t.Fatal(err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, table := range found {
		seen[table] = true
		if valueStores[table] == "" {
			t.Errorf("%s may hold something worked out from a value: say in valueStores what a change of the value's subject does to it, and do it in record_subject.go", table)
		}
	}
	for table := range valueStores {
		if !seen[table] {
			t.Errorf("valueStores names %s, which is no longer such a table", table)
		}
	}
}
