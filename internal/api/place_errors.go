package api

import (
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// mapPlaceErr maps the refusals of a write that changes where something sits, or
// that deletes a component other systems share (ADR-4446, ADR-4464), and false
// for any other error. Each is a 403 that says what to do and names no row, since
// the caller may not be able to open what is in the way.
func mapPlaceErr(err error) (error, bool) {
	for _, refusal := range []error{storage.ErrPlaceRights, storage.ErrSharedComponent, storage.ErrSharedDelete, storage.ErrSharedMove, storage.ErrMoveBeyondReach} {
		if errors.Is(err, refusal) {
			return huma.Error403Forbidden(refusal.Error()), true
		}
	}
	return nil, false
}
