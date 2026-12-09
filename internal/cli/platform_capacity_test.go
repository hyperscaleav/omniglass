package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// TestPlatformCapacityCommands drives the generated commands as an operator
// would: `platform capacity get` prints the queues and what is not measured,
// and `platform capacity size` sizes the volumes given as flags, by system
// type at the bench's rate and by a mix of standards at their estimates
// (#3391). Skipped under -short.
func TestPlatformCapacityCommands(t *testing.T) {
	dsn := storagetest.NewDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("gw: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	future := time.Now().Add(time.Hour)
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix, ExpiresAt: &future}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	run := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, append(args, "--server", srv.URL, "--token", tok)...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}

	var live struct {
		Queues      []struct{ Queue string }
		NotMeasured []string `json:"not_measured"`
	}
	if err := json.Unmarshal([]byte(run("platform", "capacity", "get")), &live); err != nil {
		t.Fatalf("decode get: %v", err)
	}
	if len(live.Queues) < 5 || len(live.NotMeasured) != 2 {
		t.Fatalf("get = %+v, want the five measured queues and two not measured", live)
	}

	var sized struct {
		Label string `json:"evaluations_per_second_label"`
	}
	out := run("platform", "capacity", "size", "--systems-by-type", `{"meeting":1000}`, "--standards", "3")
	if err := json.Unmarshal([]byte(out), &sized); err != nil {
		t.Fatalf("decode size: %v\n%s", err, out)
	}
	// The embedded table carries the bench's evaluations a second per
	// system, so a size with no rate of its own prices at it.
	if sized.Label != capacity.BenchRateLabel {
		t.Fatalf("size label = %q, want %q", sized.Label, capacity.BenchRateLabel)
	}

	// A mix of standards: a lab standard by name and one of your own.
	var mixed struct {
		Label      string `json:"evaluations_per_second_label"`
		ByStandard int    `json:"systems_priced_by_standard"`
	}
	out = run("platform", "capacity", "size", "--systems-by-standard", `{"large-classroom":200,"kiosk":30}`,
		"--standard-loads", `[{"standard":"kiosk","samples_per_s":0.2,"changes_per_s":0.1,"event_rule_evaluations_per_s":0.1,"calc_evaluations_per_s":0,"window_evaluations_per_s":0,"event_lines_per_s":0}]`)
	if err := json.Unmarshal([]byte(out), &mixed); err != nil {
		t.Fatalf("decode mix: %v\n%s", err, out)
	}
	if mixed.ByStandard != 230 || mixed.Label != capacity.StandardRateLabel {
		t.Fatalf("mix = %+v, want 230 systems priced by their standards", mixed)
	}
}
