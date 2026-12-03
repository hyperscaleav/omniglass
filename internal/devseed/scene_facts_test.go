package devseed_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/devseed"
)

// The lab guide's scene table (#2932) is generated from the scene: the committed
// file is what the scene renders now, so a scene edit without make gen fails here.
func TestSceneFactsMatchCommitted(t *testing.T) {
	t.Parallel()
	want, err := devseed.SceneFactsJSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../docs/src/generated/scenes.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("docs/src/generated/scenes.json drifted from the shipped scenes: run make gen and commit the result")
	}
	facts, err := devseed.BuildScenesFacts()
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Scenes) == 0 {
		t.Fatal("no scene ships")
	}
	for _, sc := range facts.Scenes {
		for _, f := range sc.Items {
			if f.At == "(not placed at this size)" {
				t.Errorf("the %s scene's %s %q names %s, which the learner's size does not place", sc.Name, f.Section, f.Item, f.Role)
			}
		}
	}
}
