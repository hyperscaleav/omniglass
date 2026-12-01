package devseed_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/devseed"
)

// The lab guide's kit table (#2932) is generated from the kit: the committed
// file is what the kit renders now, so a kit edit without make gen fails here.
func TestKitFactsMatchCommitted(t *testing.T) {
	t.Parallel()
	want, err := devseed.KitFactsJSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../docs/src/generated/kit.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("docs/src/generated/kit.json drifted from the corporate kit: run make gen and commit the result")
	}
	facts, err := devseed.BuildKitFacts()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts.Items {
		if f.At == "(not placed at this size)" {
			t.Errorf("%s %q names %s, which the learner's size does not place", f.Section, f.Item, f.Role)
		}
	}
}
