package api

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The help on a rule's time limit gives the limits the server holds it to.
func TestTheTimeLimitHelpGivesTheRealLimits(t *testing.T) {
	t.Parallel()
	body, _ := reflect.TypeFor[createCorrelationRuleInput]().FieldByName("Body")
	field, ok := body.Type.FieldByName("TimeLimit")
	if !ok {
		t.Fatal("the create body has no TimeLimit")
	}
	doc := field.Tag.Get("doc")
	want := fmt.Sprintf("from %dm to %dh", int(storage.MinCorrelationTimeLimit.Minutes()), int(storage.MaxCorrelationTimeLimit.Hours()))
	if !strings.Contains(doc, want) {
		t.Errorf("the help %q does not say %q", doc, want)
	}
	if correlate.NoticeGap.Minutes() != 5 || !strings.Contains(doc, "five minutes before its cause") {
		t.Errorf("the help %q does not give the notice gap of %s", doc, correlate.NoticeGap)
	}
}
