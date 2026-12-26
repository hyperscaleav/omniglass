package lab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeEngine is an in-memory Docker: what the runner created, removed and
// ran. It is a checkpoint for the runner's logic (order, teardown, reap); the
// integration test against a real daemon closes it.
type fakeEngine struct {
	mu         sync.Mutex
	containers map[string]Resource
	states     map[string]ContainerState
	networks   map[string]Resource
	volumes    map[string]Resource
	images     map[string]map[string]string
	// imageIDs is the ID each reference resolves to; a reference with none
	// resolves to "sha256:<ref>".
	imageIDs map[string]string
	// retag re-points a reference right after the first time it is
	// resolved, as another checkout's make does to omniglass:dev.
	retag map[string]retagTo
	// ran is the image each service's container was created from.
	ran      map[string]string
	created  []string
	seedExit int
	seedLog  string
	// logs is what each other service has logged, by service.
	logs      map[string]string
	published string
	nextID    int
	host      HostResources
	// hostReads counts each read of the host's resources.
	hostReads int
	// cmds is each service's command as it was run.
	cmds map[string][]string
	// seedHangs makes the seed run until its context ends.
	seedHangs bool
	// pullErrs are the errors the next pulls return, one each, before a pull
	// succeeds (a registry's rate limit, #2020).
	pullErrs []error
	pulls    map[string]int
	// stdin is what an attached container was written, and took the image and
	// path a file was read from.
	stdin fakeStdin
	took  string
}

const fakeBinary = "the binary being tried"

// fakeStdin is an attached container's stdin.
type fakeStdin struct {
	bytes.Buffer
	closed bool
}

func (s *fakeStdin) Close() error { s.closed = true; return nil }

// retagTo is the image a reference is re-pointed to.
type retagTo struct {
	id     string
	labels map[string]string
}

func newFakeEngine(published string) *fakeEngine {
	return &fakeEngine{
		imageIDs: map[string]string{}, retag: map[string]retagTo{}, ran: map[string]string{},
		containers: map[string]Resource{}, states: map[string]ContainerState{},
		networks: map[string]Resource{}, volumes: map[string]Resource{},
		images: map[string]map[string]string{
			DevImageFor("abc123"): {VersionLabel: "abc123"},
			PostgresImage:         {},
		},
		seedLog:   FormatSeedResult(SeedResult{Outpost: true, Summary: "the dev fleet, seeded on this lab's first run"}),
		published: published,
		host:      HostResources{MemBytes: 32 << 30, CPUs: 12},
	}
}

func matches(l, want map[string]string) bool {
	for k, v := range want {
		if l[k] != v {
			return false
		}
	}
	return true
}

func (f *fakeEngine) Ping(context.Context) (EngineInfo, error) {
	return EngineInfo{APIVersion: "1.56"}, nil
}
func (f *fakeEngine) Resources(context.Context) (HostResources, error) {
	f.hostReads++
	return f.host, nil
}
func (f *fakeEngine) InspectImage(_ context.Context, ref string) (ImageInfo, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.images[ref]
	id := f.imageIDs[ref]
	if id == "" {
		id = "sha256:" + ref
	}
	if to, moved := f.retag[ref]; moved {
		delete(f.retag, ref)
		f.imageIDs[ref], f.images[ref] = to.id, to.labels
	}
	return ImageInfo{ID: id, Labels: l}, ok, nil
}
func (f *fakeEngine) PullImage(_ context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pulls == nil {
		f.pulls = map[string]int{}
	}
	f.pulls[ref]++
	if len(f.pullErrs) > 0 {
		err := f.pullErrs[0]
		f.pullErrs = f.pullErrs[1:]
		return err
	}
	f.images[ref] = map[string]string{}
	return nil
}
func (f *fakeEngine) CreateNetwork(_ context.Context, n Network) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.networks[n.Name] = Resource{ID: n.Name, Name: n.Name, Labels: n.Labels}
	f.created = append(f.created, "network "+n.Name)
	return n.Name, nil
}
func (f *fakeEngine) RemoveNetwork(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.networks, name)
	return nil
}
func (f *fakeEngine) list(m map[string]Resource, labels map[string]string) []Resource {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Resource
	for _, r := range m {
		if matches(r.Labels, labels) {
			out = append(out, r)
		}
	}
	return out
}
func (f *fakeEngine) Networks(_ context.Context, labels map[string]string) ([]Resource, error) {
	return f.list(f.networks, labels), nil
}
func (f *fakeEngine) CreateVolume(_ context.Context, name string, labels map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.volumes[name]; !ok {
		f.volumes[name] = Resource{ID: name, Name: name, Labels: labels}
	}
	return nil
}
func (f *fakeEngine) RemoveVolume(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.volumes, name)
	return nil
}
func (f *fakeEngine) Volumes(_ context.Context, labels map[string]string) ([]Resource, error) {
	return f.list(f.volumes, labels), nil
}
func (f *fakeEngine) RunContainer(_ context.Context, svc Service, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := fmt.Sprintf("c%d", f.nextID)
	f.containers[id] = Resource{ID: id, Name: svc.Container, Labels: svc.Labels}
	f.ran[svc.Name] = svc.Image
	st := ContainerState{Running: true, Status: "running", Published: map[int]string{}}
	switch svc.Name {
	case "db", DexService:
		st.Health = "healthy"
	case "seed":
		st = ContainerState{Status: "exited", ExitCode: f.seedExit}
	case "server", "relay":
		st.Published[consolePort] = f.published
	}
	f.states[id] = st
	f.created = append(f.created, "container "+svc.Name)
	if f.cmds == nil {
		f.cmds = map[string][]string{}
	}
	f.cmds[svc.Name] = svc.Cmd
	return id, nil
}
func (f *fakeEngine) RunAttached(ctx context.Context, svc Service, net string) (string, io.WriteCloser, error) {
	id, err := f.RunContainer(ctx, svc, net)
	return id, &f.stdin, err
}
func (f *fakeEngine) ImageFile(_ context.Context, image, path string, _ map[string]string) (int64, io.ReadCloser, error) {
	f.took = image + " " + path
	return int64(len(fakeBinary)), io.NopCloser(strings.NewReader(fakeBinary)), nil
}
func (f *fakeEngine) Inspect(_ context.Context, id string) (ContainerState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.states[id]
	if !ok {
		return ContainerState{}, errors.New("no such container")
	}
	return st, nil
}
func (f *fakeEngine) Wait(ctx context.Context, id string) (int, error) {
	if f.seedHangs {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states[id].ExitCode, nil
}
func (f *fakeEngine) Logs(_ context.Context, id string, _ int) (string, error) {
	service := f.containers[id].Labels[LabelComposeService]
	if service == "seed" {
		return f.seedLog, nil
	}
	return f.logs[service], nil
}
func (f *fakeEngine) StopAndRemove(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.containers, id)
	delete(f.states, id)
	return nil
}
func (f *fakeEngine) Containers(_ context.Context, labels map[string]string) ([]Resource, error) {
	return f.list(f.containers, labels), nil
}

// fakeServer is the lab's API as readiness reads it: healthy, the login
// works, the simulator serves one component, and its endpoints read up but
// the planted one.
func fakeServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "og_session", Value: "s", Path: "/"})
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/v1/outposts/edge-hq/simulation", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"connected":true,"devices":[{"component_id":"c-1","status":"running"}]}`)
	})
	mux.HandleFunc("GET /api/v1/components/c-1/reachability", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"endpoints":[{"label":"","reachability":{"value":"up"}},{"label":"Panel SNMP","reachability":{"value":"down"}},{"label":"Hooks","webhook":{"path":"/x"},"reachability":null}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// testAlive is a host whose live processes are 42 (started at "t42") and 77
// (at "t77"); an empty start asks about the pid alone.
func testAlive(pid int, start string) bool {
	live := map[int]string{42: "t42", 77: "t77"}
	got, ok := live[pid]
	return ok && (start == "" || start == got)
}

func testRunner(eng Engine, out io.Writer) *Runner {
	return &Runner{
		Engine: eng, Out: out, Host: "box",
		Alive:    testAlive,
		PortFree: func(string, int) error { return nil },
		HTTP:     &http.Client{Timeout: 2 * time.Second},
		Poll:     10 * time.Millisecond, ReadyTimeout: 2 * time.Second,
	}
}

func testConfig() Config {
	o := testOptions()
	o.Owner = Owner{Host: "box", PID: 42, Start: "t42"}
	choice, _ := SelectImage("abc123", "", "")
	o.Image = choice.Ref
	return Config{Options: o, Image: choice, PlantedFaults: []string{"Panel SNMP"}}
}

func TestRunBringsTheLabUpAndReportsTheConsole(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	var out bytes.Buffer
	lab, err := testRunner(eng, &out).Run(context.Background(), testConfig())
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if lab.BaseURL != srv.URL || !strings.HasSuffix(lab.ConsoleURL, "/web") {
		t.Fatalf("base %q console %q", lab.BaseURL, lab.ConsoleURL)
	}
	want := []string{"network omniglass-lab_default", "container db", "container seed", "container server", "container outpost"}
	if strings.Join(eng.created, ",") != strings.Join(want, ",") {
		t.Fatalf("created %v, want %v", eng.created, want)
	}
	if len(eng.containers) != 3 {
		t.Fatalf("%d containers left running, want db, server and outpost (the seed is removed once it is done)", len(eng.containers))
	}
	for _, line := range []string{"1 of 1 simulated endpoints up", "1 broken on purpose", "the login dev / dev works"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("status lacks %q:\n%s", line, out.String())
		}
	}
}

// A lab with SSO (#2362) pulls Dex, starts it once the database is up and
// before the seed configures single sign-on against it, runs it from its own
// image, and keeps it running with the rest.
func TestRunStartsTheIdentityProviderBeforeTheSeed(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	cfg := testConfig()
	cfg.Options.SSO, cfg.Options.Ephemeral, cfg.Options.Project = true, true, "walk-1"
	var out bytes.Buffer
	if _, err := testRunner(eng, &out).Run(context.Background(), cfg); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	want := []string{"network walk-1_default", "container db", "container dex", "container seed", "container server", "container outpost"}
	if strings.Join(eng.created, ",") != strings.Join(want, ",") {
		t.Fatalf("created %v, want %v", eng.created, want)
	}
	if _, pulled := eng.images[DexImage]; !pulled || eng.ran[DexService] != DexImage {
		t.Fatalf("Dex pulled %v, ran %q, want %s", pulled, eng.ran[DexService], DexImage)
	}
	if !slices.Contains(eng.cmds["seed"], "--sso") || !strings.Contains(out.String(), DexIssuer) {
		t.Fatalf("seed %v, status:\n%s; want the seed told to configure sso and the status naming Dex", eng.cmds["seed"], out.String())
	}
}

// Every container the run's image runs is created from the image ID that
// preflight checked, not from the tag (#1422): another checkout's make
// re-pointing omniglass:dev between the check and the create cannot put a
// foreign build under the lab.
func TestRunCreatesTheImageContainersFromTheCheckedImageID(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	cfg := testConfig()
	tag := cfg.Image.Ref
	checked := "sha256:own-build"
	eng.imageIDs[tag] = checked
	// The tag moves to another build the moment preflight has read it.
	eng.retag[tag] = retagTo{id: "sha256:foreign-build", labels: map[string]string{VersionLabel: "0ther"}}
	var out bytes.Buffer
	if _, err := testRunner(eng, &out).Run(context.Background(), cfg); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, svc := range []string{"seed", "server", "outpost"} {
		if got := eng.ran[svc]; got != checked {
			t.Errorf("the %s container was created from %q, want the checked image ID %q", svc, got, checked)
		}
	}
	if got := eng.ran["db"]; got != PostgresImage {
		t.Errorf("the database ran %q, want %q", got, PostgresImage)
	}
}

// A scale lab's outpost for every site is created from that same ID.
func TestScaleRunCreatesEverySiteOutpostFromTheCheckedImageID(t *testing.T) {
	srv := scaleServer(t, testSites, nil, nil)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	cfg := scaleConfig()
	checked := "sha256:own-build"
	eng.imageIDs[cfg.Image.Ref] = checked
	eng.retag[cfg.Image.Ref] = retagTo{id: "sha256:foreign-build", labels: map[string]string{VersionLabel: "0ther"}}
	var out bytes.Buffer
	if _, err := testRunner(eng, &out).Run(context.Background(), cfg); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, svc := range []string{"seed", "server", "edge-hq", "edge-branch-01"} {
		if got := eng.ran[svc]; got != checked {
			t.Errorf("the %s container was created from %q, want the checked image ID %q", svc, got, checked)
		}
	}
}

// A release image is pulled first; its containers are then created from the
// ID the pull produced.
func TestRunCreatesAPulledImageFromItsID(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	cfg := testConfig()
	var err error
	if cfg.Image, err = SelectImage("1.2.3", testDigest, ""); err != nil {
		t.Fatal(err)
	}
	cfg.Options.Image = cfg.Image.Ref
	eng.imageIDs[cfg.Image.Ref] = "sha256:released"
	var out bytes.Buffer
	if _, err := testRunner(eng, &out).Run(context.Background(), cfg); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := eng.ran["server"]; got != "sha256:released" {
		t.Fatalf("the server was created from %q, want the pulled image's ID", got)
	}
}

// A demo run builds the omniglass image and pulls Postgres once and loads both
// into every record job (#2020): a lab that finds both images already local
// pulls and builds nothing, so a hundred labs never ask Docker Hub.
func TestRunPullsNothingWhenTheImagesAreAlreadyLoaded(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	cfg := testConfig()
	eng.images[cfg.Image.Ref] = map[string]string{VersionLabel: "abc123"}
	eng.images[PostgresImage] = map[string]string{}
	var out bytes.Buffer
	if _, err := testRunner(eng, &out).Run(context.Background(), cfg); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(eng.pulls) != 0 {
		t.Fatalf("pulled %v with both images already loaded, want no pull", eng.pulls)
	}
	if strings.Contains(out.String(), "pulling") {
		t.Fatalf("the lab announced a pull:\n%s", out.String())
	}
}

// A rate limited pull of the lab's Postgres is retried, not fatal (#2020): the
// nightly demo run starts a hundred labs at once against Docker Hub's anonymous
// limit.
func TestRunRetriesARateLimitedPostgresPull(t *testing.T) {
	fastBackoff(t)
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	delete(eng.images, PostgresImage)
	eng.pullErrs = []error{errTooMany, errTooMany}
	var out bytes.Buffer
	if _, err := testRunner(eng, &out).Run(context.Background(), testConfig()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := eng.pulls[PostgresImage]; got != 3 {
		t.Fatalf("%d pulls of %s, want 3 (two rate limited, then one that works)", got, PostgresImage)
	}
	if !strings.Contains(out.String(), "rate limited by its registry; retrying") {
		t.Fatalf("the retries were not announced:\n%s", out.String())
	}
}

// A pull the registry keeps refusing fails the lab naming a registry limit, so
// a caller reports infrastructure and not a broken demo.
func TestRunNamesARegistryLimitWhenPullRetriesRunOut(t *testing.T) {
	fastBackoff(t)
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	delete(eng.images, PostgresImage)
	for range 10 {
		eng.pullErrs = append(eng.pullErrs, errTooMany)
	}
	var out bytes.Buffer
	_, err := testRunner(eng, &out).Run(context.Background(), testConfig())
	if !errors.Is(err, ErrRegistryLimit) {
		t.Fatalf("err %v, want a registry limit\n%s", err, out.String())
	}
}

// Holding, the lab stays up until its context ends; then every container
// and the network go, and the volumes stay.
func TestRunHoldsUntilStoppedThenTearsDownKeepingTheData(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	var out syncBuffer
	cfg := testConfig()
	cfg.Hold = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := testRunner(eng, &out).Run(ctx, cfg); done <- err }()
	waitHolding(t, &out)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("a stopped lab: %v", err)
	}
	if len(eng.containers) != 0 || len(eng.networks) != 0 {
		t.Fatalf("after Ctrl-C: containers %v networks %v, want none", eng.containers, eng.networks)
	}
	if len(eng.volumes) != 2 {
		t.Fatalf("after Ctrl-C: volumes %v, want both kept", eng.volumes)
	}
	for _, line := range []string{"Your omniglass lab is ready", "Console", "user dev, password dev", "Ctrl-C", "walkthroughs", "Stopped."} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output lacks %q:\n%s", line, out.String())
		}
	}
}

// A seed that fails takes the lab down, saying why, with nothing left
// behind but the volumes.
func TestRunTearsDownWhenTheSeedFails(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	eng.seedExit, eng.seedLog = 1, "this database holds data and has no lab mark"
	var out bytes.Buffer
	_, err := testRunner(eng, &out).Run(context.Background(), testConfig())
	if err == nil || !strings.Contains(err.Error(), "no lab mark") {
		t.Fatalf("got %v, want the seed's refusal", err)
	}
	if len(eng.containers) != 0 || len(eng.networks) != 0 {
		t.Fatalf("after a failed seed: containers %v networks %v, want none", eng.containers, eng.networks)
	}
}

// Every preflight failure comes before anything is created.
func TestPreflightFailuresCreateNothing(t *testing.T) {
	srv := fakeServer(t)
	for name, tc := range map[string]struct {
		setup func(*fakeEngine, *Runner, *Config)
		want  string
	}{
		"port taken": {func(_ *fakeEngine, r *Runner, _ *Config) {
			r.PortFree = func(string, int) error { return &PreflightError{Cause: "port 8080 is taken"} }
		}, "port 8080"},
		"image missing": {func(e *fakeEngine, _ *Runner, _ *Config) { delete(e.images, DevImageFor("abc123")) }, "run `make`"},
		"image from another tree": {func(e *fakeEngine, _ *Runner, _ *Config) {
			e.images[DevImageFor("abc123")] = map[string]string{VersionLabel: "0ther"}
		}, "another tree"},
		"a live lab already running": {func(e *fakeEngine, _ *Runner, c *Config) {
			e.containers["old"] = Resource{ID: "old", Labels: map[string]string{
				LabelLab: DefaultProject, LabelComposeProject: DefaultProject, LabelLabHost: "box", LabelLabPID: "42", LabelLabPIDStart: "t42"}}
		}, "already running"},
		"a lab from another machine": {func(e *fakeEngine, _ *Runner, c *Config) {
			e.networks["old"] = Resource{ID: "old", Name: "old", Labels: map[string]string{
				LabelLab: DefaultProject, LabelComposeProject: DefaultProject, LabelLabHost: "elsewhere", LabelLabPID: "7"}}
		}, "another machine"},
	} {
		t.Run(name, func(t *testing.T) {
			eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
			var out bytes.Buffer
			r := testRunner(eng, &out)
			cfg := testConfig()
			tc.setup(eng, r, &cfg)
			_, err := r.Run(context.Background(), cfg)
			var pe *PreflightError
			if !errors.As(err, &pe) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a preflight refusal naming %q", err, tc.want)
			}
			if len(eng.created) != 0 {
				t.Fatalf("created %v before refusing, want nothing", eng.created)
			}
		})
	}
}

// A lab killed too hard to tear down (its owner gone) is reaped by the next
// run, which then comes up.
func TestRunReapsWhatAKilledLabLeft(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	dead := map[string]string{LabelLab: DefaultProject, LabelComposeProject: DefaultProject, LabelLabHost: "box", LabelLabPID: "9999", LabelLabPIDStart: "t9999"}
	eng.containers["old-db"] = Resource{ID: "old-db", Labels: dead}
	eng.networks["omniglass-lab_default"] = Resource{ID: "n", Name: "omniglass-lab_default", Labels: dead}
	var out bytes.Buffer
	if _, err := testRunner(eng, &out).Run(context.Background(), testConfig()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if _, ok := eng.containers["old-db"]; ok {
		t.Fatal("the killed lab's container was not reaped")
	}
	if !strings.Contains(out.String(), "cleanup") {
		t.Fatalf("the reap was not reported:\n%s", out.String())
	}
}

func TestFreshRemovesTheVolumesFirst(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	old := map[string]string{LabelLab: DefaultProject, LabelComposeProject: DefaultProject, "marker": "old"}
	eng.volumes["omniglass-lab_db"] = Resource{Name: "omniglass-lab_db", Labels: old}
	cfg := testConfig()
	cfg.Fresh = true
	var out bytes.Buffer
	if _, err := testRunner(eng, &out).Run(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if eng.volumes["omniglass-lab_db"].Labels["marker"] == "old" {
		t.Fatal("--fresh kept the old database volume")
	}
}

// An outpost that never gets every endpoint up still yields a lab, saying what
// is pending, rather than taking it down.
func TestRunSaysWhatIsPendingWhenCollectionIsSlow(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) {})
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /api/v1/outposts/edge-hq/simulation", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"connected":true,"devices":[{"component_id":"c-1","status":"running"}]}`)
	})
	mux.HandleFunc("GET /api/v1/components/c-1/reachability", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"endpoints":[{"reachability":{"value":"up"}},{"reachability":{"value":"down"}}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	var out bytes.Buffer
	r := testRunner(eng, &out)
	r.ReadyTimeout = 200 * time.Millisecond
	lab, err := r.Run(context.Background(), testConfig())
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(lab.Pending, "1 of 2") {
		t.Fatalf("pending %q, want it to say 1 of 2 endpoints are not up", lab.Pending)
	}
}

// --image naming this binary's own build (its version label is the binary's
// build id, as the lab image is for the binary inside a tape's recorder) is
// no override worth a warning; any other image is warned about.
func TestImageOverrideWarnsOnlyForAnotherBuild(t *testing.T) {
	srv := fakeServer(t)
	for name, tc := range map[string]struct {
		label string
		warns bool
	}{
		"its own build": {"abc123", false},
		"another build": {"0ther", true},
	} {
		t.Run(name, func(t *testing.T) {
			eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
			eng.images["stack:x"] = map[string]string{VersionLabel: tc.label}
			var out bytes.Buffer
			cfg := testConfig()
			cfg.Image, _ = SelectImage("abc123", "", "stack:x")
			cfg.Options.Image = "stack:x"
			if _, err := testRunner(eng, &out).Run(context.Background(), cfg); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			if got := strings.Contains(out.String(), "warning"); got != tc.warns {
				t.Fatalf("warned %v, want %v:\n%s", got, tc.warns, out.String())
			}
		})
	}
}

// A bring-up that fails removes only what this run created: another lab of
// the same project, started alongside and live, is never touched (two
// worktrees racing to the default project on one daemon).
func TestAFailedBringUpLeavesAnotherLabAlone(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	eng.seedExit, eng.seedLog = 1, "boom"
	other := map[string]string{LabelLab: DefaultProject, LabelComposeProject: DefaultProject, LabelLabHost: "box", LabelLabPID: "77", LabelLabPIDStart: "t77"}
	r := testRunner(eng, &bytes.Buffer{})
	// The other lab appears after this run's preflight, as a racing one would.
	r.PortFree = func(string, int) error {
		eng.containers["theirs"] = Resource{ID: "theirs", Labels: other}
		return nil
	}
	if _, err := r.Run(context.Background(), testConfig()); err == nil {
		t.Fatal("the failing seed did not fail the run")
	}
	if _, ok := eng.containers["theirs"]; !ok {
		t.Fatal("a failed bring-up removed another live lab's container")
	}
}

// An owner in another PID namespace (a lab run from inside a container that
// shares the host's name) is not judged by this namespace's pids: it is
// refused like a lab from another machine, never reaped.
func TestReapRefusesAnOwnerInAnotherPIDNamespace(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	eng.containers["c"] = Resource{ID: "c", Labels: map[string]string{
		LabelLab: DefaultProject, LabelComposeProject: DefaultProject, LabelLabHost: "box", LabelLabPID: "9999",
		LabelLabPIDNS: "pid:[4026531836]"}}
	r := testRunner(eng, &bytes.Buffer{})
	r.PIDNS = "pid:[4026532999]"
	err := r.Reap(context.Background(), DefaultProject)
	var pe *PreflightError
	if !errors.As(err, &pe) {
		t.Fatalf("got %v, want a refusal", err)
	}
	if _, ok := eng.containers["c"]; !ok {
		t.Fatal("the reaper removed a lab owned from another PID namespace")
	}
}

// A container restarted from outside is down for a moment, and the hold does
// not call that a stop; one that stays down past the grace is (#1556).
func TestSettleWaitsOutARestartButNotAStop(t *testing.T) {
	eng := newFakeEngine("")
	eng.states["c"] = ContainerState{Status: "exited"}
	r := testRunner(eng, &bytes.Buffer{})
	r.RestartGrace = 2 * time.Second
	go func() {
		time.Sleep(50 * time.Millisecond)
		eng.mu.Lock()
		eng.states["c"] = ContainerState{Running: true, Status: "running"}
		eng.mu.Unlock()
	}()
	st, err := r.settle(context.Background(), "c", ContainerState{Status: "exited"})
	if err != nil || !st.Running {
		t.Fatalf("a restarted container: state %+v, err %v, want it running", st, err)
	}

	eng.mu.Lock()
	eng.states["c"] = ContainerState{Status: "exited"}
	eng.mu.Unlock()
	r.RestartGrace = 100 * time.Millisecond
	st, err = r.settle(context.Background(), "c", ContainerState{Status: "exited"})
	if err != nil || st.Running {
		t.Fatalf("a stopped container: state %+v, err %v, want it still down", st, err)
	}
}

// A previous lab's owner is judged by its pid and start time together: a pid
// a stranger now holds (the owner was killed hard, the pid reused) reads as
// gone, so the wedge clears, while the owner itself still reads as running.
func TestReapJudgesAnOwnerByPIDAndStartTime(t *testing.T) {
	for name, tc := range map[string]struct {
		start  string
		reaped bool
	}{
		"the owner itself":             {"t42", false},
		"its pid reused by a stranger": {"t1", true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := fakeServer(t)
			eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
			eng.containers["c"] = Resource{ID: "c", Labels: map[string]string{
				LabelLab: DefaultProject, LabelComposeProject: DefaultProject, LabelLabHost: "box", LabelLabPID: "42",
				LabelLabPIDStart: tc.start}}
			err := testRunner(eng, &bytes.Buffer{}).Reap(context.Background(), DefaultProject)
			_, left := eng.containers["c"]
			if tc.reaped && (err != nil || left) {
				t.Fatalf("a reused pid: err %v, container left %v, want it reaped", err, left)
			}
			var pe *PreflightError
			if !tc.reaped && (!errors.As(err, &pe) || !left) {
				t.Fatalf("a live owner: err %v, container left %v, want a refusal and the container kept", err, left)
			}
		})
	}
}

// A lab started before the start time was recorded cannot be told from a
// live one, so it is refused, never removed, and the refusal names the way
// out.
func TestReapRefusesALabWithNoRecordedStartTime(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	eng.containers["c"] = Resource{ID: "c", Labels: map[string]string{
		LabelLab: DefaultProject, LabelComposeProject: DefaultProject, LabelLabHost: "box", LabelLabPID: "9999"}}
	err := testRunner(eng, &bytes.Buffer{}).Reap(context.Background(), DefaultProject)
	var pe *PreflightError
	if !errors.As(err, &pe) {
		t.Fatalf("got %v, want a refusal", err)
	}
	if want := "docker compose -p " + DefaultProject + " down"; !strings.Contains(pe.Fix, want) {
		t.Fatalf("the refusal's fix is %q, want it to name %q", pe.Fix, want)
	}
	if _, ok := eng.containers["c"]; !ok {
		t.Fatal("the reaper removed a lab whose owner it could not judge")
	}
}

// A pusher the server refuses its token is named in the console as the lab
// comes up, and the lab still comes up: one pusher without a valid token does
// not hold the rest hostage (#2194).
func TestRunNamesAPusherTheServerRefuses(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) {})
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /api/v1/auth/me", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	mux.HandleFunc("GET /api/v1/outposts/edge-hq/simulation", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"connected":true,"devices":[{"component_id":"c-1","status":"running"}]}`)
	})
	mux.HandleFunc("GET /api/v1/components/c-1/reachability", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"endpoints":[{"reachability":{"value":"up"}}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	var out bytes.Buffer
	cfg := testConfig()
	cfg.Pushers = []Pusher{{Name: "sim-bookings", Outpost: OutpostName, Token: "stale"}}
	if _, err := testRunner(eng, &out).Run(context.Background(), cfg); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "sim-bookings cannot authenticate") {
		t.Fatalf("the console does not name the pusher:\n%s", out.String())
	}
}

// When the collection wait runs out, the error names a pusher the server
// refused, so the timeout does not hide what was wrong (#2194).
func TestRunTimeoutNamesAPusherTheServerRefused(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) {})
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /api/v1/auth/me", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	mux.HandleFunc("GET /api/v1/outposts/edge-hq/simulation", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"connected":true,"devices":[{"component_id":"c-1","status":"running"},{"component_id":"c-2","status":"starting"}]}`)
	})
	mux.HandleFunc("GET /api/v1/components/c-1/reachability", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"endpoints":[{"reachability":{"value":"up"}}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	r := testRunner(eng, &bytes.Buffer{})
	r.ReadyTimeout = 200 * time.Millisecond
	cfg := testConfig()
	cfg.Pushers = []Pusher{{Name: "sim-bookings", Outpost: OutpostName, Token: "stale"}}
	_, err := r.Run(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "sim-bookings") || !errors.Is(err, errTimedOut) {
		t.Fatalf("the timeout = %v, want it to name sim-bookings and still be a timeout", err)
	}
}

// The seed's notes are shown as the lab comes up.
func TestRunShowsTheSeedsNotes(t *testing.T) {
	srv := fakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	eng.seedLog = "note: this lab's fleet lacks the pusher x\n" + eng.seedLog
	var out bytes.Buffer
	if _, err := testRunner(eng, &out).Run(context.Background(), testConfig()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "note       this lab's fleet lacks the pusher x") {
		t.Fatalf("the seed's note is not shown:\n%s", out.String())
	}
}
