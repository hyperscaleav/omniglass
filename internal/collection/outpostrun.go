package collection

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// The on-demand outpost run (#1163, ADR-1163): the server asks an outpost to run
// work once, now, and answers its caller with what the run read. One
// primitive, two outcomes: a preview runs polls of a spec no endpoint holds
// yet and stores nothing, and a run now runs an attached endpoint's poll
// outside its schedule and lands its samples as a scheduled run does. It is a
// request the server makes and the outpost answers once (the simulator
// operation's shape), not the command wire's pull: a run is wanted now or not
// at all, so an outpost that is not there is an answer, never a queued run.

// RunSubject is where the server asks an outpost to run work now (request-reply,
// the server requesting). The outpost subscribes with its own grant and answers
// each request once.
func RunSubject(outpost string) string { return subjectPrefix + "run." + outpost }

// The answers a run gets when the outpost does not run it.
var (
	// ErrOutpostAbsent: the outpost is not connected (no one listens on its run
	// subject).
	ErrOutpostAbsent = errors.New("the outpost is not connected")
	// ErrOutpostRelease is a run not sent because the outpost runs another
	// release (#3403).
	ErrOutpostRelease = errors.New("the outpost needs an update")
	// ErrOutpostTimeout: the outpost did not answer within the run's budget.
	ErrOutpostTimeout = errors.New("the outpost did not answer in time")
	// ErrTaskNotOnWorklist: the task is not on the outpost's worklist (disabled,
	// or its endpoint moved since it was resolved).
	ErrTaskNotOnWorklist = errors.New("the task is not on the outpost's worklist")
)

// The two outcomes of a run.
const (
	// RunPreview runs the tasks and answers with what they read; nothing is
	// published, so nothing is stored.
	RunPreview = "preview"
	// RunNow runs an attached endpoint's poll task as a scheduled run would,
	// landing its samples, and answers with what it read.
	RunNow = "run"
)

// RunRequest is one run asked of an outpost: its outcome, the tasks to run (each
// as a worklist delivers it, its secret inputs unsealed), and how long the
// whole run may take.
type RunRequest struct {
	Kind      string     `json:"kind"`
	Tasks     []TaskSpec `json:"tasks"`
	TimeoutMs int64      `json:"timeout_ms,omitempty"`
	// Mask is a preview's secret field values (the tasks carry every field,
	// a username among them, and only these are secret), which the outpost
	// scrubs from the excerpt before it cuts it.
	Mask []string `json:"mask,omitempty"`
}

// RunSample is one sample as the run wire carries it: a metric's number, a
// property's text, an event's or a log line's lane and message.
type RunSample struct {
	Name string `json:"name" doc:"The key the emit landed"`
	// Instance is the row the sample is a value of (#2889): a table's row,
	// or a static name[instance] emit's instance.
	Instance string            `json:"instance,omitempty" doc:"Which value of the key the sample is (a table's row, an outlet or a port; a static name[instance] emit's instance); absent for the key's own value"`
	Lane     string            `json:"lane,omitempty" doc:"event or log for an event or a log line; absent for a metric or a property"`
	Value    *float64          `json:"value,omitempty" doc:"A metric's number"`
	Text     string            `json:"text,omitempty" doc:"A property's value, or an event's or log line's message"`
	Labels   map[string]string `json:"labels,omitempty" doc:"The sample's labels"`
	TS       time.Time         `json:"ts" doc:"When the sample was taken"`
	// RecordKey is the record a driver function read the sample from (#1386).
	RecordKey *RunRecordKey `json:"record_key,omitempty" doc:"The record the sample came from (a key and its value), when its function names one; the sample lands on the system or component the service's observation relationship for that record points at"`
}

// RunRecordKey is a sample's record on the run wire (#1386).
type RunRecordKey struct {
	Key   string `json:"key" doc:"The record's key, a registered property type"`
	Value string `json:"value" doc:"The service's own id for the record"`
}

// RunSampleOf maps a collected sample onto the run wire.
func RunSampleOf(s Sample) RunSample {
	out := RunSample{Name: s.Name, Instance: s.Instance, Lane: s.Lane, Labels: s.Labels, TS: s.TS}
	if s.Identity != nil {
		out.RecordKey = &RunRecordKey{Key: s.Identity.Key, Value: s.Identity.Value}
	}
	if s.IsText || s.Lane != "" {
		out.Text = s.Text
	} else {
		v := s.Value
		out.Value = &v
	}
	return out
}

// RunResult is what one task's run read: its samples, the faults it met (each
// an emit that did not locate or type, or the fetch that failed), and an
// excerpt of the answer its fetch got, before any emit read it.
type RunResult struct {
	TaskID           string      `json:"task_id"`
	Function         string      `json:"function"`
	Samples          []RunSample `json:"samples"`
	Faults           []string    `json:"faults,omitempty"`
	Excerpt          string      `json:"excerpt,omitempty"`
	ExcerptTruncated bool        `json:"excerpt_truncated,omitempty"`
	TookMs           int64       `json:"took_ms"`
}

// RunReply is the outpost's answer to a run: a result per task, or, when the run
// could not start, why (Gated when the endpoint's gate holds and so refused
// the run, the gate's refusal in Error; Pending when its stream is still on
// its first attempt).
type RunReply struct {
	Results []RunResult `json:"results,omitempty"`
	Error   string      `json:"error,omitempty"`
	Gated   bool        `json:"gated,omitempty"`
	// GateReason names the kind of reason holding the gate (refused,
	// unreachable, disrupted) when Gated, so the server answers with the cause (#1650).
	GateReason string `json:"gate_reason,omitempty"`
	// Pending is a run now held back because the endpoint's stream is still
	// making its first attempt (#1038), or its held session is still making
	// its first connection (#2755): nothing has refused it yet.
	Pending bool `json:"pending,omitempty"`
	// Full is a run the outpost refused unrun because its operator lanes are
	// at their cap (#1249): overload, answered at once and never queued.
	Full bool `json:"full,omitempty"`
}

// ExcerptLimit bounds a run's excerpt of an answer.
const ExcerptLimit = 4096

// PayloadExcerpt renders what a fetch answered, bounded to max bytes and cut
// on a rune boundary: an snmp answer as one line per oid in order, any other
// as its text. cut reports that the answer was longer.
func PayloadExcerpt(p driver.Payload, max int) (excerpt string, cut bool) {
	var s string
	if len(p.Values) > 0 || p.Walked != nil {
		oids := make([]string, 0, len(p.Values))
		for oid := range p.Values {
			oids = append(oids, oid)
		}
		sort.Strings(oids)
		lines := make([]string, 0, len(oids))
		for _, oid := range oids {
			lines = append(lines, oid+" = "+p.Values[oid])
		}
		if p.Walked != nil {
			// A walk's cells (#2853), after the get's, in the order the
			// agent walked them.
			cells := map[string]string{}
			for col, rows := range p.Walked.Columns {
				for idx, v := range rows {
					cells[col+"."+idx] = v
				}
			}
			walked := make([]string, 0, len(cells))
			for oid := range cells {
				walked = append(walked, oid)
			}
			slices.SortFunc(walked, driver.CompareOIDs)
			for _, oid := range walked {
				lines = append(lines, oid+" = "+cells[oid])
			}
		}
		s = strings.Join(lines, "\n")
	} else {
		s = p.Text
		if s == "" && len(p.Body) > 0 {
			s = string(p.Body)
		}
	}
	if len(s) <= max {
		return s, false
	}
	cutAt := max
	for cutAt > 0 && !utf8.RuneStart(s[cutAt]) {
		cutAt--
	}
	return s[:cutAt], true
}
