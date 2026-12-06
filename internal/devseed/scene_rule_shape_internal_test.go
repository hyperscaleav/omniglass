package devseed

import (
	"strings"
	"testing"
)

// A scene spells its event rules as the API does (#3329, one model):
// fire_criteria and clear_criteria objects with expr. The old fire: and
// clear: strings are refused at load, naming the key.
func TestASceneEventRuleTakesTheAPIShape(t *testing.T) {
	t.Parallel()
	k, err := parseScene([]byte("event_rules:\n  - name: x\n    sample_key: k\n    fire_criteria: {expr: 'value > 1'}\n    clear_criteria: {expr: 'value < 1'}\n    fire_sustain: 15s\n"))
	if err != nil {
		t.Fatal(err)
	}
	if r := k.EventRules[0]; r.FireCriteria.Expr != "value > 1" || r.ClearCriteria == nil || r.ClearCriteria.Expr != "value < 1" {
		t.Fatalf("parsed %+v", r)
	}
	for _, key := range []string{"fire", "clear"} {
		_, err := parseScene([]byte("event_rules:\n  - name: x\n    sample_key: k\n    fire_criteria: {expr: 'value > 1'}\n    " + key + ": 'value > 2'\n"))
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("the old key %s: err = %v, want it refused naming the key", key, err)
		}
	}
}
