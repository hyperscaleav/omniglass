package driver_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// A poll may declare the fastest a settle watch may read it (#2891):
// min_interval, a duration above zero and no slower than its own schedule.
func TestAPollsMinIntervalIsAPositiveDurationNoSlowerThanItsSchedule(t *testing.T) {
	t.Parallel()
	spec := func(min string) *driver.Spec {
		t.Helper()
		var sp driver.Spec
		raw := `{"version": 1, "transport": "snmp", "inputs": [{"name": "host", "kind": "string", "required": true},
			{"name": "community", "kind": "secret", "secret_type": "snmp-community", "required": true}],
			"polls": [{"name": "outlets", "schedule": {"every": "30s"}, "row": "outlet", "min_interval": "` + min + `",
				"request": {"walk": {"columns": ["1.3.6.1.4.1.55560.2.1.2"]}},
				"emits": [{"name": "outlet-state", "extract": {"oid": "1.3.6.1.4.1.55560.2.1.2"}}]}]}`
		if err := json.Unmarshal([]byte(raw), &sp); err != nil {
			t.Fatal(err)
		}
		return &sp
	}
	for _, tc := range []struct{ min, refused string }{
		{"", ""},
		{"2s", ""},
		{"30s", ""},
		{"0s", `min_interval "0s"`},
		{"soon", `min_interval "soon"`},
		{"45s", `min_interval "45s" is slower than its schedule`},
	} {
		err := spec(tc.min).Validate(nil)
		if tc.refused == "" && err != nil || tc.refused != "" && (err == nil || !strings.Contains(err.Error(), tc.refused)) {
			t.Errorf("min_interval %q: err = %v, want %q", tc.min, err, tc.refused)
		}
	}
	if got := spec("2s").Polls[0].MinIntervalOr(); got.Seconds() != 2 {
		t.Errorf("MinIntervalOr = %v, want 2s", got)
	}
	if got := spec("").Polls[0].MinIntervalOr(); got != 0 {
		t.Errorf("MinIntervalOr with none = %v, want 0", got)
	}
}
