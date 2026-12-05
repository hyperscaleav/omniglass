package api_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The campus scene's distributed administration over the API (#3052): the
// university world at the learner's 20 systems with the campus scene, signed
// in as each of its people. The engineering college's tech sees the
// engineering building and every room and system in it, the faulted lecture
// hall among them, and nothing of the arts and sciences building next door,
// by list or by name; the central operator and the fleet viewer see the
// whole campus.
func TestCampusCollegeTechSeesOnlyTheirCollegesBuilding(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	m, err := scenario.Shipped("university")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, 20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devseed.SeedPlan(ctx, gw, "", plan, devseed.PlanOptions{Scene: "campus"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// What the plan places in each building, by system.
	inBuilding := map[string][]string{}
	var all []string
	for _, sys := range plan.Sites[0].Systems {
		inBuilding[sys.Building] = append(inBuilding[sys.Building], sys.Name)
		all = append(all, sys.Name)
	}
	engineering, arts := inBuilding["main-engineering"], inBuilding["main-arts-and-sciences"]
	slices.Sort(engineering)
	if len(engineering) == 0 || len(arts) == 0 || !slices.Contains(engineering, "main-lecture-hall-1") {
		t.Fatalf("the plan puts %v in engineering and %v in arts and sciences, want both and the lecture hall in engineering", engineering, arts)
	}

	tech := loginBearer(t, c, "tech-engineering", "dev")
	if got := listNames(t, c, tech, "/systems?limit=500"); !slices.Equal(sorted(got), engineering) {
		t.Errorf("the engineering tech lists systems %v, want the engineering building's %v", got, engineering)
	}
	for _, loc := range listNames(t, c, tech, "/locations?limit=500") {
		if !strings.HasPrefix(loc, "main-engineering") {
			t.Errorf("the engineering tech lists location %s, outside the engineering building", loc)
		}
	}
	c.do(tech, http.MethodGet, "/systems/main-lecture-hall-1", nil, http.StatusOK)
	c.do(tech, http.MethodGet, "/components/main-lecture-hall-1-projection-1", nil, http.StatusOK)
	c.do(tech, http.MethodGet, "/locations/main-engineering", nil, http.StatusOK)
	// The next college's building, and what is in it, is as absent as a name
	// that does not exist; the central operator opens each, so every 404 is
	// the scope boundary rather than a bad path.
	operator := loginBearer(t, c, "operator", "dev")
	for _, path := range []string{"/locations/main-arts-and-sciences", "/systems/" + arts[0], "/locations/main"} {
		c.do(tech, http.MethodGet, path, nil, http.StatusNotFound)
		c.do(operator, http.MethodGet, path, nil, http.StatusOK)
	}
	// Both see every system of the campus (and the platform's own beside it).
	for who, tok := range map[string]string{"operator": operator, "viewer": loginBearer(t, c, "viewer", "dev")} {
		got := listNames(t, c, tok, "/systems?limit=500")
		for _, name := range all {
			if !slices.Contains(got, name) {
				t.Errorf("the %s does not list %s", who, name)
			}
		}
	}
}

func sorted(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}
