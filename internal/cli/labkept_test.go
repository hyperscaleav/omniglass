package cli

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab"
	labscenario "github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A kept learner lab remembers the plan it was seeded with (#2938): a learner
// who moves a planned system to another room re-runs without a refusal and
// without the system being put back, while the same lab run at another size
// is refused naming both sizes. A lab kept at 20 is not mistaken for a lab of
// 30 by where its systems sit.
func TestKeptLabKeepsALearnersMovesAndStillCatchesAnotherSize(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	seedAt := func(systems int) error {
		t.Helper()
		plan := corporateScalePlan(t, systems)
		var outposts []lab.SiteOutpost
		for i, site := range plan.Sites {
			outposts = append(outposts, lab.SiteOutpost{Name: labscenario.SiteOutpost(site.Name), TokenHash: fmt.Sprintf("%02d", i)})
		}
		_, tokens := scalePusherTokens(t, plan)
		return runLabScaleSeed(ctx, &bytes.Buffer{}, "corporate", systems, lab.LoginUser, lab.LoginPassword,
			lab.FormatSiteOutpostTokenHashes(outposts), tokens, scaleSeedFlags{keep: true})
	}
	if err := seedAt(20); err != nil {
		t.Fatalf("the first seed: %v", err)
	}
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}

	plan := corporateScalePlan(t, 20)
	var moved, from, to string
	for _, site := range plan.Sites {
		for _, sys := range site.Systems {
			if moved == "" {
				moved, from = sys.Name, sys.Room
			} else if sys.Room != from && to == "" {
				to = sys.Room
			}
		}
	}
	if moved == "" || to == "" {
		t.Fatalf("the plan at 20 has no two rooms to move between (%q, %q)", moved, to)
	}
	if _, err := gw.MoveSystem(ctx, "", moved, storage.SystemMove{LocationName: &to}, all, all, all); err != nil {
		t.Fatal(err)
	}

	if err := seedAt(20); err != nil {
		t.Fatalf("a kept re-run after the learner moved %s: %v, want no refusal", moved, err)
	}
	got, err := gw.GetSystem(ctx, moved, all)
	if err != nil || got.LocationName == nil || *got.LocationName != to {
		t.Fatalf("after the re-run %s sits at %v (%v), want it left in %s where the learner put it", moved, got, err, to)
	}

	err = seedAt(30)
	if err == nil || !strings.Contains(err.Error(), "20 systems") || !strings.Contains(err.Error(), "30 systems") || !strings.Contains(err.Error(), "--fresh") {
		t.Fatalf("a kept re-run at another size: %v, want a refusal naming 20 systems, 30 systems and --fresh", err)
	}
}
