package outpost

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

func snmpPreviewTask() collection.TaskSpec {
	return collection.TaskSpec{
		ID: "preview-1", Mode: "poll", Transport: "snmp", EndpointName: "preview",
		EndpointParams: json.RawMessage(`{"target":"10.20.4.40:161"}`),
		Spec: json.RawMessage(`{"driver": "preview", "function": "scalars",
			"request": {"get": ["1.3.6.1.2.1.1.1.0", "1.3.6.1.2.1.1.3.0"]},
			"emits": [
				{"name": "model-number", "lane": "property", "extract": {"oid": "1.3.6.1.2.1.1.1.0"}},
				{"name": "uptime", "lane": "metric", "extract": {"oid": "1.3.6.1.9.9"}}
			]}`),
		Secrets: map[string]map[string]string{"community": {"community": "lab-public"}},
	}
}

// A preview reads its poll once and answers with what it read, beside the
// raw answer and each emit that did not locate, and holds no session of its
// own: nothing an endpoint holds is touched (#1163).
func TestPreviewRunAnswersWhatThePollRead(t *testing.T) {
	t.Parallel()
	runner := &collection.Runner{SNMP: fakeGetter{res: map[string]string{"1.3.6.1.2.1.1.1.0": "Boreal Edge 86", "1.3.6.1.2.1.1.3.0": "812"}}}
	reply := previewRun(t.Context(), runner, nil, []collection.TaskSpec{snmpPreviewTask()}, nil, 5*time.Second)
	if reply.Error != "" || len(reply.Results) != 1 {
		t.Fatalf("reply = %+v", reply)
	}
	res := reply.Results[0]
	if res.Function != "scalars" || len(res.Samples) != 1 || res.Samples[0].Name != "model-number" || res.Samples[0].Text != "Boreal Edge 86" {
		t.Errorf("result samples = %+v", res)
	}
	if len(res.Faults) != 1 || !strings.Contains(res.Faults[0], "uptime") {
		t.Errorf("faults = %v, want the emit that did not locate", res.Faults)
	}
	if !strings.Contains(res.Excerpt, "1.3.6.1.2.1.1.1.0 = Boreal Edge 86") {
		t.Errorf("excerpt = %q, want the raw answer", res.Excerpt)
	}
}

// What a preview cannot run without an endpoint faults naming why, and a
// fetch that fails is a fault with no samples.
func TestPreviewRunRefusesWhatOnlyAnEndpointHolds(t *testing.T) {
	t.Parallel()
	udp := snmpPreviewTask()
	udp.Transport = "udp"
	_, faults, _, _ := collectPreviewTask(t.Context(), &collection.Runner{}, udp, nil)
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), "udp") {
		t.Errorf("udp preview faults = %v", faults)
	}
	held := snmpPreviewTask()
	held.Transport = "tcp"
	held.Session = &driver.SessionSpec{}
	_, faults, _, _ = collectPreviewTask(t.Context(), &collection.Runner{}, held, nil)
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), "held session") {
		t.Errorf("held-session preview faults = %v", faults)
	}
	_, faults, excerpt, _ := collectPreviewTask(t.Context(), &collection.Runner{SNMP: fakeGetter{err: errTimeout{}}}, snmpPreviewTask(), nil)
	if len(faults) != 1 || excerpt != "" {
		t.Errorf("a failed fetch = %v %q", faults, excerpt)
	}
}

// A run now refuses a task that is not a driver poll, before anything runs.
func TestRunNowRefusesANonPoll(t *testing.T) {
	t.Parallel()
	probe := snmpPreviewTask()
	probe.Mode = "probe"
	if r := runNowTask(t.Context(), nil, "edge", &collection.Runner{}, nil, newPollSchedule(), nil, probe, time.Now().Add(time.Second)); r.Error == "" {
		t.Errorf("a non-poll run = %+v, want a refusal", r)
	}
}

type errTimeout struct{}

func (errTimeout) Error() string { return "i/o timeout" }

// A run now lands what a scheduled run would: an event or a log line that has
// not changed since the last run, scheduled or now, is not landed again, and
// what a run now lands is what the next scheduled run compares against (the
// #1145 change memory, shared). The answer still carries every sample.
func TestRunNowSharesTheChangeMemory(t *testing.T) {
	t.Parallel()
	sched := newPollSchedule()
	ev := collection.Sample{Name: "last-error", Lane: driver.LaneEvent, Text: "A"}
	first := landableRun(sched, "t1", []collection.Sample{ev})
	if len(first) != 1 {
		t.Fatalf("first run lands %v, want the event", first)
	}
	sched.commitChanged("t1", first) // published, as runNowTask commits it
	if got := landableRun(sched, "t1", []collection.Sample{ev}); len(got) != 0 {
		t.Fatalf("an unchanged event landed again: %v", got)
	}
	if got := sched.changed("t1", []collection.Sample{ev}); len(got) != 0 {
		t.Fatalf("the scheduled path would land the run's event again: %v", got)
	}
	metric := collection.Sample{Name: "uptime", Value: 1}
	if got := landableRun(sched, "t1", []collection.Sample{metric, metric}); len(got) != 2 {
		t.Fatalf("metrics are not change-held: %v", got)
	}
}

// A preview's excerpt is scrubbed of its credential before it is cut, in
// every form an answer echoes it: a secret straddling the cut leaves no prefix
// behind, and a basic credential's header value is masked too.
func TestPreviewExcerptIsScrubbedBeforeTheCut(t *testing.T) {
	t.Parallel()
	secret := "straddle-s3cret"
	body := strings.Repeat("x", collection.ExcerptLimit-6) + secret + " Authorization: Basic YWRtaW46c3RyYWRkbGUtczNjcmV0"
	got, _ := previewExcerpt(driver.Payload{Text: body}, &driver.HTTPCredential{Scheme: driver.SchemeBasic, Username: "admin", Password: secret}, nil)
	if strings.Contains(got, "strad") {
		t.Errorf("the excerpt keeps a prefix of the secret at the cut: %q", got[len(got)-20:])
	}
	short, _ := previewExcerpt(driver.Payload{Text: "echo Authorization: Basic YWRtaW46c3RyYWRkbGUtczNjcmV0 and " + secret}, &driver.HTTPCredential{Scheme: driver.SchemeBasic, Username: "admin", Password: secret}, nil)
	if strings.Contains(short, secret) || strings.Contains(short, "YWRtaW46c3RyYWRkbGUtczNjcmV0") {
		t.Errorf("the excerpt carries the credential: %q", short)
	}
	snmp, _ := previewExcerpt(driver.Payload{Values: map[string]string{"1.3.6.1.4.1.9.1": "community=lab-public"}}, nil, []string{"lab-public"})
	if strings.Contains(snmp, "lab-public") {
		t.Errorf("an snmp excerpt carries the community: %q", snmp)
	}
}

// A run now's change memory is committed only once its landing is published:
// a landing that failed to publish is offered again by the next run.
func TestRunNowCommitsOnlyWhatPublished(t *testing.T) {
	t.Parallel()
	sched := newPollSchedule()
	ev := collection.Sample{Name: "last-error", Lane: driver.LaneEvent, Text: "B"}
	landed := landableRun(sched, "t1", []collection.Sample{ev})
	if len(landed) != 1 {
		t.Fatalf("landable = %v", landed)
	}
	// The publish failed, so nothing was committed: the event is still owed.
	if got := sched.changed("t1", []collection.Sample{ev}); len(got) != 1 {
		t.Fatalf("an unpublished landing was committed: %v", got)
	}
	sched.commitChanged("t1", landed)
	if got := sched.changed("t1", []collection.Sample{ev}); len(got) != 0 {
		t.Fatalf("a published landing was not committed: %v", got)
	}
}

// heldGetter answers each get only once release closes, counting the gets
// that have started.
type heldGetter struct {
	release chan struct{}
	started chan struct{}
}

func (g heldGetter) Get(ctx context.Context, _, _ string, _ []string, _ time.Duration) (map[string]string, error) {
	g.started <- struct{}{}
	select {
	case <-g.release:
	case <-ctx.Done():
	}
	return map[string]string{"1.3.6.1.2.1.1.1.0": "Boreal Edge 86"}, nil
}

// An outpost runs only so many previews at once (#3871): a preview that names
// no endpoint the outpost holds takes no lane, so the lanes' cap never
// bounded it. Past the outpost's own cap one is refused at once, with a plain
// reason, and a slot frees when a preview answers.
func TestPreviewsInFlightAreCappedPerOutpost(t *testing.T) {
	t.Parallel()
	g := heldGetter{release: make(chan struct{}), started: make(chan struct{}, 8)}
	runner := &collection.Runner{SNMP: g}
	rt := runRoute{outpost: "edge", runner: runner, sessions: newSessionManager(nil, sessionHooks{}), previews: newPreviewSlots(2)}
	req := collection.RunRequest{Kind: collection.RunPreview, TimeoutMs: 5000, Tasks: []collection.TaskSpec{snmpPreviewTask()}}
	got := &replies{}
	for range 2 {
		takeRun(t.Context(), rt, req, got.respond)
	}
	for range 2 {
		<-g.started
	}
	takeRun(t.Context(), rt, req, got.respond)
	if all := got.all(); len(all) != 1 || !all[0].Full || !strings.Contains(all[0].Error, "2 previews at once") {
		t.Fatalf("a third preview answered %+v, want refused as full, naming the cap", all)
	}
	close(g.release)
	deadline := time.Now().Add(5 * time.Second)
	for len(got.all()) < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	takeRun(t.Context(), rt, req, got.respond)
	for len(got.all()) < 4 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	all := got.all()
	if len(all) != 4 || all[3].Full || all[3].Error != "" {
		t.Fatalf("a preview after the others answered = %+v, want it run", all)
	}
}
