package storage

import (
	"reflect"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
)

// TestEveryPlanScopeHasItsRight (#3306): each scope the planned create writes
// under is filled by exactly one right of the list the check reads, so a new
// one cannot be used by the write and missed by the check.
func TestEveryPlanScopeHasItsRight(t *testing.T) {
	t.Parallel()
	filled := map[string]string{}
	for _, r := range planRights {
		var sc PlanScopes
		*r.set(&sc) = scope.Set{All: true}
		v := reflect.ValueOf(sc)
		for i := range v.NumField() {
			if set, ok := v.Field(i).Interface().(scope.Set); ok && set.All {
				field := v.Type().Field(i).Name
				if other, twice := filled[field]; twice {
					t.Errorf("%s is filled by %s and by %s", field, other, r)
				}
				filled[field] = r.String()
			}
		}
	}
	typ := reflect.TypeFor[PlanScopes]()
	for i := range typ.NumField() {
		if f := typ.Field(i); f.Type == reflect.TypeFor[scope.Set]() && filled[f.Name] == "" {
			t.Errorf("PlanScopes.%s has no right in planRights: the write would use a scope the check never asks", f.Name)
		}
	}
}
