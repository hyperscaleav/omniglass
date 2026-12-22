package api

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Every route that can reach a platform refusal answers it as a conflict,
// not the 500 an unmapped sentinel falls through to (#1625).
func TestPlatformRefusalsAnswerConflictOnEveryRoute(t *testing.T) {
	t.Parallel()
	mappers := map[string]func(error) error{
		"system": mapSystemErr, "component": mapComponentErr, "member": mapMemberErr,
		"slot": mapSlotErr, "outpost": mapOutpostErr,
	}
	sentinels := []error{
		storage.ErrPlatformSystemReserved, storage.ErrPlatformTypeReserved,
		storage.ErrPlatformComponentReserved, storage.ErrPlatformMemberReserved,
		storage.ErrPlatformComponentNameTaken,
	}
	for name, mapErr := range mappers {
		for _, sentinel := range sentinels {
			var se huma.StatusError
			got := mapErr(fmt.Errorf("wrapped: %w", sentinel))
			if !errors.As(got, &se) || se.GetStatus() != http.StatusConflict {
				t.Errorf("%s mapper on %v = %v, want 409", name, sentinel, got)
			}
		}
	}
}

// An outpost delete whose platform component staffs a system slot is
// refused before any of its links end (#3820), and answers as a conflict,
// not a 500.
func TestAnOutpostDeleteRefusedForAStaffedSlotIsAConflict(t *testing.T) {
	t.Parallel()
	var se huma.StatusError
	got := mapOutpostErr(fmt.Errorf("wrapped: %w", storage.ErrReferenced))
	if !errors.As(got, &se) || se.GetStatus() != http.StatusConflict {
		t.Errorf("mapOutpostErr(ErrReferenced) = %v, want 409", got)
	}
}
