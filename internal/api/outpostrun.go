package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/mcp/tooldef"
	"github.com/hyperscaleav/omniglass/internal/redact"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The on-demand outpost run (#1163, ADR-1163), and the validate route beside it:
// check a driver spec as a save would without saving it; preview a spec's
// polls once through an outpost against a target, storing nothing; run an attached
// endpoint's poll now, landing its samples. Preview and run now ask an outpost and
// wait for its one answer, so both are bounded by a stricter class than the
// API's own (#962 is the API-wide limit): a few in flight across the server and
// fewer per caller, a run past either refused before anything is asked.

// OutpostRunner is the server's line to its outposts for on-demand runs: the bus
// asks the outpost named and returns its answer.
type OutpostRunner interface {
	RunPreview(ctx context.Context, outpost string, tasks []storage.WorklistTask, mask []string, timeout time.Duration) (collection.RunReply, error)
	RunTaskNow(ctx context.Context, outpost, taskID string, timeout time.Duration) (collection.RunReply, error)
}

// WithOutpostRunner supplies the bus seam previews and runs now go through.
// Without it both routes answer 503: nothing can reach an outpost.
func WithOutpostRunner(r OutpostRunner) Option { return func(o *options) { o.outpostRunner = r } }

// WithOutpostRunLimits bounds how many on-demand runs may be in flight at once,
// in all and per user. Zero keeps a default.
func WithOutpostRunLimits(total, perUser int) Option {
	return func(o *options) { o.outpostRuns, o.outpostRunsPerUser = total, perUser }
}

// The stricter class: an on-demand run holds a request open while an outpost
// works, and it reaches the fleet, so fewer run at once than commands wait.
const (
	defaultOutpostRuns        = 16
	defaultOutpostRunsPerUser = 2
	// defaultRunSeconds is a run's budget when the caller names none; the
	// outpost's whole answer, every poll included, must fit in it.
	defaultRunSeconds = 15
)

type validateDriverInput struct {
	Body struct {
		Spec json.RawMessage `json:"spec" doc:"The driver spec to check, as create-driver takes it"`
	}
}

type validateDriverOutput struct {
	Body struct {
		Valid    bool             `json:"valid" doc:"Whether a save would accept the spec"`
		Findings []driver.Finding `json:"findings" doc:"Every fault the validator can pin down, the first the one a save names; empty when valid"`
	}
}

type previewDriverInput struct {
	Body struct {
		Outpost        string            `json:"outpost" doc:"The outpost that runs the preview, by name: the one that reaches the target" example:"edge-hq"`
		Driver         string            `json:"driver,omitempty" doc:"A stored driver to preview, by name; or give spec"`
		Spec           json.RawMessage   `json:"spec,omitempty" doc:"A driver spec to preview inline, unsaved; or give driver"`
		Inputs         map[string]string `json:"inputs,omitempty" doc:"The inputs an attach would take (host, port, a secret by name); a secret must be one you may bind (secret:bind), since a preview hands it to the target"`
		Polls          []string          `json:"polls,omitempty" doc:"The polls to run, by name; absent runs every poll"`
		TimeoutSeconds int               `json:"timeout_seconds,omitempty" minimum:"1" maximum:"30" doc:"How long the outpost may take for the whole preview (default 15, at most 30)"`
	}
}

type testComponentInput struct {
	Body struct {
		Location       string            `json:"location,omitempty" doc:"Where the component would sit, by name or id; omit for none (then component:create and endpoint:create must be all-scoped)"`
		Product        string            `json:"product,omitempty" doc:"The component's product, by name or id; with no driver named, its driver is the one tested"`
		Driver         string            `json:"driver,omitempty" doc:"The driver to test, by name or id; absent, the product's driver"`
		Outpost        string            `json:"outpost,omitempty" doc:"Pin the test to an outpost, by name or id, as an endpoint create's pin does; absent, the outpost the location gives"`
		Inputs         map[string]string `json:"inputs,omitempty" doc:"The inputs an attach would take (host, port, a secret by name); a secret must be one you may bind (secret:bind), since the test hands it to the device"`
		Polls          []string          `json:"polls,omitempty" doc:"The polls to run, by name; absent runs every poll"`
		TimeoutSeconds int               `json:"timeout_seconds,omitempty" minimum:"1" maximum:"30" doc:"How long the outpost may take for the whole test (default 15, at most 30)"`
	}
}

type pollRunBody struct {
	Poll             string                 `json:"poll" doc:"The poll that ran"`
	Samples          []collection.RunSample `json:"samples" doc:"What its emits extracted"`
	Faults           []string               `json:"faults,omitempty" doc:"Each emit that did not locate or type, or the fetch that failed"`
	Excerpt          string                 `json:"excerpt,omitempty" doc:"What the fetch answered, before any emit read it, bounded and masked of every secret the preview used"`
	ExcerptTruncated bool                   `json:"excerpt_truncated,omitempty" doc:"The answer was longer than the excerpt"`
	TookMs           int64                  `json:"took_ms" doc:"How long the poll took on the outpost"`
}

type previewDriverOutput struct {
	Body struct {
		Outpost string        `json:"outpost" doc:"The outpost that ran it"`
		Driver  string        `json:"driver,omitempty" doc:"The stored driver previewed; absent for an inline spec"`
		Target  string        `json:"target" doc:"Where the polls were sent"`
		Stored  bool          `json:"stored" doc:"Always false: a preview stores no sample"`
		Results []pollRunBody `json:"results" doc:"One per poll"`
	}
}

type runEndpointPollInput struct {
	Endpoint       string `path:"endpoint" doc:"The endpoint, as <component>/<endpoint name> or its id" example:"hq.west.level-2.huddle.$comp.panel-1/telnet"`
	Poll           string `path:"poll" doc:"The poll to run, by its function name" example:"status"`
	TimeoutSeconds int    `query:"timeout_seconds" minimum:"1" maximum:"30" doc:"How long the outpost may take (default 15, at most 30)"`
}

type runEndpointPollOutput struct {
	Body struct {
		Endpoint  string                 `json:"endpoint" doc:"The endpoint, by name"`
		Component string                 `json:"component,omitempty" doc:"Its component, by name"`
		Outpost   string                 `json:"outpost" doc:"The outpost that ran the poll"`
		Stored    bool                   `json:"stored" doc:"Always true: a run now lands its samples as a scheduled run does"`
		Poll      string                 `json:"poll" doc:"The poll that ran"`
		Samples   []collection.RunSample `json:"samples" doc:"What its emits extracted, landed as a scheduled run's are"`
		Faults    []string               `json:"faults,omitempty" doc:"Each emit that did not locate or type, or the fetch that failed, each landed as collection-failed"`
		TookMs    int64                  `json:"took_ms" doc:"How long the poll took on the outpost"`
	}
}

func registerOutpostRunRoutes(api huma.API, a *authenticator, gw storage.Gateway, runner OutpostRunner, runs *waitLimiter) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "validate-driver-spec",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/drivers:validate",
		Summary:     "Check a driver spec without saving it",
		Description: "Checks a driver spec by the rules a save applies (the strict parse, then validation against the live catalogs) and writes nothing. The answer lists every fault the validator can pin down, each pinned on the function it is in, the first always the fault a save would name; an empty list is a spec create-driver accepts. Gated by driver:read.",
	}, "driver", "read"), func(ctx context.Context, in *validateDriverInput) (*validateDriverOutput, error) {
		if len(in.Body.Spec) == 0 {
			return nil, huma.Error422UnprocessableEntity("spec is required")
		}
		findings, err := gw.DriverSpecFindings(ctx, in.Body.Spec)
		if err != nil {
			return nil, huma.Error500InternalServerError("validate spec")
		}
		out := &validateDriverOutput{}
		out.Body.Valid = len(findings) == 0
		out.Body.Findings = findings
		if out.Body.Findings == nil {
			out.Body.Findings = []driver.Finding{}
		}
		return out, nil
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID: "preview-driver",
		// A poll's request is whatever its spec says (a POST, any line), so a
		// preview can change the component it reaches: not read-only, and
		// destructive, though it stores nothing in omniglass.
		Extensions: mcpExposed(tooldef.Hints{Destructive: true, OpenWorld: true}),
		Method:     http.MethodPost,
		Path:       "/drivers:preview",
		Summary:    "Preview a driver spec's polls through an outpost",
		Description: "Runs a driver spec's polls once through the outpost named, against the target its inputs name, and answers with what each poll read: the samples its emits extracted, each emit that did not locate, and an excerpt of the raw answer, masked of every secret the preview used. Nothing is stored. The spec is a stored driver (driver) or an unsaved one (spec); an invalid spec is a 422 listing its findings, as validate-driver-spec gives them. A preview runs a poll that is its own request (http, https, an snmp get, a tcp line); a poll that rides a held session or a bound socket needs an attached endpoint (run-endpoint-poll). " +
			"A secret input must be one the caller may bind (secret:bind), since the preview hands it to the target named. A preview whose transport and target name an endpoint the outpost holds runs on that endpoint's lane, never beside its other requests and ahead of its scheduled polls; when that endpoint's gate is closed (refused, unreachable, or disrupted by a command), or the probe reads the target's host unreachable, it is a 409 naming the reason, and nothing is sent. An outpost that is not connected is a 503, one that does not answer in time a 504; too many runs in flight, here or on the outpost's operator lanes, is a 429. Audited on the outpost and on each secret used. Gated by driver:preview.",
	}, "driver", "preview"), "secret", "bind"), func(ctx context.Context, in *previewDriverInput) (*previewDriverOutput, error) {
		if runner == nil {
			return nil, huma.Error503ServiceUnavailable("no bus is wired, so no outpost can run a preview")
		}
		if (in.Body.Driver == "") == (len(in.Body.Spec) == 0) {
			return nil, huma.Error422UnprocessableEntity("give exactly one of driver (a stored driver, by name) or spec (an unsaved spec)")
		}
		if in.Body.Outpost == "" {
			return nil, huma.Error422UnprocessableEntity("outpost is required: the outpost that reaches the target runs the preview")
		}
		user := actorID(ctx)
		if !runs.acquire(user) {
			return nil, huma.NewError(http.StatusTooManyRequests, "too many on-demand runs are in flight; retry in a moment")
		}
		defer runs.release(user)
		plan, err := gw.PlanDriverPreview(ctx, user, storage.PreviewInput{
			Outpost: in.Body.Outpost, Driver: in.Body.Driver, Spec: in.Body.Spec, Inputs: in.Body.Inputs, Polls: in.Body.Polls,
			OutpostRead: a.scopeFor(ctx, "outpost", "read"),
			Secrets:     a.secretBind(ctx),
		})
		if err != nil {
			return nil, mapOutpostRunErr(err)
		}
		return runPreviewPlan(ctx, runner, plan, in.Body.TimeoutSeconds)
	})

	huma.Register(api, a.conditionalGated(a.gated(huma.Operation{
		OperationID: "test-component",
		// The same dry run as preview-driver: a poll's request is whatever the
		// driver says, so it can change the device it reaches.
		Extensions: cliExample(mcpExposed(tooldef.Hints{Destructive: true, OpenWorld: true}),
			`omniglass component test --location hq.lobby --product boreal-edge-55 --inputs '{"host":"10.20.4.31","community":"lobby-community"}'`),
		Method:  http.MethodPost,
		Path:    "/components:test",
		Summary: "Test a device before adding it as a component",
		Description: "Runs a driver's polls once against the device a new component would describe, before anything is saved, and answers as preview-driver does: the samples each poll read, each emit that did not locate, and an excerpt of the raw answer, masked of every secret the test used. No component, endpoint or sample is stored. It takes what the add-a-component form holds: where the component would sit (location), its product, the driver (absent, the product's driver), the inputs an attach would take, and an outpost pin; with no pin the server picks the outpost the new endpoint would be collected by, as create-endpoint does. " +
			"The caller must be able to add the component and its endpoint there: component:create and endpoint:create at the location (a 403 naming the one missing; with no location, both all-scoped), and secret:bind on each secret input, since the test hands it to the device. A location outside the caller's location:read is a 422. A driver the test cannot run before saving (a poll that rides a held session or a bound socket) or an endpoint the server would collect is a 422: add the component, then test its endpoint (run-endpoint-poll). The outpost's gates, its answers and its bounds are preview-driver's, and each outpost runs only a few tests and previews at once: past that it is a 429. Audited on the outpost and on each secret used. Gated by component:create.",
	}, "component", "create"), "secret", "bind"), func(ctx context.Context, in *testComponentInput) (*previewDriverOutput, error) {
		if runner == nil {
			return nil, huma.Error503ServiceUnavailable("no bus is wired, so no outpost can run a test")
		}
		if in.Body.Driver == "" && in.Body.Product == "" {
			return nil, huma.Error422UnprocessableEntity("give a driver, or a product that has one")
		}
		user := actorID(ctx)
		if !runs.acquire(user) {
			return nil, huma.NewError(http.StatusTooManyRequests, "too many on-demand runs are in flight; retry in a moment")
		}
		defer runs.release(user)
		plan, err := gw.PlanComponentTest(ctx, user, storage.ComponentTestInput{
			Location: in.Body.Location, Product: in.Body.Product, Driver: in.Body.Driver, Outpost: in.Body.Outpost,
			Inputs: in.Body.Inputs, Polls: in.Body.Polls,
			ComponentCreate: a.scopeFor(ctx, "component", "create"),
			EndpointCreate:  a.scopeFor(ctx, "endpoint", "create"),
			LocationRead:    a.scopeFor(ctx, "location", "read"),
			Secrets:         a.secretBind(ctx),
		})
		if err != nil {
			switch {
			case errors.Is(err, storage.ErrComponentTestForbidden):
				return nil, huma.Error403Forbidden(strings.TrimPrefix(err.Error(), "storage: component test forbidden: "))
			case errors.Is(err, storage.ErrLocationNotFound):
				return nil, huma.Error422UnprocessableEntity("location not found")
			case errors.Is(err, storage.ErrProductNotFound):
				return nil, huma.Error422UnprocessableEntity("product not found")
			}
			return nil, mapOutpostRunErr(err)
		}
		return runPreviewPlan(ctx, runner, plan, in.Body.TimeoutSeconds)
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "run-endpoint-poll",
		Extensions:  mcpExposed(tooldef.Hints{OpenWorld: true}),
		Method:      http.MethodPost,
		Path:        "/endpoints/{endpoint}/polls/{poll}:run",
		Summary:     "Run an endpoint's poll now",
		Description: "Runs one of an attached endpoint's polls now, on the outpost that holds the endpoint (the server, for an endpoint no outpost holds while server collection is on), outside its schedule (which is unchanged), and answers with what it read. The samples land as a scheduled run's do. The run waits for the endpoint's lane on the outpost, ahead of its scheduled polls and never beside another request to the endpoint; it borrows the endpoint's held session where it has one and honors its gate: a gated endpoint refuses the run with the gate's reason (409), a refusal, an unreachable reading from the endpoint's probe, or a disruptive command (a reboot) the run was queued behind, and nothing is sent. A poll the endpoint does not have is a 404 naming the polls it has; an endpoint nothing collects (no outpost, and server collection off) is a 409. An outpost that is not connected is a 503, one that does not answer in time a 504; too many runs in flight, here or on the outpost's operator lanes, is a 429. " +
			"Audited on the endpoint. Gated by endpoint:run; read and run scopes (through the component) drive the 404 versus 403 split.",
	}, "endpoint", "run"), func(ctx context.Context, in *runEndpointPollInput) (*runEndpointPollOutput, error) {
		if runner == nil {
			return nil, huma.Error503ServiceUnavailable("no bus is wired, so no outpost can run a poll now")
		}
		user := actorID(ctx)
		if !runs.acquire(user) {
			return nil, huma.NewError(http.StatusTooManyRequests, "too many on-demand runs are in flight; retry in a moment")
		}
		defer runs.release(user)
		run, err := gw.PlanEndpointRun(ctx, user, in.Endpoint, in.Poll,
			a.scopeFor(ctx, "endpoint", "read"), a.scopeFor(ctx, "endpoint", "run"))
		if err != nil {
			return nil, mapOutpostRunErr(err)
		}
		reply, err := runner.RunTaskNow(ctx, run.OutpostName, run.TaskID, runBudget(in.TimeoutSeconds))
		if err != nil {
			return nil, mapOutpostRunErr(err)
		}
		// The outpost's refusal text can quote what the device said.
		reply.Error = redact.Secrets(reply.Error, run.Sealed...)
		switch {
		case reply.Full:
			return nil, huma.NewError(http.StatusTooManyRequests, reply.Error)
		case reply.Pending:
			return nil, huma.Error409Conflict(reply.Error)
		case reply.Gated && reply.GateReason != "" && reply.GateReason != "refused":
			// A reason the endpoint's probe holds (#1650): the outpost's text
			// names it and how it reopens; no operator retry lifts it.
			return nil, huma.Error409Conflict("the endpoint is held, so the poll was not sent: " + reply.Error)
		case reply.Gated:
			return nil, huma.Error409Conflict("the endpoint is gated, so the poll was not sent: " + reply.Error + "; fix what refused it, or retry the endpoint (retry-endpoint)")
		case reply.Error != "":
			return nil, huma.Error502BadGateway("the outpost could not run the poll: " + reply.Error)
		case len(reply.Results) != 1:
			return nil, huma.Error502BadGateway("the outpost answered the run without its result")
		}
		out := &runEndpointPollOutput{}
		out.Body.Endpoint, out.Body.Component, out.Body.Outpost, out.Body.Stored = run.Endpoint, run.Component, storage.CollectorDisplay(run.OutpostName), true
		res := pollRunOf(reply.Results[0], run.Sealed)
		out.Body.Poll, out.Body.Samples, out.Body.Faults, out.Body.TookMs = res.Poll, res.Samples, res.Faults, res.TookMs
		return out, nil
	})
}

// newRunLimiter is the stricter class's limiter: the command waits' counter,
// with the on-demand run's own defaults.
func newRunLimiter(total, per int) *waitLimiter {
	if total <= 0 {
		total = defaultOutpostRuns
	}
	if per <= 0 {
		per = defaultOutpostRunsPerUser
	}
	return newWaitLimiter(total, per)
}

// runPreviewPlan asks the plan's outpost to run it and maps the answer, masked
// of every secret the plan carries: a preview's and a component test's alike.
func runPreviewPlan(ctx context.Context, runner OutpostRunner, plan *storage.PreviewPlan, seconds int) (*previewDriverOutput, error) {
	reply, err := runner.RunPreview(ctx, plan.OutpostName, plan.Tasks, plan.Sealed, runBudget(seconds))
	if err != nil {
		return nil, mapOutpostRunErr(err)
	}
	if reply.Full {
		return nil, huma.NewError(http.StatusTooManyRequests, reply.Error)
	}
	if reply.Gated {
		// The outpost's own gates hold the endpoint the preview resolves to,
		// or the target's host (#1650, #1249): it answered at once with
		// the reason and sent nothing, so this is no gateway fault.
		return nil, huma.Error409Conflict("the outpost held the preview, so nothing was sent: " + redact.Secrets(reply.Error, plan.Sealed...))
	}
	if reply.Error != "" {
		return nil, huma.Error502BadGateway("the outpost could not run the preview: " + redact.Secrets(reply.Error, plan.Sealed...))
	}
	out := &previewDriverOutput{}
	out.Body.Outpost, out.Body.Driver, out.Body.Target = plan.OutpostName, plan.Driver, plan.Target
	out.Body.Results = make([]pollRunBody, 0, len(reply.Results))
	for _, r := range reply.Results {
		out.Body.Results = append(out.Body.Results, pollRunOf(r, plan.Sealed))
	}
	return out, nil
}

// runBudget is a run's budget: the caller's, else the default.
func runBudget(seconds int) time.Duration {
	if seconds <= 0 {
		seconds = defaultRunSeconds
	}
	return time.Duration(seconds) * time.Second
}

// pollRunOf maps an outpost's result for one poll onto the answer, masked of the
// secrets given wherever the answer could echo them.
func pollRunOf(r collection.RunResult, sealed []string) pollRunBody {
	b := pollRunBody{Poll: r.Function, Samples: r.Samples, TookMs: r.TookMs,
		Excerpt: redact.Secrets(r.Excerpt, sealed...), ExcerptTruncated: r.ExcerptTruncated}
	if b.Samples == nil {
		b.Samples = []collection.RunSample{}
	}
	for i := range b.Samples {
		b.Samples[i].Text = redact.Secrets(b.Samples[i].Text, sealed...)
		b.Samples[i].Instance = redact.Secrets(b.Samples[i].Instance, sealed...)
		for k, v := range b.Samples[i].Labels {
			b.Samples[i].Labels[k] = redact.Secrets(v, sealed...)
		}
		if id := b.Samples[i].RecordKey; id != nil {
			b.Samples[i].RecordKey = &collection.RunRecordKey{Key: id.Key, Value: redact.Secrets(id.Value, sealed...)}
		}
	}
	for _, f := range r.Faults {
		b.Faults = append(b.Faults, redact.Secrets(f, sealed...))
	}
	return b
}

// mapOutpostRunErr maps the planning and the outpost's refusals onto the answer.
func mapOutpostRunErr(err error) error {
	var findings *storage.SpecFindingsError
	if errors.As(err, &findings) {
		details := make([]error, 0, len(findings.Findings))
		for _, f := range findings.Findings {
			loc := "body.spec"
			if f.Function != "" {
				loc += " (" + f.Kind + " " + f.Function + ")"
			}
			details = append(details, &huma.ErrorDetail{Message: f.Message, Location: loc})
		}
		return huma.Error422UnprocessableEntity("the spec does not validate: "+findings.Findings[0].Message, details...)
	}
	switch {
	case errors.Is(err, collection.ErrOutpostRelease):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, collection.ErrOutpostAbsent):
		return huma.Error503ServiceUnavailable("the outpost is not connected, so it cannot run this now")
	case errors.Is(err, collection.ErrOutpostTimeout):
		return huma.Error504GatewayTimeout("the outpost did not answer within the run's budget")
	case errors.Is(err, collection.ErrTaskNotOnWorklist):
		return huma.Error409Conflict("the poll is not on its outpost's worklist (disabled, or moved); read the endpoint and retry")
	case errors.Is(err, storage.ErrSecretForbidden):
		return huma.Error403Forbidden(strings.TrimPrefix(err.Error(), "storage: "))
	case errors.Is(err, storage.ErrPreviewUnsupported), errors.Is(err, storage.ErrAttachInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: "))
	case errors.Is(err, storage.ErrNoSuchPoll):
		return huma.Error404NotFound(strings.TrimPrefix(strings.TrimPrefix(err.Error(), "storage: "), "no such poll: "))
	case errors.Is(err, storage.ErrEndpointUnplaced):
		return huma.Error409Conflict(strings.TrimPrefix(strings.TrimPrefix(err.Error(), "storage: "), "endpoint unplaced: "))
	case errors.Is(err, storage.ErrOutpostNotFound):
		return huma.Error404NotFound("outpost not found")
	case errors.Is(err, storage.ErrOutpostForbidden):
		return huma.Error403Forbidden("a preview names an outpost, and outposts need an all-scope outpost:read")
	case errors.Is(err, storage.ErrTypeNotFound):
		return huma.Error404NotFound("driver not found")
	}
	return mapEndpointErr(err)
}
