package api

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A scoped delete of a service that holds history on others is refused as a
// 403 that says why and what to do, not the 500 an unmapped sentinel falls
// through to (#3820).
func TestAScopedServiceDeleteIsRefusedWithItsReason(t *testing.T) {
	t.Parallel()
	var se huma.StatusError
	got := mapComponentErr(storage.ErrServiceHistoryForbidden)
	if !errors.As(got, &se) || se.GetStatus() != http.StatusForbidden {
		t.Fatalf("mapComponentErr(ErrServiceHistoryForbidden) = %v, want 403", got)
	}
	if !strings.Contains(got.Error(), "whole fleet") {
		t.Errorf("the refusal %q does not say what the delete needs", got.Error())
	}
}
