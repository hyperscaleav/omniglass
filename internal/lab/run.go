package lab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Runner realizes a Spec through the Engine: preflight, bring-up, readiness,
// hold, and teardown.
type Runner struct {
	Engine Engine
	Daemon Daemon
	Out    io.Writer
	// Host is this machine's name, recorded as the owner of what the lab
	// creates; Alive reports whether the owner process with that pid and
	// start time still runs on this host (an empty start asks about the pid
	// alone).
	Host  string
	Alive func(pid int, start string) bool
	// PIDNS is this process's PID namespace (see Owner.PIDNS).
	PIDNS string
	// PortFree checks the console's address before anything is created.
	PortFree func(listen string, port int) error
	// HTTP reaches the lab's console from this machine.
	HTTP *http.Client
	// Poll is the readiness poll interval; ReadyTimeout bounds each wait.
	Poll         time.Duration
	ReadyTimeout time.Duration
	// StallAfter is how long the wait for the simulated components may go
	// with nothing new coming up before the lab says where it is stuck;
	// zero means defaultStallAfter.
	StallAfter time.Duration
	// RestartGrace is how long a long-lived container may stay down before
	// the hold calls it stopped: a restart from outside (the scale
	// measurement restarts the server to run its retention pass, #1556) is
	// a gap of seconds, a crash is not.
	RestartGrace time.Duration
	// DropsUnroutable reports whether this machine drops packets from a bridge
	// it has no address on, which is what keeps the sandbox's from being
	// answered or acted on here. A sandbox is refused without it, and warned when
	// it is not known.
	DropsUnroutable func(bridge string) (known bool, err error)
}

// Config is one run's settings.
type Config struct {
	Options
	Image ImageChoice
	// Fresh removes the lab's volumes first, so it starts from the seed.
	Fresh bool
	// PlantedFaults are the labels of the simulated endpoints the seed
	// breaks on purpose (things for a learner to find and fix), read from
	// the seed: readiness does not wait for them.
	PlantedFaults []string
	// Faulted names the components the seed impairs on purpose (a scenario
	// scene's faults, #2932): a scale lab's readiness counts each as come up,
	// since an unplugged one never reads up.
	Faulted []string
	// Hold keeps the lab up until ctx ends, then tears it down. Without
	// it, Run returns once the lab is ready and leaves it running (the
	// integration test's way in); TearDown removes it.
	Hold bool
	// ReadyFile, when set, is where a held lab writes, once it is ready,
	// how a script reaches it (FormatReadyEnv): the demo pipeline's way in
	// (#1197).
	ReadyFile string
	// WhilePID, when set, ends the hold once that process is gone, so a
	// script killed too hard to stop its lab leaves none behind.
	WhilePID int
	// Sandbox runs the plan sealed, in one container (#3945).
	Sandbox bool
	// ScaleRun is a scale lab's capacity check and bring-up bound; it is
	// set exactly when the options plan one (Options.Scale).
	ScaleRun *ScaleRun
}

// Lab is a lab that is up.
type Lab struct {
	Spec Spec
	// ConsoleURL is where a person opens the console (the published
	// address); BaseURL is where this machine reaches the API.
	ConsoleURL string
	BaseURL    string
	// OutpostRunning is false for a scenario with no outpost to run.
	OutpostRunning bool
	// Pending, when set, says what had not finished coming up when the
	// readiness wait ran out (some endpoints not up yet).
	Pending string
	// Took is how long the lab took to come up.
	Took time.Duration
	ids  map[string]string
	// guarded is the long-lived services the hold keeps an eye on.
	guarded []string
	// client carries the login's session, for the readiness reads and the
	// ready file's token.
	client *http.Client
	// lifeline is held open for as long as the lab is: a sandbox ends when it
	// closes, which it does however this process ends.
	lifeline io.Closer
	// token is a sandbox's own, minted for the command its banner prints: one
	// that took the token from the shell would hand the build the shell's.
	token string
}

// ID is the container id of a service.
func (l *Lab) ID(service string) string { return l.ids[service] }

func (r *Runner) say(format string, a ...any) { fmt.Fprintf(r.Out, format+"\n", a...) }

// step prints one stage's line of the bring-up.
func (r *Runner) step(stage, detail string) { r.say("  %-10s %s", stage, detail) }

// Run brings the lab up and, with Hold, keeps it up until ctx ends, then
// tears it down. Every failure before anything is created is a
// PreflightError; a failure after tears down what was created.
func (r *Runner) Run(ctx context.Context, cfg Config) (*Lab, error) {
	start := time.Now()
	if cfg.Scale() != (cfg.ScaleRun != nil) {
		return nil, errors.New("a scale lab's run needs its scale settings, and only a scale lab's does")
	}
	var err error
	if cfg.Options, err = cfg.Options.withBusCA(start); err != nil {
		return nil, err
	}
	spec, err := Plan(cfg.Options)
	if err != nil {
		return nil, err
	}
	var capacity *Capacity
	if cfg.Sandbox {
		// Its size is the container's own limits, not the host's.
		if spec, err = spec.Sandboxed(); err != nil {
			return nil, err
		}
		if err := r.checkSandboxHost(ctx, spec.Sandbox); err != nil {
			return nil, err
		}
		wary := *r
		wary.HTTP = waryClient(r.HTTP)
		r = &wary
	} else if cfg.ScaleRun != nil {
		// A scale lab's Postgres is sized from the host and the fleet
		// (#1930): once the options are known good, the host is read and the
		// lab planned again with the buffers the assessment settles.
		c, err := r.scaleCapacity(ctx, cfg)
		if err != nil {
			return nil, err
		}
		capacity, cfg.SharedBuffersMiB = &c, c.BuffersMiB
		if spec, err = Plan(cfg.Options); err != nil {
			return nil, err
		}
	}
	if cfg.Image, err = r.preflight(ctx, spec, cfg, capacity); err != nil {
		return nil, err
	}
	lab, err := r.up(ctx, spec, cfg)
	if err != nil {
		r.say("")
		r.say("The lab did not come up, so it is being removed:")
		r.TearDown(spec)
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return nil, errors.New("interrupted before the lab was ready")
		}
		return nil, err
	}
	lab.Took = time.Since(start).Round(time.Second)
	if !cfg.Hold {
		return lab, nil
	}
	r.readyBanner(lab, cfg)
	if cfg.ReadyFile != "" {
		if err := r.writeReady(ctx, lab, cfg.ReadyFile); err != nil {
			r.say("")
			r.say("Could not write the ready file, so the lab is being removed: %v", err)
			r.TearDown(spec)
			return nil, err
		}
	}
	err = r.hold(ctx, lab, cfg.WhilePID)
	runtime.KeepAlive(lab.lifeline)
	r.say("")
	var gone *heldForGone
	if errors.As(err, &gone) {
		r.say("%v", err)
		err = nil
	} else if err != nil {
		r.say("%v", err)
	}
	r.say("Stopping your lab (press Ctrl-C again to leave it for the next run to clean up).")
	r.TearDown(spec)
	if spec.Ephemeral {
		r.say("Stopped, and its data removed with it (a throwaway lab).")
	} else {
		r.say("Stopped. Its data is kept in the volumes %s and %s, so `%s` picks up where you left off; --fresh starts over from the seed.",
			spec.Volumes[0].Name, spec.Volumes[1].Name, RestartCommand(cfg.Options))
	}
	return lab, err
}

// heldForGone ends a hold whose process (Config.WhilePID) is gone: the
// expected end of a script's lab, not a failure.
type heldForGone struct{ pid int }

func (e *heldForGone) Error() string {
	return fmt.Sprintf("The process this lab was held for (process %d) is gone.", e.pid)
}

// preflight runs every check that comes before anything is created: a live
// lab already holding the project, the console's port, and the image.
// It returns the image choice as the image found settles it: an override
// that is the binary's own build is no override worth a warning.
func (r *Runner) preflight(ctx context.Context, spec Spec, cfg Config, capacity *Capacity) (ImageChoice, error) {
	c := cfg.Image
	if capacity != nil {
		if err := r.checkCapacity(*capacity); err != nil {
			return c, err
		}
	}
	if err := r.Reap(ctx, spec.Project); err != nil {
		return c, err
	}
	if err := r.PortFree(cfg.Listen, cfg.Port); err != nil {
		return c, err
	}
	info, found, err := r.Engine.InspectImage(ctx, c.Ref)
	if err != nil {
		return c, fmt.Errorf("look up the image %s: %w", c.Ref, err)
	}
	if err := CheckDevImage(c, found, info.Labels); err != nil {
		return c, &PreflightError{Cause: err.Error(), Fix: "run `make` in your omniglass checkout, then run the lab again.", Err: err}
	}
	// Pin the image the check read: the containers are created from this ID,
	// so a tag re-pointed by another build after this line changes nothing.
	c.ID = info.ID
	if c.Warning != "" && found && c.OwnBuild(info.Labels) {
		c.Warning, c.Why = "", "this binary's own build"
	}
	if c.Warning != "" {
		r.step("warning", c.Warning)
	}
	return c, nil
}

// up creates the project and waits until it is ready. A scale lab's whole
// bring-up is bounded by its timeout; past it, the error names what is not up.
func (r *Runner) up(ctx context.Context, spec Spec, cfg Config) (*Lab, error) {
	stages := r.upStages
	if spec.Sandbox != nil {
		stages = r.upSandbox
	}
	if cfg.ScaleRun == nil || cfg.ScaleRun.Timeout <= 0 {
		return stages(ctx, spec, cfg, new(string))
	}
	bounded, cancel := context.WithTimeout(ctx, cfg.ScaleRun.Timeout)
	defer cancel()
	stage := new(string)
	lab, err := stages(bounded, spec, cfg, stage)
	var notUp *SitesNotUpError
	if err != nil && !errors.As(err, &notUp) && ctx.Err() == nil &&
		(errors.Is(err, errTimedOut) || errors.Is(bounded.Err(), context.DeadlineExceeded)) {
		states := make([]SiteState, len(cfg.SiteOutposts))
		for i, n := range cfg.SiteOutposts {
			states[i] = SiteState{Outpost: n.Name, Want: n.Components}
		}
		return nil, &SitesNotUpError{Timeout: cfg.ScaleRun.Timeout, Sandbox: cfg.Sandbox, Stage: *stage, States: states}
	}
	return lab, err
}

// images makes sure the omniglass image and the others the lab runs are here,
// pulling what is not, and returns the omniglass image's ID.
func (r *Runner) images(ctx context.Context, img ImageChoice, others ...string) (string, error) {
	imageID := img.ID
	for _, ref := range append([]string{img.Ref}, others...) {
		if ref == img.Ref && imageID != "" {
			// Preflight found it and pinned its ID; the tag is not read again.
			continue
		}
		_, found, err := r.Engine.InspectImage(ctx, ref)
		if err != nil {
			return "", err
		}
		if found {
			continue
		}
		if ref == img.Ref && !img.Pull {
			return "", fmt.Errorf("the image %s is not built; run `make`", ref)
		}
		r.step("image", "pulling "+ref+" (a one-time download)")
		if err := pullImage(ctx, ref, r.Engine.PullImage, func(m string) { r.step("image", m) }); err != nil {
			return "", fmt.Errorf("pull %s: %w", ref, err)
		}
	}
	if imageID == "" {
		// A pulled image has no ID until it is local.
		info, found, err := r.Engine.InspectImage(ctx, img.Ref)
		if err != nil {
			return "", err
		}
		if !found {
			return "", fmt.Errorf("the image %s is not present after its pull", img.Ref)
		}
		imageID = info.ID
	}
	r.step("image", fmt.Sprintf("%s (%s)", img.Ref, img.Why))
	return imageID, nil
}

// upStages is the bring-up, stage by stage, recording in stage the one it
// is in.
func (r *Runner) upStages(ctx context.Context, spec Spec, cfg Config, stage *string) (*Lab, error) {
	lab := &Lab{Spec: spec, ids: map[string]string{}, guarded: []string{"db", "server"}}
	*stage = "pulling the images"
	refs := []string{PostgresImage}
	if spec.IdP.Name != "" {
		refs = append(refs, spec.IdP.Image)
	}
	imageID, err := r.images(ctx, cfg.Image, refs...)
	if err != nil {
		return nil, err
	}
	// The lab reports the spec as planned (the reference a person gave);
	// its containers run the pinned image.
	run := spec.WithImage(imageID)

	if cfg.Fresh {
		vols, err := r.Engine.Volumes(ctx, ProjectLabels(spec.Project))
		if err != nil {
			return nil, err
		}
		for _, v := range vols {
			if err := r.Engine.RemoveVolume(ctx, v.Name); err != nil {
				return nil, fmt.Errorf("--fresh: remove the volume %s: %w", v.Name, err)
			}
		}
		r.step("data", fmt.Sprintf("--fresh: removed %d volume(s), starting over from the seed", len(vols)))
	}
	for _, v := range spec.Volumes {
		if err := r.Engine.CreateVolume(ctx, v.Name, v.Labels); err != nil {
			return nil, fmt.Errorf("create the volume %s: %w", v.Name, err)
		}
	}
	if _, err := r.Engine.CreateNetwork(ctx, Network{Name: spec.Network, Labels: spec.NetworkLabels}); err != nil {
		return nil, fmt.Errorf("create the network %s: %w", spec.Network, err)
	}
	r.step("network", spec.Network+" (a private bridge; only the console is published)")

	*stage = "waiting for the database"
	id, err := r.Engine.RunContainer(ctx, spec.DB, spec.Network)
	lab.ids["db"] = id
	if err != nil {
		return nil, fmt.Errorf("start the database: %w", err)
	}
	if err := r.waitFor(ctx, "the database to accept connections", func() (bool, error) {
		st, err := r.Engine.Inspect(ctx, id)
		if err != nil {
			return false, err
		}
		if !st.Running {
			return false, r.stopped(ctx, "db", id, st)
		}
		return st.Health == "healthy", nil
	}); err != nil {
		return nil, err
	}
	r.step("database", "Postgres is ready")

	if spec.IdP.Name != "" {
		*stage = "waiting for the identity provider"
		id, err := r.Engine.RunContainer(ctx, spec.IdP, spec.Network)
		lab.ids[spec.IdP.Name] = id
		if err != nil {
			return nil, fmt.Errorf("start the identity provider: %w", err)
		}
		if err := r.waitFor(ctx, "the identity provider to serve its discovery", func() (bool, error) {
			st, err := r.Engine.Inspect(ctx, id)
			if err != nil {
				return false, err
			}
			if !st.Running && !st.Restarting {
				return false, r.stopped(ctx, spec.IdP.Name, id, st)
			}
			return st.Health == "healthy", nil
		}); err != nil {
			return nil, r.withLogs(ctx, err, spec.IdP.Name, id)
		}
		lab.guarded = append(lab.guarded, spec.IdP.Name)
		r.step("sso", "Dex at "+DexIssuer+", signing in the demo person "+SSODemoUser+" (lab network only)")
	}

	*stage = "seeding the fleet"
	seedID, err := r.Engine.RunContainer(ctx, run.Seed, run.Network)
	lab.ids["seed"] = seedID
	if err != nil {
		return nil, fmt.Errorf("start the seed: %w", err)
	}
	code, err := r.Engine.Wait(ctx, seedID)
	if err != nil {
		return nil, fmt.Errorf("the seed: %w", err)
	}
	seedLog, _ := r.Engine.Logs(ctx, seedID, 40)
	if code != 0 {
		return nil, fmt.Errorf("the seed failed (exit %d):\n%s", code, indent(seedLog))
	}
	res := ParseSeedResult(seedLog)
	r.step("seed", res.Summary)
	for _, n := range res.Notes {
		r.step("note", n)
	}
	_ = r.Engine.StopAndRemove(ctx, seedID)
	delete(lab.ids, "seed")

	*stage = "waiting for the server"
	id, err = r.Engine.RunContainer(ctx, run.Server, run.Network)
	lab.ids["server"] = id
	if err != nil {
		return nil, fmt.Errorf("start the server: %w", err)
	}
	if err := r.waitConsole(ctx, lab, "server", "server"); err != nil {
		return nil, err
	}

	client, err := r.proveLogin(ctx, lab)
	if err != nil {
		return nil, err
	}

	if cfg.ScaleRun != nil && cfg.NoOutpost {
		r.step("outposts", "none runs (--no-outpost): the fleet holds still, with nothing collecting from it, and the first site's outpost, enrolled, reads silent")
		return lab, nil
	}
	if cfg.ScaleRun != nil {
		*stage = "starting the sites' outposts"
		for _, n := range run.Outposts {
			id, err := r.Engine.RunContainer(ctx, n, run.Network)
			lab.ids[n.Name] = id
			if err != nil {
				return nil, fmt.Errorf("start the outpost %s: %w", n.Name, err)
			}
			lab.guarded = append(lab.guarded, n.Name)
		}
		lab.OutpostRunning = true
		r.step("outposts", fmt.Sprintf("%d, one per site", len(spec.Outposts)))
		*stage = "waiting for the sites"
		if err := r.waitSites(ctx, lab, client, cfg); err != nil {
			return nil, err
		}
		return lab, nil
	}

	if !res.Outpost {
		if cfg.NoOutpost {
			r.step("outpost", "none runs (--no-outpost): the fleet holds still, with nothing collecting from it")
		} else {
			r.step("outpost", "this scenario places no outpost, so none runs")
		}
		return lab, nil
	}
	id, err = r.Engine.RunContainer(ctx, run.Outpost, run.Network)
	lab.ids["outpost"] = id
	if err != nil {
		return nil, fmt.Errorf("start the outpost: %w", err)
	}
	lab.OutpostRunning = true
	lab.guarded = append(lab.guarded, "outpost")
	// A pusher the server refuses is said so by name now, not left to the
	// emulator's log: its push fails every time, whatever the wait below ends
	// up saying (#2194).
	refused := r.checkPushers(ctx, lab, cfg.Pushers)
	last, err := r.waitCollecting(ctx, lab, client, cfg.PlantedFaults)
	if err != nil && len(refused) > 0 {
		err = fmt.Errorf("%w (the pusher %s was refused its token by the server)", err, strings.Join(refused, ", "))
	}
	switch {
	case errors.Is(err, errTimedOut) && last.Running == last.Components && last.Components > 0:
		// Everything runs and the outpost collects; some endpoints have not read
		// up in time. Worth saying, not worth taking the lab down for.
		lab.Pending = fmt.Sprintf("%d of %d simulated endpoints are not up yet; the console's fleet view shows which, and why.",
			last.Endpoints-last.Up, last.Endpoints)
	case err != nil:
		return nil, r.withLogs(ctx, err, "outpost", id)
	}
	return lab, nil
}

// waitConsole waits until the console answers on this machine, through the port
// the publisher service publishes, for as long as the service that runs the
// server is up.
func (r *Runner) waitConsole(ctx context.Context, lab *Lab, publisher, server string) error {
	var st ContainerState
	if err := r.waitFor(ctx, "the server's published port", func() (bool, error) {
		var err error
		st, err = r.Engine.Inspect(ctx, lab.ID(publisher))
		if err != nil {
			return false, err
		}
		return st.Published[consolePort] != "", nil
	}); err != nil {
		return err
	}
	lab.ConsoleURL, lab.BaseURL = consoleURLs(st.Published[consolePort])
	id := lab.ID(server)
	if err := r.waitFor(ctx, "the server to answer", func() (bool, error) {
		st, err := r.Engine.Inspect(ctx, id)
		if err != nil {
			return false, err
		}
		if !st.Running && !st.Restarting {
			return false, r.stopped(ctx, server, id, st)
		}
		resp, err := r.HTTP.Get(lab.BaseURL + "/api/v1/healthz")
		if err != nil {
			return false, nil
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK, nil
	}); err != nil {
		return r.withLogs(ctx, err, server, id)
	}
	r.step("server", "answering at "+lab.ConsoleURL)
	return nil
}

// proveLogin signs in with the lab's login, keeping the session on the lab.
func (r *Runner) proveLogin(ctx context.Context, lab *Lab) (*http.Client, error) {
	user, password := Login(lab.Spec)
	client, err := r.signIn(ctx, lab.BaseURL, lab.Spec.Public, user, password)
	if err != nil {
		return nil, err
	}
	lab.client = client
	if lab.Spec.Public {
		r.step("sign in", "guest sign-in works (read-only; every other login is disabled)")
	} else if lab.Spec.OwnerPassword != "" {
		r.step("sign in", fmt.Sprintf("the owner %s signs in with the password you set", user))
	} else {
		r.step("sign in", fmt.Sprintf("the login %s / %s works", user, password))
	}
	return client, nil
}

// checkPushers says, by name, each pusher whose token the server refuses, and
// returns them. The check is the pusher's own first call, made from here with
// the token the lab minted it.
func (r *Runner) checkPushers(ctx context.Context, lab *Lab, pushers []Pusher) []string {
	c := &http.Client{Timeout: 10 * time.Second, Transport: r.HTTP.Transport}
	bad := unauthenticatedPushers(ctx, c, lab.BaseURL, pushers)
	for _, name := range bad {
		r.step("pusher", fmt.Sprintf("%s cannot authenticate: the server answered 401 to its token, so it pushes nothing; omniglass lab run --fresh reseeds it", name))
	}
	return bad
}

// errTimedOut is a readiness wait that ran out of time.
var errTimedOut = errors.New("timed out")

// consoleURLs turns the published address into the URL a person opens and
// the base this machine reaches the API at: a wildcard bind is reached on
// loopback.
func consoleURLs(published string) (console, base string) {
	host, port := published, ""
	if i := strings.LastIndex(published, ":"); i >= 0 {
		host, port = published[:i], published[i+1:]
	}
	reach := host
	if host == "0.0.0.0" || host == "[::]" || host == "::" {
		reach = "127.0.0.1"
	}
	return "http://" + reach + ":" + port + "/web", "http://" + reach + ":" + port
}

// Login is the login a lab prints and proves: the well-known owner's, or on a
// public lab (#3226) the guest's, which has no password: guest sign-in is the
// only way in there.
func Login(s Spec) (user, password string) {
	if s.Public {
		return GuestUser, ""
	}
	if s.OwnerPassword != "" {
		return LoginUser, s.OwnerPassword
	}
	return LoginUser, LoginPassword
}

// signIn signs in with the lab's login, or on a public lab through guest
// sign-in, proving it works, and returns a client carrying the session for
// the readiness reads.
func (r *Runner) signIn(ctx context.Context, base string, guest bool, user, password string) (*http.Client, error) {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second, Transport: r.HTTP.Transport}
	var last string
	err := r.waitFor(ctx, "the login to sign in", func() (bool, error) {
		path, want := "/api/v1/auth/login", http.StatusNoContent
		body := strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, user, password))
		if guest {
			path, want = "/api/v1/auth/guest", http.StatusOK
			body = strings.NewReader("")
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+path, body)
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.Do(req)
		if err != nil {
			last = err.Error()
			return false, nil
		}
		resp.Body.Close()
		last = resp.Status
		return resp.StatusCode == want, nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w (last answer: %s)", err, last)
	}
	return c, nil
}

// waitCollecting waits until the simulator serves every simulated component
// and every simulated endpoint reads up but those the seed breaks on
// purpose, printing progress as the counts move.
func (r *Runner) waitCollecting(ctx context.Context, lab *Lab, c *http.Client, plantedLabels []string) (Progress, error) {
	planted := map[string]bool{}
	for _, l := range plantedLabels {
		planted[l] = true
	}
	var lastSim, lastCol string
	var last Progress
	err := r.waitFor(ctx, "the outpost to collect from the simulated fleet", func() (bool, error) {
		if st, err := r.Engine.Inspect(ctx, lab.ID("outpost")); err == nil && !st.Running && !st.Restarting {
			return false, r.stopped(ctx, "outpost", lab.ID("outpost"), st)
		}
		p, err := readProgress(ctx, c, lab.BaseURL, planted)
		if err != nil {
			return false, nil
		}
		last = p
		if s := fmt.Sprintf("%s with its simulator: %d of %d simulated components running", OutpostName, p.Running, p.Components); p.Connected && s != lastSim {
			r.step("outpost", s)
			lastSim = s
		}
		if p.Running < p.Components || p.Components == 0 {
			return false, nil
		}
		s := fmt.Sprintf("%d of %d simulated endpoints up", p.Up, p.Endpoints)
		if p.Planted > 0 {
			s += fmt.Sprintf(", and %d broken on purpose for you to find", p.Planted)
		}
		if s != lastCol {
			r.step("collecting", s)
			lastCol = s
		}
		return p.Endpoints > 0 && p.Up == p.Endpoints, nil
	})
	return last, err
}

// stopped reports a container that stopped while the lab waited on it,
// with its last log lines.
func (r *Runner) stopped(ctx context.Context, service, id string, st ContainerState) error {
	return r.withLogs(ctx, fmt.Errorf("the %s container stopped (%s, exit %d)", service, st.Status, st.ExitCode), service, id)
}

func (r *Runner) withLogs(ctx context.Context, err error, service, id string) error {
	if service == sandboxService {
		return r.withSandboxLogs(ctx, err, id)
	}
	logs, lerr := r.Engine.Logs(context.WithoutCancel(ctx), id, 20)
	if lerr != nil || strings.TrimSpace(logs) == "" {
		return err
	}
	return fmt.Errorf("%w\nThe %s's last log lines:\n%s", err, service, indent(logs))
}

func indent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "    " + l
	}
	return strings.Join(lines, "\n")
}

// waitFor polls cond until it is true, it errs, ctx ends, or ReadyTimeout
// passes.
func (r *Runner) waitFor(ctx context.Context, what string, cond func() (bool, error)) error {
	deadline := time.Now().Add(r.ReadyTimeout)
	for {
		ok, err := cond()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w after %s waiting for %s", errTimedOut, r.ReadyTimeout, what)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(r.Poll):
		}
	}
}

// hold keeps the lab up until ctx ends, watching that its long-lived
// containers stay up: one stopped or removed from outside ends the hold,
// saying which.
func (r *Runner) hold(ctx context.Context, lab *Lab, whilePID int) error {
	services := lab.guarded
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if whilePID != 0 && !r.Alive(whilePID, "") {
				return &heldForGone{pid: whilePID}
			}
			for _, s := range services {
				st, err := r.Engine.Inspect(ctx, lab.ID(s))
				if ctx.Err() != nil {
					return nil
				}
				if err != nil {
					return fmt.Errorf("the lab's %s container is gone (removed from outside the lab)", s)
				}
				if !st.Running && !st.Restarting {
					if st, err = r.settle(ctx, lab.ID(s), st); err != nil {
						return fmt.Errorf("the lab's %s container is gone (removed from outside the lab)", s)
					}
					if !st.Running && !st.Restarting {
						return r.stopped(ctx, s, lab.ID(s), st)
					}
				}
			}
		}
	}
}

// settle re-reads a container seen down until it is up or RestartGrace has
// passed, and returns the last state read.
func (r *Runner) settle(ctx context.Context, id string, st ContainerState) (ContainerState, error) {
	deadline := time.Now().Add(r.RestartGrace)
	for !st.Running && !st.Restarting && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return st, nil
		case <-time.After(r.Poll):
		}
		var err error
		if st, err = r.Engine.Inspect(ctx, id); err != nil {
			return st, err
		}
	}
	return st, nil
}

// TearDown removes every container and the network of the project, and
// keeps its volumes, but a throwaway lab's. It runs on its own clock: the
// run's context has usually ended by now.
func (r *Runner) TearDown(spec Spec) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	n, err := r.removeProject(ctx, OwnedLabels(spec))
	if err == nil && spec.Ephemeral {
		err = r.removeVolumes(ctx, OwnedLabels(spec))
	}
	if err != nil {
		r.say("  Could not remove everything: %v", err)
		r.say("  Remove what is left with: docker compose -p %s down", spec.Project)
		return
	}
	r.step("removed", fmt.Sprintf("%d container(s) and the network %s", n, spec.Network))
}

// removeVolumes removes the volumes that carry labels.
func (r *Runner) removeVolumes(ctx context.Context, labels map[string]string) error {
	vols, err := r.Engine.Volumes(ctx, labels)
	if err != nil {
		return err
	}
	for _, v := range vols {
		if err := r.Engine.RemoveVolume(ctx, v.Name); err != nil {
			return fmt.Errorf("remove the volume %s: %w", v.Name, err)
		}
	}
	return nil
}

// removeProject stops and removes the containers, then the networks, that
// carry labels. The containers stop in parallel.
func (r *Runner) removeProject(ctx context.Context, labels map[string]string) (int, error) {
	cs, err := r.Engine.Containers(ctx, labels)
	if err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(cs))
	for i, c := range cs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = r.Engine.StopAndRemove(ctx, c.ID)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return 0, err
	}
	nets, err := r.Engine.Networks(ctx, labels)
	if err != nil {
		return len(cs), err
	}
	for _, n := range nets {
		if err := r.Engine.RemoveNetwork(ctx, n.Name); err != nil {
			return len(cs), err
		}
	}
	return len(cs), nil
}

// ownerVerdict is what a resource's owner labels say about its owner process.
type ownerVerdict int

const (
	// ownerGone: the process with the labelled pid and start time is not running.
	ownerGone ownerVerdict = iota
	// ownerAlive: it is running.
	ownerAlive
	// ownerUnknown: the labels cannot say, so it is treated as running: no
	// readable pid, or no start label (a lab started by a binary from before
	// the start time was recorded).
	ownerUnknown
)

// ownerState judges a resource's owner on this host by its pid and start
// time together, so a pid a different process now holds reads as gone. A
// start label that is present but empty means the owner's platform could
// not read a start time: the pid alone is judged.
func (r *Runner) ownerState(labels map[string]string) ownerVerdict {
	pid, err := strconv.Atoi(labels[LabelLabPID])
	start, recorded := labels[LabelLabPIDStart]
	if err != nil || !recorded {
		return ownerUnknown
	}
	if r.Alive(pid, start) {
		return ownerAlive
	}
	return ownerGone
}

// Reap removes what a lab of this project left behind when it was killed too
// hard to tear down (its owner on this host is gone). A lab whose owner is
// alive or cannot be judged, or that another host owns, is refused, never
// touched.
func (r *Runner) Reap(ctx context.Context, project string) error {
	if err := r.reapThrowaway(ctx); err != nil {
		return err
	}
	labels := ProjectLabels(project)
	cs, err := r.Engine.Containers(ctx, labels)
	if err != nil {
		return err
	}
	nets, err := r.Engine.Networks(ctx, labels)
	if err != nil {
		return err
	}
	if len(cs) == 0 && len(nets) == 0 {
		return nil
	}
	owners := map[string]bool{}
	for _, res := range append(cs, nets...) {
		host, pid := res.Labels[LabelLabHost], res.Labels[LabelLabPID]
		owners[host+" "+pid] = true
		if host != r.Host || res.Labels[LabelLabPIDNS] != r.PIDNS {
			if host == r.Host {
				host += ", in another container"
			}
			return &PreflightError{
				Cause: fmt.Sprintf("A lab named %s is already running, started from another machine or container (%s).", project, host),
				Fix:   "stop it there, or remove it with `docker compose -p " + project + " down` if you know it is abandoned.",
			}
		}
		switch r.ownerState(res.Labels) {
		case ownerUnknown:
			return &PreflightError{
				Cause: fmt.Sprintf("A lab named %s is already here (process %s), started by an older omniglass that did not record when its process began, so the lab cannot tell whether it is still running.", project, pid),
				Fix:   "use that one, or remove it with `docker compose -p " + project + " down` if you know it is abandoned.",
			}
		case ownerAlive:
			return &PreflightError{
				Cause: fmt.Sprintf("A lab is already running here (process %s).", pid),
				Fix:   "use that one, or stop it with Ctrl-C in its terminal and run the lab again.",
			}
		}
	}
	r.say("  %-10s a previous lab was stopped too hard to clean up after itself; removing what it left", "cleanup")
	if _, err := r.removeProject(ctx, labels); err != nil {
		return fmt.Errorf("remove what a previous lab left behind: %w", err)
	}
	return nil
}

// reapThrowaway removes every throwaway lab, of any project, whose owner on
// this host (and in this PID namespace) is gone, judged by its pid and start
// time together, its volumes with it: a recorder and its lab both killed too
// hard to clean up. A throwaway lab whose owner lives or cannot be judged, or
// that another host or namespace owns, is not touched.
func (r *Runner) reapThrowaway(ctx context.Context) error {
	sel := map[string]string{LabelLabEphemeral: "true"}
	var all []Resource
	for _, list := range []func(context.Context, map[string]string) ([]Resource, error){
		r.Engine.Containers, r.Engine.Networks, r.Engine.Volumes,
	} {
		rs, err := list(ctx, sel)
		if err != nil {
			return err
		}
		all = append(all, rs...)
	}
	abandoned := map[string]bool{}
	alive := map[string]bool{}
	for _, res := range all {
		p := res.Labels[LabelComposeProject]
		mine := res.Labels[LabelLabHost] == r.Host && res.Labels[LabelLabPIDNS] == r.PIDNS
		if p == "" || !mine || r.ownerState(res.Labels) != ownerGone {
			alive[p] = true
			continue
		}
		abandoned[p] = true
	}
	for _, p := range SortedKeys(abandoned) {
		if alive[p] {
			continue
		}
		r.say("  %-10s removing the throwaway lab %s, left behind by a run that no longer exists", "cleanup", p)
		sel := map[string]string{LabelComposeProject: p, LabelLabEphemeral: "true"}
		if _, err := r.removeProject(ctx, sel); err != nil {
			return fmt.Errorf("remove the abandoned lab %s: %w", p, err)
		}
		if err := r.removeVolumes(ctx, sel); err != nil {
			return fmt.Errorf("remove the abandoned lab %s: %w", p, err)
		}
	}
	return nil
}

// readyBanner is what a person needs once the lab is up: where to go, how to
// sign in, how to stop it, and what to do next.
func (r *Runner) readyBanner(lab *Lab, cfg Config) {
	if lab.Spec.Sandbox != nil {
		r.sandboxBanner(lab)
		return
	}
	r.say("")
	r.say("Your omniglass lab is ready (it took %s).", lab.Took)
	if lab.Pending != "" {
		r.say("  Note: %s", lab.Pending)
	}
	r.say("")
	r.say("  Console    %s", lab.ConsoleURL)
	user, password := Login(lab.Spec)
	if lab.Spec.Public {
		r.say("  Sign in    Sign in as guest, on the sign-in page (read-only)")
		r.say("             This is a public lab: every other login, the owner's included, is disabled.")
	} else if lab.Spec.OwnerPassword != "" {
		r.say("  Sign in    user %s, with the password in %s", user, OwnerPasswordEnv)
	} else {
		r.say("  Sign in    user %s, password %s", user, password)
	}
	// An image that is not this binary's own (the warning above) may be too old to
	// keep these zones, so the lab does not claim any for it.
	if cfg.Scale() && cfg.Image.Warning == "" {
		if cfg.TimeZone != "" {
			r.say("  Clock      every site keeps %s time", cfg.TimeZone)
		} else {
			r.say("  Clock      each site keeps its own location's time (--time-zone puts them all on one)")
		}
	}
	r.say("")
	if lab.Spec.Public && cfg.PublicKeep {
		r.say("  Stop it    press Ctrl-C here. This kept public lab's data is kept for next time;")
		r.say("             %s brings it back, still locked down to the guest.", RestartCommand(cfg.Options))
	} else if lab.Spec.Public {
		r.say("  Stop it    press Ctrl-C here. A public lab starts over from the seed on every run, unless --keep keeps it.")
	} else if lab.Spec.Ephemeral {
		r.say("  Stop it    press Ctrl-C here. The lab is removed with its data.")
	} else {
		r.say("  Stop it    press Ctrl-C here. Your lab's data is kept for next time;")
		r.say("             %s --fresh starts over from the seed.", RestartCommand(cfg.Options))
	}
	if lab.Spec.OwnerPassword != "" && !lab.Spec.Ephemeral {
		r.say("             Keep %s set: started without it, the lab signs its owner in with the well-known password again.", OwnerPasswordEnv)
	}
	r.say("")
	if cfg.ScaleRun == nil || cfg.Learner {
		r.say("Where to go next: the guided walkthroughs, each recorded on this same lab,")
		r.say("so every screen matches yours:")
		r.say("  %s", WalkthroughsURL)
		r.say("")
	}
	r.say("The lab is one Docker project; see it with: docker compose -p %s ps", lab.Spec.Project)
	if cfg.Listen != DefaultListen {
		r.say("")
		if lab.Spec.Public {
			r.say("Note: the console is published on %s, not just this machine's loopback: anyone who can reach it can sign in as the read-only guest.", cfg.Listen)
		} else if lab.Spec.OwnerPassword != "" {
			r.say("Note: the console is published on %s, not just this machine's loopback: anyone who can reach it gets the sign-in page.", cfg.Listen)
		} else {
			r.say("WARNING: the console is published on %s, not just this machine's loopback: anyone who can reach it can sign in as the owner with the well-known login.", cfg.Listen)
			r.say("Set %s to give the owner a password of your own.", OwnerPasswordEnv)
		}
	}
}

// WalkthroughsURL is the docs page listing the guided walkthroughs.
const WalkthroughsURL = "https://docs.omniglass.hyperscaleav.com/getting-started/walkthroughs/"
