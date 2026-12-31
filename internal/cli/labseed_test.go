package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/devseed"
	"github.com/hyperscaleav/omniglass/internal/lab"
	labscenario "github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	"github.com/hyperscaleav/omniglass/sim/world"
)

// A walkthrough lab's seed sets the platform's collection report window
// (#1646), so the outpost and the server, which both read it at start, report
// every 10s from their first window; a seed told nothing leaves the setting
// at the platform's own 60s.
func TestLabSeedSetsTheReportWindowItIsGiven(t *testing.T) {
	window := func(seconds int) int {
		t.Helper()
		ctx := context.Background()
		dsn := storagetest.NewDSN(t)
		t.Setenv("OMNIGLASS_DSN", dsn)
		t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
		_, hash, _, err := auth.NewBearerToken()
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runLabSeed(ctx, &out, lab.OutpostName, lab.LoginUser, lab.LoginPassword, hex.EncodeToString(hash), false, seconds, false, false, false, false); err != nil {
			t.Fatalf("lab seed (report seconds %d): %v", seconds, err)
		}
		gw, err := storage.NewPG(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer gw.Close()
		s, err := gw.CollectionSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s.ReportSeconds
	}
	if got := window(10); got != 10 {
		t.Errorf("seeded with 10: collection.report_seconds = %d, want 10", got)
	}
	if got := window(0); got != 60 {
		t.Errorf("seeded with none: collection.report_seconds = %d, want the platform's 60", got)
	}
}

// A capture's seed (#1790) lands an hour of platform history on the lab's
// server, with no outpost to collect from; the same seed not asked for it lands
// none, so a learner's lab reads only what its own server measures.
func TestLabSeedLandsPlatformHistoryOnlyWhenAsked(t *testing.T) {
	seeded := func(platformHistory bool) (got, want int) {
		t.Helper()
		ctx := context.Background()
		dsn := storagetest.NewDSN(t)
		t.Setenv("OMNIGLASS_DSN", dsn)
		t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
		var out bytes.Buffer
		if err := runLabSeed(ctx, &out, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, platformHistory, false, false, false); err != nil {
			t.Fatalf("lab seed (platform history %v): %v", platformHistory, err)
		}
		gw, err := storage.NewPG(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer gw.Close()
		server, err := gw.EnsureServerComponent(ctx, lab.ServerName)
		if err != nil {
			t.Fatal(err)
		}
		status, err := gw.RetentionStatus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want = len(devseed.PlatformHistorySeries(status, time.Now())) * devseed.PlatformHistoryMinutes
		for _, key := range devseed.PlatformHistoryKeys() {
			samples, err := gw.ListMetricSeries(ctx, "component", server, key, 0, 100000)
			if err != nil {
				t.Fatal(err)
			}
			got += len(samples)
		}
		return got, want
	}
	if got, want := seeded(true); got != want {
		t.Errorf("seeded with platform history: %d samples on the server, want %d", got, want)
	}
	if got, _ := seeded(false); got != 0 {
		t.Errorf("seeded without platform history: %d samples on the server, want none", got)
	}
}

// A walkthrough lab's seed with --sso (#2362) configures single sign-on
// against the lab's Dex: the platform client secret Dex knows the server by,
// the issuer and offline_access, Dex's host on the egress allow list, and the
// demo person, a viewer, linked to the identity Dex vouches for them by. A
// second run keeps it all, once; a seed without --sso configures none of it.
func TestLabSeedConfiguresSingleSignOnOnlyWhenAsked(t *testing.T) {
	seed := func(t *testing.T, dsn string, sso bool) *storage.PG {
		t.Helper()
		t.Setenv("OMNIGLASS_DSN", dsn)
		var out bytes.Buffer
		if err := runLabSeed(context.Background(), &out, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, sso, false, false); err != nil {
			t.Fatalf("lab seed (sso %v): %v", sso, err)
		}
		// Opened as the seed opens it, so the client secret unseals.
		gw, _, err := openLabDB(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(gw.Close)
		return gw
	}
	ctx := context.Background()
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())

	off := seed(t, storagetest.NewDSN(t), false)
	if p, err := off.SSOProvider(ctx, storage.SSOProviderDefault); err != nil || p != nil {
		t.Fatalf("seeded without --sso: provider %+v, %v; want single sign-on off", p, err)
	}
	if _, err := off.ResolveUsername(ctx, lab.SSODemoUser); err == nil {
		t.Fatalf("seeded without --sso: %s exists", lab.SSODemoUser)
	}

	dsn := storagetest.NewDSN(t)
	seed(t, dsn, true)
	gw := seed(t, dsn, true)
	p, err := gw.SSOProvider(ctx, storage.SSOProviderDefault)
	if err != nil || p == nil {
		t.Fatalf("seeded with --sso: provider %+v, %v", p, err)
	}
	if p.Issuer != lab.DexIssuer || p.ClientID != lab.DexClientID || p.ClientSecret != lab.DexClientSecret || !slices.Contains(p.Scopes, "offline_access") {
		t.Fatalf("seeded with --sso: provider %+v, want the lab's Dex client with offline_access", p)
	}
	bindings, err := gw.GetSettingBindings(ctx, "platform")
	if err != nil {
		t.Fatal(err)
	}
	var allow []any
	for _, b := range bindings {
		if b.Namespace == "notification" {
			allow, _ = b.Doc["egress_allow"].([]any)
		}
	}
	if !reflect.DeepEqual(allow, []any{lab.DexService}) {
		t.Fatalf("seeded twice with --sso: egress_allow = %v, want Dex's host once", allow)
	}
	id, err := gw.ResolveUsername(ctx, lab.SSODemoUser)
	if err != nil {
		t.Fatalf("seeded with --sso: %s: %v", lab.SSODemoUser, err)
	}
	u, err := gw.GetUser(ctx, id, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Grants) != 1 || u.Grants[0].Role != lab.SSODemoRole || u.Grants[0].ScopeKind != "all" {
		t.Fatalf("the demo person's grants = %+v, want one %s grant at all", u.Grants, lab.SSODemoRole)
	}
	links, err := gw.ListIdentityLinks(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].Identifier != lab.SSODemoIdentity() {
		t.Fatalf("the demo person's links = %+v, want %s", links, lab.SSODemoIdentity())
	}
}

// A scale lab's seed (#1554), against a real database: the scenario's plan
// goes down with an outpost per site, each enrolled with the token the lab
// minted for it, each declared pusher (#1743) holding the token minted for
// it, each site's meeting platform (#1747) simulated on its outpost with a
// webhook to post to and every system of its site to name, and the report
// tells the lab its outposts are present. A missing site
// hash or pusher token is refused before the database is touched, and a
// database that already holds data is refused.
func TestLabScaleSeedEnrollsEverySiteOutpost(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	// A known key, so this test reads back the webhook secrets the seed sealed.
	kek := bytes.Repeat([]byte{0x7}, 32)
	t.Setenv("OMNIGLASS_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(kek))
	plan := corporateScalePlan(t, 3)
	tokens := map[string][]byte{}
	var outposts []lab.SiteOutpost
	for _, site := range plan.Sites {
		_, hash, _, err := auth.NewBearerToken()
		if err != nil {
			t.Fatal(err)
		}
		name := labscenario.SiteOutpost(site.Name)
		tokens[name] = hash
		outposts = append(outposts, lab.SiteOutpost{Name: name, TokenHash: hex.EncodeToString(hash)})
	}
	minted, err := scaleLabPushers(plan, auth.NewBearerToken)
	if err != nil {
		t.Fatal(err)
	}
	if len(minted) == 0 {
		t.Fatal("corporate at 3 systems declares no pusher")
	}
	pushers, err := lab.ParsePusherTokens(lab.FormatPusherTokens(minted))
	if err != nil {
		t.Fatal(err)
	}
	if err := runLabScaleSeed(ctx, &bytes.Buffer{}, "corporate", 3, lab.LoginUser, lab.LoginPassword,
		lab.FormatSiteOutpostTokenHashes(outposts[1:]), pushers, scaleSeedFlags{induce: false, keep: false, healthHistory: false}); err == nil || !strings.Contains(err.Error(), outposts[0].Name) {
		t.Fatalf("a missing site hash: %v, want a refusal naming %s", err, outposts[0].Name)
	}
	short, _ := lab.ParsePusherTokens(lab.FormatPusherTokens(minted[1:]))
	if err := runLabScaleSeed(ctx, &bytes.Buffer{}, "corporate", 3, lab.LoginUser, lab.LoginPassword,
		lab.FormatSiteOutpostTokenHashes(outposts), short, scaleSeedFlags{induce: false, keep: false, healthHistory: false}); err == nil || !strings.Contains(err.Error(), minted[0].Name) {
		t.Fatalf("a missing pusher token: %v, want a refusal naming %s", err, minted[0].Name)
	}

	var out bytes.Buffer
	if err := runLabScaleSeed(ctx, &out, "corporate", 3, lab.LoginUser, lab.LoginPassword, lab.FormatSiteOutpostTokenHashes(outposts), pushers, scaleSeedFlags{induce: false, keep: false, healthHistory: false}); err != nil {
		t.Fatalf("lab seed --systems 3: %v", err)
	}
	// The meeting platform is one account-wide component (#2790), so the plan
	// declares it once, not once per site.
	senders := map[string]int{} // site -> its platforms
	total := 0
	for _, site := range plan.Sites {
		for _, p := range site.Pushers {
			if p.Webhook {
				senders[site.Name]++
				total++
			}
		}
	}
	if total != 1 {
		t.Fatalf("corporate at 3 declares %d platforms, want the one account-wide platform", total)
	}
	if res := lab.ParseSeedResult(out.String()); !res.Outpost || !strings.Contains(res.Summary, "3 systems") ||
		!strings.Contains(res.Summary, fmt.Sprintf("%d webhook senders", total)) {
		t.Fatalf("seed result %+v, want the outposts present, the size and the webhook senders named", res)
	}
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(kek)))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	for name, hash := range tokens {
		pr, err := gw.AuthenticateBearer(ctx, hash)
		if err != nil || pr.Outpost == nil || pr.Outpost.Name != name {
			t.Errorf("%s's token = %+v, %v; want it to authenticate %s", name, pr, err, name)
		}
	}
	for _, p := range minted {
		hash, _ := hex.DecodeString(p.TokenHash)
		pr, err := gw.AuthenticateBearer(ctx, hash)
		if err != nil || pr.Machine == nil || pr.Machine.Name != p.Name {
			t.Errorf("pusher %s's token = %+v, %v; want it to authenticate the pusher", p.Name, pr, err)
		}
	}
	// One outpost per site, at its site, simulating exactly that site's
	// components, each at a loopback address no other component has.
	all := scope.Set{All: true}
	listed, err := gw.ListOutposts(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != len(plan.Sites) {
		t.Errorf("%d outposts for %d sites", len(listed), len(plan.Sites))
	}
	addresses := map[string]string{}
	for _, site := range plan.Sites {
		name := labscenario.SiteOutpost(site.Name)
		outpost, err := gw.GetOutpost(ctx, name, all)
		if err != nil {
			t.Fatal(err)
		}
		if outpost.LocationName == nil || *outpost.LocationName != site.Name {
			t.Errorf("outpost %s is at %v, want the site %s", name, outpost.LocationName, site.Name)
		}
		devices, err := gw.OutpostSimDevices(ctx, name, all, all)
		if err != nil {
			t.Fatal(err)
		}
		if want := site.Simulated(); len(devices) != want {
			t.Errorf("outpost %s simulates %d components, want the site's %d, its platform and any polled service", name, len(devices), want)
		}
		hooks, err := gw.OutpostSimWebhooks(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		var rooms []string
		for _, s := range site.Systems {
			rooms = append(rooms, s.Name)
		}
		sort.Strings(rooms)
		if len(hooks) != senders[site.Name] {
			t.Errorf("outpost %s holds %d webhooks to post, want its site's %d platforms", name, len(hooks), senders[site.Name])
		}
		for comp, h := range hooks {
			// The seed links every room with something signed in to the
			// platform (#3889), at every site, so it is handed each here.
			if want := []string{"branch-01-huddle-room-1", "hq-huddle-room-1", "regional-01-huddle-room-1"}; !slices.Equal(h.Identities, want) {
				t.Errorf("platform %s is handed rooms %v at the seed, want %v", comp, h.Identities, want)
			}
			if h.Path == "" || h.Secret == "" {
				t.Errorf("platform %s posts to %q (secret set %v), want a path and a secret", comp, h.Path, h.Secret != "")
			}
		}
		for _, d := range devices {
			if !strings.HasPrefix(d.Address, "127.") {
				t.Errorf("%s is at %q, want a loopback address", d.ComponentID, d.Address)
			}
			if other, dup := addresses[d.Address]; dup {
				t.Errorf("%s and %s share %s", d.ComponentID, other, d.Address)
			}
			addresses[d.Address] = d.ComponentID
		}
	}
	if want := plan.Simulated(); len(addresses) != want {
		t.Errorf("%d addresses for %d components and platforms", len(addresses), want)
	}
	if err := runLabScaleSeed(ctx, &bytes.Buffer{}, "corporate", 3, lab.LoginUser, lab.LoginPassword,
		lab.FormatSiteOutpostTokenHashes(outposts), pushers, scaleSeedFlags{induce: false, keep: false, healthHistory: false}); err == nil || !strings.Contains(err.Error(), "holds data") {
		t.Fatalf("a second seed: %v, want a refusal of a database holding data", err)
	}
}

// A kept scale lab's seed (#1633), against a real database: a second seed
// with keep, on the database the first one seeded and with this run's new
// token hashes, seeds nothing (the component and outpost counts hold), enrolls
// every site outpost with its new hash (the last run's no longer authenticates)
// and says it kept the fleet. Without keep the throwaway refusal stands, and
// with keep at another size the kept fleet is not the plan, so it is refused
// naming --fresh.
func TestLabScaleSeedKeptReEnrollsWithoutReseeding(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	plan := corporateScalePlan(t, 3)
	mint := func() (map[string][]byte, string) {
		t.Helper()
		tokens := map[string][]byte{}
		var outposts []lab.SiteOutpost
		for _, site := range plan.Sites {
			_, hash, _, err := auth.NewBearerToken()
			if err != nil {
				t.Fatal(err)
			}
			name := labscenario.SiteOutpost(site.Name)
			tokens[name] = hash
			outposts = append(outposts, lab.SiteOutpost{Name: name, TokenHash: hex.EncodeToString(hash)})
		}
		return tokens, lab.FormatSiteOutpostTokenHashes(outposts)
	}
	firstTokens, firstHashes := mint()
	firstPushers, firstPusherTokens := scalePusherTokens(t, plan)
	if err := runLabScaleSeed(ctx, &bytes.Buffer{}, "corporate", 3, lab.LoginUser, lab.LoginPassword, firstHashes, firstPusherTokens, scaleSeedFlags{induce: false, keep: true, healthHistory: false}); err != nil {
		t.Fatalf("the first seed, kept: %v", err)
	}
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	counts := func() (int, int) {
		t.Helper()
		cs, err := gw.ListComponents(ctx, all)
		if err != nil {
			t.Fatal(err)
		}
		ns, err := gw.ListOutposts(ctx, all)
		if err != nil {
			t.Fatal(err)
		}
		return len(cs), len(ns)
	}
	components, outposts := counts()

	secondTokens, secondHashes := mint()
	secondPushers, secondPusherTokens := scalePusherTokens(t, plan)
	var out bytes.Buffer
	if err := runLabScaleSeed(ctx, &out, "corporate", 3, lab.LoginUser, lab.LoginPassword, secondHashes, secondPusherTokens, scaleSeedFlags{induce: false, keep: true, healthHistory: false}); err != nil {
		t.Fatalf("the second seed, kept: %v", err)
	}
	res := lab.ParseSeedResult(out.String())
	if !res.Outpost || !strings.Contains(res.Summary, "kept") {
		t.Fatalf("seed result %+v, want the outposts present and the fleet kept", res)
	}
	if c, n := counts(); c != components || n != outposts {
		t.Fatalf("after a kept seed: %d components and %d outposts, want the first run's %d and %d", c, n, components, outposts)
	}
	for name, hash := range secondTokens {
		pr, err := gw.AuthenticateBearer(ctx, hash)
		if err != nil || pr.Outpost == nil || pr.Outpost.Name != name {
			t.Errorf("%s's new token = %+v, %v; want it to authenticate %s", name, pr, err, name)
		}
		if _, err := gw.AuthenticateBearer(ctx, firstTokens[name]); err == nil {
			t.Errorf("%s's last-run token still authenticates", name)
		}
	}
	// Each pusher (#1743) holds this run's token alone, as each outpost does.
	for i, p := range secondPushers {
		hash, _ := hex.DecodeString(p.TokenHash)
		pr, err := gw.AuthenticateBearer(ctx, hash)
		if err != nil || pr.Machine == nil || pr.Machine.Name != p.Name {
			t.Errorf("pusher %s's new token = %+v, %v; want it to authenticate the pusher", p.Name, pr, err)
		}
		old, _ := hex.DecodeString(firstPushers[i].TokenHash)
		if _, err := gw.AuthenticateBearer(ctx, old); err == nil {
			t.Errorf("pusher %s's last-run token still authenticates", p.Name)
		}
	}

	if err := runLabScaleSeed(ctx, &bytes.Buffer{}, "corporate", 3, lab.LoginUser, lab.LoginPassword, secondHashes, secondPusherTokens, scaleSeedFlags{induce: false, keep: false, healthHistory: false}); err == nil ||
		!strings.Contains(err.Error(), "holds data") || !strings.Contains(err.Error(), "--fresh") {
		// The kept volumes outlive a throwaway run, so starting it again
		// throwaway never clears them: the refusal names --fresh.
		t.Fatalf("a throwaway seed on the kept database: %v, want the refusal of a database holding data, naming --fresh", err)
	}
	other := corporateScalePlan(t, 20)
	var otherOutposts []lab.SiteOutpost
	for _, site := range other.Sites {
		otherOutposts = append(otherOutposts, lab.SiteOutpost{Name: labscenario.SiteOutpost(site.Name), TokenHash: "00"})
	}
	_, otherPushers := scalePusherTokens(t, other)
	if err := runLabScaleSeed(ctx, &bytes.Buffer{}, "corporate", 20, lab.LoginUser, lab.LoginPassword,
		lab.FormatSiteOutpostTokenHashes(otherOutposts), otherPushers, scaleSeedFlags{induce: false, keep: true, healthHistory: false}); err == nil || !strings.Contains(err.Error(), "--fresh") {
		t.Fatalf("a kept seed at another size: %v, want a refusal naming --fresh", err)
	}
	// A first run stopped after the fleet was seeded and before its outposts
	// were placed leaves an outpost at no site: a kept run reconciles it
	// (#2932), placing the outpost at its site and seeding nothing twice.
	unplaced, nowhere := labscenario.SiteOutpost(plan.Sites[0].Name), ""
	if _, err := gw.UpdateOutpost(ctx, "", unplaced, storage.OutpostPatch{LocationName: &nowhere}, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := runLabScaleSeed(ctx, &bytes.Buffer{}, "corporate", 3, lab.LoginUser, lab.LoginPassword, secondHashes, secondPusherTokens, scaleSeedFlags{keep: true}); err != nil {
		t.Fatalf("a kept seed with %s at no site: %v, want it reconciled", unplaced, err)
	}
	if n, err := gw.GetOutpost(ctx, unplaced, all); err != nil || n.LocationName == nil || *n.LocationName != plan.Sites[0].Name {
		t.Fatalf("after the reconcile %s sits at %v (%v), want %s", unplaced, n, err, plan.Sites[0].Name)
	}
	if c, n := counts(); c != components || n != outposts {
		t.Fatalf("after the refusal and the reconcile: %d components and %d outposts, want %d and %d", c, n, components, outposts)
	}
}

// A kept learner's lab re-runs cleanly with its scene (#2932, ADR-2863): the
// second run reconciles what the first seeded and adds nothing, and the scene's
// people sign in.
func TestLabScaleSeedKeptWithItsSceneReRunsCleanly(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	plan := corporateScalePlan(t, 20)
	var outposts []lab.SiteOutpost
	for i, site := range plan.Sites {
		outposts = append(outposts, lab.SiteOutpost{Name: labscenario.SiteOutpost(site.Name), TokenHash: fmt.Sprintf("%02d", i)})
	}
	_, tokens := scalePusherTokens(t, plan)
	run := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := runLabScaleSeed(ctx, &out, "corporate", 20, lab.LoginUser, lab.LoginPassword, lab.FormatSiteOutpostTokenHashes(outposts), tokens,
			scaleSeedFlags{keep: true, scene: "training"}); err != nil {
			t.Fatalf("a kept seed with its scene: %v\n%s", err, out.String())
		}
		return out.String()
	}
	run()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	count := func() (int, int) {
		cs, _ := gw.ListComponents(ctx, all)
		es, _ := gw.ListEndpoints(ctx, all)
		return len(cs), len(es)
	}
	c1, e1 := count()
	if out := run(); !strings.Contains(out, "kept") {
		t.Errorf("the second run's report %q does not say it kept the fleet", out)
	}
	if c2, e2 := count(); c2 != c1 || e2 != e1 {
		t.Fatalf("a re-run changed the fleet: %d components and %d endpoints, then %d and %d", c1, e1, c2, e2)
	}
	if _, err := gw.ResolveUsername(ctx, "viewer-hq"); err != nil {
		t.Fatalf("the scene's viewer-hq: %v", err)
	}
}

// A scale lab takes the dev lab's capture options (#2932): with no outpost it
// wires nothing, the scene's faults landing as readings, and enrolls only the
// headquarters' outpost, silent (#2934); it
// sets the report window, lands platform history and configures single
// sign-on when asked.
func TestLabScaleSeedTakesTheDevLabsOptions(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	var out bytes.Buffer
	if err := runLabScaleSeed(ctx, &out, "corporate", 20, lab.LoginUser, lab.LoginPassword, "", nil,
		scaleSeedFlags{noOutpost: true, scene: "training", platformHistory: true, sso: true, reportSeconds: 10}); err != nil {
		t.Fatalf("a scale seed with no outpost: %v\n%s", err, out.String())
	}
	if res := lab.ParseSeedResult(out.String()); res.Outpost {
		t.Fatalf("seed result %+v, want no outpost present", res)
	}
	gw, _, err := openLabDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	all := scope.Set{All: true}
	// The headquarters' outpost is enrolled, claimed and placed with no process
	// behind it (#2934), as the retired dev fleet's edge-hq was, so the server's
	// check-in timer ages it and outpost-silent raises on it.
	ns, err := gw.ListOutposts(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 1 || ns[0].Name != labscenario.SiteOutpost("hq") || !ns[0].Enrolled || ns[0].EnrolledAt == nil {
		t.Fatalf("a lab with no outpost holds %+v, want only the headquarters' outpost, enrolled and claimed", ns)
	}
	if loc := ns[0].LocationName; loc == nil || *loc != "hq" {
		t.Errorf("the silent outpost sits at %v, want its site hq", loc)
	}
	if cs, err := gw.OutpostCheckins(ctx); err != nil || len(cs) != 1 || cs[0].Outpost != ns[0].Name {
		t.Errorf("the check-in timer reads %+v (%v), want the silent outpost", cs, err)
	}
	if es, _ := gw.ListEndpoints(ctx, all); len(es) > 1 {
		t.Errorf("a lab with no outpost holds %d endpoints, want at most the meeting platform's webhook", len(es))
	}
	dsp, err := gw.GetComponent(ctx, "hq-auditorium-1-dsp-1", all)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := gw.ListPropertySeries(ctx, "component", dsp.ID, "endpoint-reachable", 0, 1); err != nil || len(got) != 1 {
		t.Errorf("the DSP's fault reading: %v %v", got, err)
	}
	if s, err := gw.CollectionSettings(ctx); err != nil || s.ReportSeconds != 10 {
		t.Errorf("collection.report_seconds = %+v %v, want 10", s, err)
	}
	if p, err := gw.SSOProvider(ctx, storage.SSOProviderDefault); err != nil || p == nil || p.Issuer != lab.DexIssuer {
		t.Errorf("single sign-on: %+v %v, want the lab's Dex", p, err)
	}
	server, err := gw.EnsureServerComponent(ctx, lab.ServerName)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := gw.ListMetricSeries(ctx, "component", server, devseed.PlatformHistoryKeys()[0], 0, 10); err != nil || len(got) == 0 {
		t.Errorf("platform history: %d samples (%v), want an hour's", len(got), err)
	}
}

// scalePusherTokens mints a token for each pusher the plan declares, as a
// scale lab's run does, and returns them as the seed reads them.
func scalePusherTokens(t *testing.T, plan *labscenario.Plan) ([]lab.Pusher, map[string]lab.PusherToken) {
	t.Helper()
	minted, err := scaleLabPushers(plan, auth.NewBearerToken)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := lab.ParsePusherTokens(lab.FormatPusherTokens(minted))
	if err != nil {
		t.Fatal(err)
	}
	return minted, tokens
}

func corporateScalePlan(t *testing.T, systems int) *labscenario.Plan {
	t.Helper()
	m, err := labscenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := labscenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	p, err := labscenario.Resolve(m, cat, systems)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A scale lab seeded with the induced refusal (#1698) says which device
// answers the unregistered key and through which driver, and the key is gone
// from the catalog when the seed ends; a seeded fleet's lab seed refuses the
// knob, before it touches a database.
func TestLabScaleSeedInducesAnUnregisteredKeyWhenAsked(t *testing.T) {
	ctx := context.Background()
	root := newRoot("test", "")
	var refusal strings.Builder
	root.SetOut(&refusal)
	root.SetErr(&refusal)
	root.SetArgs([]string{"lab", "seed", "--scenario", "empty", "--induce-unregistered"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "--systems") {
		t.Fatalf("lab seed --induce-unregistered without --systems = %v, want a refusal naming --systems", err)
	}

	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	var outposts []lab.SiteOutpost
	induced := corporateScalePlan(t, 3)
	_, pushers := scalePusherTokens(t, induced)
	for _, site := range induced.Sites {
		_, hash, _, err := auth.NewBearerToken()
		if err != nil {
			t.Fatal(err)
		}
		outposts = append(outposts, lab.SiteOutpost{Name: labscenario.SiteOutpost(site.Name), TokenHash: hex.EncodeToString(hash)})
	}
	var out bytes.Buffer
	if err := runLabScaleSeed(ctx, &out, "corporate", 3, lab.LoginUser, lab.LoginPassword, lab.FormatSiteOutpostTokenHashes(outposts), pushers, scaleSeedFlags{induce: true, keep: false, healthHistory: false}); err != nil {
		t.Fatalf("lab seed --systems 3 --induce-unregistered: %v", err)
	}
	res := lab.ParseSeedResult(out.String())
	if !strings.Contains(res.Summary, "refused-unregistered") || !strings.Contains(res.Summary, devseed.InducedKey) {
		t.Fatalf("seed summary %q, want the induced refusal named", res.Summary)
	}
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if _, err := gw.GetPropertyType(ctx, devseed.InducedKey); !errors.Is(err, storage.ErrPropertyTypeNotFound) {
		t.Errorf("the induced key after the seed: %v, want it unregistered", err)
	}
}

// The lab's model key reaches the server as an env secret now (#2223), so a
// lab seeded before that sealed it: the seed drops that stored lab key and the
// assistant settings naming it, so the env secret of the same name does not
// fail the server's boot and the env layer shows through. An operator's own
// key_secret is left alone.
func TestLabSeedDropsTheStoredLabKey(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	seed := func() {
		t.Helper()
		var out bytes.Buffer
		if err := runLabSeed(ctx, &out, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, false, false); err != nil {
			t.Fatalf("lab seed: %v", err)
		}
	}
	seed()
	gw, _, err := openLabDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	// What a lab seeded before #2223 left behind.
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: lab.OmnibotKeySecret, SecretType: "api-key", OwnerKind: "platform",
		Fields: map[string]string{"key": "old-key"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "assistant", map[string]any{"provider": "openai", "key_secret": lab.OmnibotKeySecret}); err != nil {
		t.Fatal(err)
	}
	gw.Close()

	seed()
	gw, _, err = openLabDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := gw.OmnibotModel(ctx); err != nil || m != nil {
		t.Fatalf("after the seed: model = %+v, %v, want none, so the env layer or the recording answers", m, err)
	}
	secrets, err := gw.ListSecrets(ctx, all, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range secrets {
		if s.Name == lab.OmnibotKeySecret {
			t.Errorf("the stored lab key %s is still there, want it gone", s.Name)
		}
	}
	// An operator's own key is theirs.
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "my-key", SecretType: "api-key", OwnerKind: "platform",
		Fields: map[string]string{"key": "mine"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.MergePatchSettingBinding(ctx, "", "platform", "assistant", map[string]any{"provider": "openai", "key_secret": "my-key"}); err != nil {
		t.Fatal(err)
	}
	gw.Close()
	seed()
	gw, _, err = openLabDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if m, err := gw.OmnibotModel(ctx); err != nil || m == nil || m.Key != "mine" {
		t.Fatalf("an operator's own key after the seed: model = %+v, %v", m, err)
	}
}

// A health storyline that names rooms a lab of this size has not is refused
// before the database is touched (#2728): a small corporate lab has no
// headquarters boardroom for the storyline to land on.
func TestLabScaleSeedRefusesAStorylineItsPlanCannotHold(t *testing.T) {
	err := runLabScaleSeed(context.Background(), &bytes.Buffer{}, "corporate", 3, lab.LoginUser, lab.LoginPassword, "", nil, scaleSeedFlags{induce: false, keep: false, healthHistory: true})
	if err == nil || !strings.Contains(err.Error(), "hq-mr86-1") {
		t.Fatalf("a 3-system lab with --health-history: %v, want a refusal naming the storyline's missing rooms", err)
	}
}

// A scale lab's seed leaves each site outpost's world file for its simulator
// (#2773): resolved from the scenario at the lab's size, one per site, each
// the world the pure plan-to-world function gives, loadable by the simulator.
func TestLabScaleSeedWritesEachSiteOutpostsWorldFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "world")
	if err := writeLabWorlds("corporate", 20, false, dir); err != nil {
		t.Fatal(err)
	}
	plan := corporateScalePlan(t, 20)
	m, err := labscenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := labscenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	want, err := labscenario.SiteWorlds(m, cat, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, site := range plan.Sites {
		outpost := labscenario.SiteOutpost(site.Name)
		got, err := world.Load(filepath.Join(dir, outpost+".json"))
		if err != nil {
			t.Fatal(err)
		}
		a, _ := got.Marshal()
		b, _ := want[outpost].Marshal()
		if string(a) != string(b) {
			t.Errorf("%s's world file is not the plan's world", outpost)
		}
	}
	if err := writeLabWorlds("no-such-scenario", 20, false, dir); err == nil {
		t.Error("an unknown scenario wrote worlds")
	}
}

// A learner's lab kept at another size holds a fleet that is not the default
// plan's: the default lab's seed refuses it rather than lay the plan over it,
// and says how to keep using it or start over, naming that lab's own scenario
// and size (#2933, #2987), never the retired dev fleet.
func TestLabScaleSeedRefusesALabKeptAtAnotherSize(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	seed := func(systems int, keep bool) error {
		plan := corporateScalePlan(t, systems)
		var outposts []lab.SiteOutpost
		for i, site := range plan.Sites {
			outposts = append(outposts, lab.SiteOutpost{Name: labscenario.SiteOutpost(site.Name), TokenHash: fmt.Sprintf("%02d", i)})
		}
		_, tokens := scalePusherTokens(t, plan)
		return runLabScaleSeed(ctx, io.Discard, lab.DefaultScenario, systems, lab.LoginUser, lab.LoginPassword, lab.FormatSiteOutpostTokenHashes(outposts), tokens,
			scaleSeedFlags{keep: keep, noOutpost: false})
	}
	if err := seed(3, false); err != nil {
		t.Fatalf("the first lab's seed: %v", err)
	}
	err := seed(lab.DefaultSystems, true)
	if err == nil || strings.Contains(err.Error(), "--scenario dev") || !strings.Contains(err.Error(), "--fresh") {
		t.Fatalf("the default lab's seed over a lab kept at 3 systems = %v, want a refusal naming --fresh and not --scenario dev", err)
	}
}

// A kept lab that recorded the plan it was seeded with (#2938) is refused at
// another size with a hint naming that lab's own scenario and size and
// --fresh, never the retired dev fleet (#2987).
func TestKeptScaleLabRefusalNamesItsOwnScenario(t *testing.T) {
	plan := corporateScalePlan(t, 20)
	recorded := storage.LabPlan{Scenario: "corporate", Systems: 30}
	err := checkKeptScaleLab(context.Background(), nil, plan, nil, recorded, "lab seed", "start over with --fresh")
	if err == nil {
		t.Fatal("a lab kept at another size was not refused")
	}
	msg := err.Error()
	for _, want := range []string{"--scenario corporate --systems 30", "--fresh"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal %q does not name %q", msg, want)
		}
	}
	if strings.Contains(msg, "--scenario dev") {
		t.Errorf("refusal %q names --scenario dev", msg)
	}
}

// Every system the default world seeds has a place, but the platform system
// (#2989): the reserved system that holds Omniglass's own parts is placed
// nowhere by design and cannot be moved, which is why Explore does not count
// it as one an operator should place (web/src/lib/outline.ts). Any other
// system the world seeds with no place would show under "Not placed" on
// the default lab.
func TestLabScaleSeedPlacesEverySystem(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	var out bytes.Buffer
	if err := runLabScaleSeed(ctx, &out, lab.DefaultScenario, lab.DefaultSystems, lab.LoginUser, lab.LoginPassword, "", nil,
		scaleSeedFlags{noOutpost: true, scene: lab.DefaultScene, platformHistory: true}); err != nil {
		t.Fatalf("the default lab's seed: %v\n%s", err, out.String())
	}
	gw, _, err := openLabDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	systems, err := gw.ListSystems(ctx, scope.Set{All: true})
	if err != nil {
		t.Fatal(err)
	}
	platform := false
	for _, s := range systems {
		if s.Name == storage.PlatformSystemName {
			platform = true
			continue
		}
		if s.LocationName == nil {
			t.Errorf("the default lab's system %s has no place", s.Name)
		}
	}
	if !platform {
		t.Errorf("the default lab holds no %s system, so this test no longer pins which system is placed nowhere", storage.PlatformSystemName)
	}
}

// A volume kept with the retired hand-seeded dev fleet (#2935) is refused,
// naming --fresh, whichever way the lab is started: the default lab, a sized
// corporate lab, or empty. The dev fleet left no plan record on the lab, so
// the world would otherwise be laid over it (or, for empty, come up as an
// "empty" install holding the old fleet). Its marker is the dev-only user
// tech-east, which no world seeds.
func TestAKeptDevFleetVolumeIsRefusedNamingFresh(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OMNIGLASS_DSN", storagetest.NewDSN(t))
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	// A marked lab holding the old fleet: an empty lab's first run, then the
	// dev fleet's own user.
	if err := runLabSeed(ctx, io.Discard, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, false, false); err != nil {
		t.Fatalf("the first empty lab: %v", err)
	}
	gw, _, err := openLabDB(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreatePerson(ctx, "", storage.PersonSpec{Username: "tech-east"}, all); err != nil {
		t.Fatal(err)
	}
	// A person's own user of that name is not the fleet: with no system beside the
	// platform one, the lab is not refused.
	if err := refuseRetiredDevFleet(ctx, gw, "lab seed", "start over"); err != nil {
		t.Errorf("a user named tech-east with no fleet was taken for the dev fleet: %v", err)
	}
	if _, err := gw.CreateSystem(ctx, "", storage.SystemSpec{Name: "boardroom-a-av"}, all, all, all); err != nil {
		t.Fatal(err)
	}
	gw.Close()

	scaleSeed := func(systems int) error {
		plan := corporateScalePlan(t, systems)
		var outposts []lab.SiteOutpost
		for i, site := range plan.Sites {
			outposts = append(outposts, lab.SiteOutpost{Name: labscenario.SiteOutpost(site.Name), TokenHash: fmt.Sprintf("%02d", i)})
		}
		_, tokens := scalePusherTokens(t, plan)
		return runLabScaleSeed(ctx, io.Discard, lab.DefaultScenario, systems, lab.LoginUser, lab.LoginPassword, lab.FormatSiteOutpostTokenHashes(outposts), tokens,
			scaleSeedFlags{keep: true, noOutpost: false})
	}
	for _, c := range []struct {
		name string
		run  func() error
	}{
		{"lab run (the default world)", func() error { return scaleSeed(lab.DefaultSystems) }},
		{"lab run --scenario corporate --systems 30", func() error { return scaleSeed(30) }},
		{"seed-dev --scenario empty", func() error {
			return runSeedDev(ctx, io.Discard, seedDevFlags{scenario: lab.EmptyScenario})
		}},
		{"lab run --scenario empty", func() error {
			return runLabSeed(ctx, io.Discard, lab.OutpostName, lab.LoginUser, lab.LoginPassword, "", true, 0, false, false, false, false)
		}},
	} {
		name, run := c.name, c.run
		err := run()
		startOver := "--fresh"
		if strings.HasPrefix(name, "seed-dev") {
			startOver = "seed an empty database" // seed-dev has no --fresh; it says how to start over
		}
		if err == nil || !strings.Contains(err.Error(), startOver) || !strings.Contains(err.Error(), "dev fleet") {
			t.Errorf("%s over a kept dev fleet = %v, want a refusal naming the dev fleet and how to start over", name, err)
		}
	}
}

// A lab kept from a build that did not declare a pusher yet holds no user for
// it (#2194, ported to the world in #2935). The next run must seed it, not skip
// it: the emulator pushes with the token minted for this run, and a token no
// stored credential matches is a 401 on every push. After the kept seed the
// run's token authenticates the pusher.
func TestKeptWorldLabSeedsThePusherItLacks(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	t.Setenv("OMNIGLASS_DSN", dsn)
	t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
	plan := corporateScalePlan(t, lab.DefaultSystems)
	seed := func(keep bool) []lab.Pusher {
		t.Helper()
		var outposts []lab.SiteOutpost
		for i, site := range plan.Sites {
			outposts = append(outposts, lab.SiteOutpost{Name: labscenario.SiteOutpost(site.Name), TokenHash: fmt.Sprintf("%02d", i)})
		}
		minted, tokens := scalePusherTokens(t, plan)
		if err := runLabScaleSeed(ctx, io.Discard, lab.DefaultScenario, lab.DefaultSystems, lab.LoginUser, lab.LoginPassword,
			lab.FormatSiteOutpostTokenHashes(outposts), tokens, scaleSeedFlags{keep: keep, noOutpost: false, scene: lab.DefaultScene}); err != nil {
			t.Fatalf("lab seed (keep %v): %v", keep, err)
		}
		return minted
	}
	first := seed(false)
	if len(first) == 0 {
		t.Fatal("the default world declares no pusher; there is nothing to lose")
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	name := first[0].Name
	if _, err := conn.Exec(ctx, `delete from users where id = (select user_id from machine where name = $1)`, name); err != nil {
		t.Fatalf("make the lab predate the pusher: %v", err)
	}
	second := seed(true)
	var hash []byte
	for _, p := range second {
		if p.Name == name {
			hash, _ = hex.DecodeString(p.TokenHash)
		}
	}
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if pr, err := gw.AuthenticateBearer(ctx, hash); err != nil || pr.Machine == nil || pr.Machine.Name != name {
		t.Fatalf("this run's token = %+v, %v; want it to authenticate the pusher %s", pr, err, name)
	}
}

// The sandbox and lab run seed the same named scenario to the same fleet
// (#3945): the same places, systems, components, endpoints and addresses, the
// same people and rules, and the same number of rows in every table. Only who
// collects differs: one outpost serves every site, so every site is bound to it
// and it alone is enrolled.
func TestOneOutpostSeedsTheSameFleetAsAnOutpostPerSite(t *testing.T) {
	ctx := context.Background()
	const systems = 20
	plan := corporateScalePlan(t, systems)
	minted, err := scaleLabPushers(plan, auth.NewBearerToken)
	if err != nil {
		t.Fatal(err)
	}
	pushers, err := lab.ParsePusherTokens(lab.FormatPusherTokens(minted))
	if err != nil {
		t.Fatal(err)
	}
	seeded := func(one bool) *pgx.Conn {
		t.Helper()
		dsn := storagetest.NewDSN(t)
		t.Setenv("OMNIGLASS_DSN", dsn)
		t.Setenv("OMNIGLASS_DATA_DIR", t.TempDir())
		var outposts []lab.SiteOutpost
		for _, name := range slices.Compact(servingOutposts(plan, one)) {
			_, hash, _, err := auth.NewBearerToken()
			if err != nil {
				t.Fatal(err)
			}
			outposts = append(outposts, lab.SiteOutpost{Name: name, TokenHash: hex.EncodeToString(hash)})
		}
		if err := runLabScaleSeed(ctx, io.Discard, "corporate", systems, lab.LoginUser, lab.LoginPassword,
			lab.FormatSiteOutpostTokenHashes(outposts), pushers, scaleSeedFlags{scene: lab.DefaultScene, oneOutpost: one}); err != nil {
			t.Fatalf("lab seed (one outpost %v): %v", one, err)
		}
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(context.Background()) })
		return c
	}
	strs := func(c *pgx.Conn, sql string) []string {
		t.Helper()
		rows, err := c.Query(ctx, sql)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	perSite, one := seeded(false), seeded(true)
	// What the fleet is, by name.
	for what, sql := range map[string]string{
		"places":     `select name || ' ' || coalesce(label, '') from location order by 1`,
		"systems":    `select s.name || ' in ' || coalesce(l.name, '') from system s left join location l on l.id = s.location_id order by 1`,
		"components": `select c.name || ' in ' || coalesce(l.name, '') from component c left join location l on l.id = c.location_id order by 1`,
		"outposts":   `select o.name || ' in ' || coalesce(l.name, '') from outpost o left join location l on l.id = o.location_id order by 1`,
		"people":     `select username from person order by 1`,
	} {
		a, b := strs(perSite, sql), strs(one, sql)
		if len(a) == 0 {
			t.Errorf("%s: the seed laid down none, so this compares nothing", what)
		}
		if !slices.Equal(a, b) {
			t.Errorf("%s differ:\n an outpost per site: %v\n one outpost: %v", what, a, b)
		}
	}
	// And how much of everything else there is, in every table.
	counts := func(c *pgx.Conn) map[string]string {
		out := map[string]string{}
		for _, tbl := range strs(c, `select format('%I.%I', schemaname, tablename) from pg_tables where schemaname not in ('pg_catalog', 'information_schema') order by 1`) {
			out[tbl] = strs(c, "select count(*)::text from "+tbl)[0]
		}
		return out
	}
	a, b := counts(perSite), counts(one)
	// The other sites' outposts are in the fleet but never enrolled, so their
	// enrollment tokens, and the audit rows of minting them, are all that is missing.
	unenrolled := len(plan.Sites) - 1
	for _, tbl := range []string{"public.credential", "public.audit_log"} {
		n, err := strconv.Atoi(b[tbl])
		if err != nil {
			t.Fatal(err)
		}
		b[tbl] = strconv.Itoa(n + unenrolled)
	}
	for tbl, n := range a {
		if b[tbl] != n {
			t.Errorf("table %s: %s rows with an outpost per site, %s with one outpost", tbl, n, b[tbl])
		}
	}
	// Every site is served by the one outpost.
	bound := strs(one, `select distinct o.name from outpost_binding b join outpost o on o.user_id = b.outpost_id`)
	if want := []string{servingOutposts(plan, true)[0]}; !slices.Equal(bound, want) {
		t.Errorf("the sites are bound to %v, want every one to %v", bound, want)
	}
}
