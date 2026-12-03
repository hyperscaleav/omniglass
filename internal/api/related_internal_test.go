package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// scopeCheckFails is a gateway whose batched scope check errors, as a lost
// database connection would.
type scopeCheckFails struct{ storage.UnimplementedGateway }

func (scopeCheckFails) InScopeIDs(context.Context, string, []string, scope.Set) (map[string]bool, error) {
	return nil, errors.New("storage: scope check on system: connection reset (internal detail)")
}

// TestARelatedReadFailureIsAPlain500 pins that a failed related-row check is
// the uniform 500 every read answers on a storage fault, never the gateway's
// own error text: relatedReadsFor is shared by the single-row, list and batch
// paths, so it maps the failure once for all of them.
func TestARelatedReadFailureIsAPlain500(t *testing.T) {
	t.Parallel()
	id := "01a23a05-0000-7000-8000-000000000001"
	_, err := (&authenticator{}).relatedReadsFor(context.Background(), scopeCheckFails{}, []relatedRef{{"system", &id}})
	var se huma.StatusError
	if !errors.As(err, &se) || se.GetStatus() != http.StatusInternalServerError {
		t.Fatalf("a failed related-row check = %v, want a huma 500", err)
	}
	if strings.Contains(err.Error(), "internal detail") {
		t.Fatalf("a failed related-row check carries the gateway's text: %v", err)
	}
}
