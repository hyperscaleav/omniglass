package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The log read BFF: a per-component stream of raw log lines (ADR-0066), the raw
// arrival lane, distinct from the typed event sink. A log line is untyped text a
// rule may later derive an event from; most never do. A plain typed Huma GET,
// gated by component:read and scope-injected through GetComponent (an out-of-scope
// component is a non-disclosing 404). Read-only.

const (
	logHistoryWindow = 24 * time.Hour // the default range, when neither since nor until is given
	logReadLimit     = 200
)

type logBody struct {
	TS            time.Time              `json:"ts" doc:"The line's time: the one it carried when its collector read it from the line, else when it arrived"`
	ReceivedAt    *time.Time             `json:"received_at,omitempty" doc:"When the server received the line, beside the time it claims; absent for a line stored before it was recorded"`
	Source        string                 `json:"source,omitempty" doc:"The channel the line arrived on (e.g. syslog)"`
	Severity      string                 `json:"severity,omitempty" doc:"The line's severity, when classified"`
	Facility      string                 `json:"facility,omitempty" doc:"The line's facility, when classified"`
	Instance      string                 `json:"instance,omitempty" doc:"The endpoint that collected the line, when an outpost collected it"`
	Message       string                 `json:"message" doc:"The raw log text"`
	Attributes    json.RawMessage        `json:"attributes,omitempty" doc:"Structured fields parsed from the line, when present"`
	Labels        json.RawMessage        `json:"labels,omitempty" doc:"Freeform classification labels, when present"`
	CorrelationID string                 `json:"correlation_id,omitempty" doc:"Threads related lines and their derived events"`
	ManagedBy     *upstreamComponentBody `json:"managed_by,omitempty" doc:"The component that manages this one and the line came through (#3739), by its current name, label and id: the component that reported it for this one. The id is left out when the caller may not read that component. Absent for a line the component reported itself, and when scheduled_by is set"`
	ScheduledBy   *upstreamComponentBody `json:"scheduled_by,omitempty" doc:"The component that schedules this one and the line came through (#3739), named as managed_by names its component. Absent otherwise"`
}

type logsOutput struct {
	Body struct {
		Component string    `json:"component"`
		Logs      []logBody `json:"logs"`
		Sources   []string  `json:"sources" doc:"The channels the window's lines arrived on, whatever the filter: the source filter's choices"`
	}
}

// The log reads' filter (#1145): a severity threshold on the canonical RFC
// 5424 set and an exact source. Spelled out on each input, since Huma reads
// parameters off an input's own fields.
type componentLogsInput struct {
	Name     string    `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
	Severity string    `query:"severity" enum:"emergency,alert,critical,error,warning,notice,info,debug" doc:"Only lines at this severity or more severe (RFC 5424's eight levels); a line with no severity is left out"`
	Source   string    `query:"source" maxLength:"100" doc:"Only lines that arrived on this channel"`
	Q        string    `query:"q" maxLength:"200" doc:"Only lines whose message contains this text, case-insensitively"`
	Since    time.Time `query:"since" doc:"Only the lines at or after this RFC 3339 time. Defaults to 24 hours before until, or before now when until is absent" example:"2026-11-23T00:00:00Z"`
	Until    time.Time `query:"until" doc:"Only the lines at or before this RFC 3339 time. Defaults to now; must not be earlier than since" example:"2026-11-24T00:00:00Z"`
}

func (in *componentLogsInput) filter() storage.LogFilter {
	return storage.LogFilter{Severity: in.Severity, Source: in.Source, Text: in.Q}
}

type systemLogsInput struct {
	Name     string    `path:"name" doc:"The system's name, or a dotted address (e.g. boi.17c.$sys.av)"`
	Severity string    `query:"severity" enum:"emergency,alert,critical,error,warning,notice,info,debug" doc:"Only lines at this severity or more severe (RFC 5424's eight levels); a line with no severity is left out"`
	Source   string    `query:"source" maxLength:"100" doc:"Only lines that arrived on this channel"`
	Q        string    `query:"q" maxLength:"200" doc:"Only lines whose message contains this text, case-insensitively"`
	Since    time.Time `query:"since" doc:"Only the lines at or after this RFC 3339 time. Defaults to 24 hours before until, or before now when until is absent" example:"2026-11-23T00:00:00Z"`
	Until    time.Time `query:"until" doc:"Only the lines at or before this RFC 3339 time. Defaults to now; must not be earlier than since" example:"2026-11-24T00:00:00Z"`
}

func (in *systemLogsInput) filter() storage.LogFilter {
	return storage.LogFilter{Severity: in.Severity, Source: in.Source, Text: in.Q}
}

type outpostLogsOutput struct {
	Body struct {
		Outpost string    `json:"outpost"`
		Logs    []logBody `json:"logs"`
	}
}

// logBodies maps stored log rows to the wire body. Shared by the component and
// outpost reads: both are the same raw log line, only the owner differs.
func logBodies(rows []storage.LogLine) []logBody {
	out := make([]logBody, 0, len(rows))
	for _, l := range rows {
		managed, scheduled := lineUpstream(l)
		out = append(out, logBody{
			TS:            l.TS,
			ReceivedAt:    l.ReceivedAt,
			Source:        l.Source,
			Severity:      l.Severity,
			Facility:      l.Facility,
			Instance:      l.Instance,
			Message:       l.Message,
			Attributes:    json.RawMessage(l.Attributes),
			Labels:        json.RawMessage(l.Labels),
			CorrelationID: l.CorrelationID,
			ManagedBy:     managed,
			ScheduledBy:   scheduled,
		})
	}
	return out
}

// lineUpstream is the component a stored line came through, in the field its
// relationship says; neither for a line its component reported itself or one
// whose upstream component is deleted (no name left).
func lineUpstream(l storage.LogLine) (managed, scheduled *upstreamComponentBody) {
	if l.Upstream == "" {
		return nil, nil
	}
	return upstreamFields(&upstreamComponentBody{NameRef: NameRef{Name: l.Upstream}, ID: l.UpstreamID}, l.UpstreamThrough)
}

// logUpstreamRefs is every upstream component a page of lines names, for
// scrubUpstreams.
func logUpstreamRefs(managed, scheduled func(i int) *upstreamComponentBody, n int) []*upstreamComponentBody {
	var refs []*upstreamComponentBody
	for i := 0; i < n; i++ {
		refs = append(refs, managed(i), scheduled(i))
	}
	return refs
}

// registerLogRoutes wires the per-component raw-log read, the operator-facing
// surface over the ingest lane.
func registerLogRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-logs",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/logs",
		Summary:     "List a component's recent log lines",
		Description: "Returns the component's recent raw log lines (the ingest lane of ADR-0066, distinct from typed events), newest first, over the since..until range (the last 24 hours when neither is given; since after until is a 400), narrowed by an optional severity threshold and source, with the sources the window carries. A service's own lines include those it reported about records nothing links yet, for a caller who may update it. Gated by component:read; an out-of-scope component is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *componentLogsInput) (*logsOutput, error) {
		rng, err := historyRange(in.Since, in.Until, logHistoryWindow)
		if err != nil {
			return nil, err
		}
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		// What a service reported about records nothing links is for whoever
		// may update it, here as on its unmatched list.
		filter := in.filter()
		if _, err := gw.GetComponent(ctx, comp.ID, a.scopeFor(ctx, "component", "update")); err == nil {
			filter.Unlinked = true
		} else if !errors.Is(err, storage.ErrComponentNotFound) {
			return nil, huma.Error500InternalServerError("read logs")
		}
		rows, err := gw.ListComponentLogs(ctx, comp.ID, rng, logReadLimit, filter)
		if err != nil {
			// mapRefErr first: comp.ID is always a uuid (GetComponent above
			// already resolved it), so ListComponentLogs's own resolve can
			// never actually be ambiguous today, but this is the same
			// bare-name resolver every other component route runs through,
			// and a future caller that passes a name instead of comp.ID must
			// not silently regress to a 500 (ruling 1, #627).
			if refErr, ok := mapRefErr(err); ok {
				return nil, refErr
			}
			return nil, huma.Error500InternalServerError("read logs")
		}
		sources, err := gw.ListComponentLogSources(ctx, comp.ID, rng, filter.Unlinked)
		if err != nil {
			return nil, huma.Error500InternalServerError("read log sources")
		}
		out := &logsOutput{}
		out.Body.Component = comp.Name
		out.Body.Logs = logBodies(rows)
		ls := out.Body.Logs
		refs := logUpstreamRefs(func(i int) *upstreamComponentBody { return ls[i].ManagedBy }, func(i int) *upstreamComponentBody { return ls[i].ScheduledBy }, len(ls))
		if err := a.scrubUpstreams(ctx, gw, refs); err != nil {
			return nil, huma.Error500InternalServerError("read logs")
		}
		out.Body.Sources = nonNilStrings(sources)
		return out, nil
	})

	// The outpost self-log read (ADR-0066): an outpost's own operational log lines, the
	// same raw lane but owner-bound to the outpost. Gated by outpost:read and scope-injected
	// through GetOutpost; an out-of-scope outpost is a non-disclosing 404.
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-outpost-logs",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/outposts/{name}/logs",
		Summary:     "List an outpost's recent self-logs",
		Description: "Returns the outpost's own recent operational log lines (the raw ingest lane of ADR-0066, owner-bound to the outpost), newest first, over the since..until range (the last 24 hours when neither is given; since after until is a 400). Gated by outpost:read; an out-of-scope outpost is a non-disclosing 404.",
	}, "outpost", "read"), func(ctx context.Context, in *outpostPathInput) (*outpostLogsOutput, error) {
		n, err := gw.GetOutpost(ctx, in.Name, a.scopeFor(ctx, "outpost", "read"))
		if err != nil {
			return nil, mapOutpostErr(err)
		}
		rows, err := gw.ListOutpostLogs(ctx, n.Name, storage.Trailing(logHistoryWindow), logReadLimit)
		if err != nil {
			return nil, huma.Error500InternalServerError("read outpost logs")
		}
		out := &outpostLogsOutput{}
		out.Body.Outpost = n.Name
		out.Body.Logs = logBodies(rows)
		return out, nil
	})
}

// The system-scoped read (#793): the system's own lines and its members' raw
// lines merged, a member's naming its writer. The workspace's Logs tab.
// Spelled out for the same reason systemEventBody is: Huma does not flatten
// an embedded struct into the schema.
type systemLogBody struct {
	TS            time.Time              `json:"ts" doc:"The line's time: the one it carried when its collector read it from the line, else when it arrived"`
	ReceivedAt    *time.Time             `json:"received_at,omitempty" doc:"When the server received the line, beside the time it claims; absent for a line stored before it was recorded"`
	Source        string                 `json:"source,omitempty" doc:"The channel the line arrived on (e.g. syslog)"`
	Severity      string                 `json:"severity,omitempty" doc:"The line's severity, when classified"`
	Facility      string                 `json:"facility,omitempty" doc:"The line's facility, when classified"`
	Instance      string                 `json:"instance,omitempty" doc:"The endpoint that collected the line, when an outpost collected it"`
	Message       string                 `json:"message" doc:"The raw log text"`
	Attributes    json.RawMessage        `json:"attributes,omitempty" doc:"Structured fields parsed from the line, when present"`
	Labels        json.RawMessage        `json:"labels,omitempty" doc:"Freeform classification labels, when present"`
	CorrelationID string                 `json:"correlation_id,omitempty" doc:"Threads related lines and their derived events"`
	Component     string                 `json:"component" doc:"The member component the line is about; empty for a line about the system itself"`
	ManagedBy     *upstreamComponentBody `json:"managed_by,omitempty" doc:"The component that manages what the line is about and the line came through (#3739), by its current name, label and id. The id is left out when the caller may not read that component. Absent for a line the member reported itself, and when scheduled_by is set"`
	ScheduledBy   *upstreamComponentBody `json:"scheduled_by,omitempty" doc:"The component that schedules what the line is about and the line came through (#3739), named as managed_by names its component. Absent otherwise"`
}

type systemLogsOutput struct {
	Body struct {
		System  string          `json:"system"`
		Logs    []systemLogBody `json:"logs"`
		Sources []string        `json:"sources" doc:"The channels the window's lines arrived on, whatever the filter: the source filter's choices"`
	}
}

func registerSystemLogRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-system-logs",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/systems/{name}/logs",
		Summary:     "List a system's recent log lines, members included",
		Description: "Returns the system's own log lines, those a service reported about it, and the raw log lines of the members the caller's component:read admits, merged newest first, over the since..until range (the last 24 hours when neither is given; since after until is a 400) and capped, each member's line naming the component that wrote it, narrowed by an optional severity threshold and source, with the sources those lines carry in the window. Gated by system:read; an out-of-scope system is a non-disclosing 404.",
	}, "system", "read"), func(ctx context.Context, in *systemLogsInput) (*systemLogsOutput, error) {
		rng, err := historyRange(in.Since, in.Until, logHistoryWindow)
		if err != nil {
			return nil, err
		}
		sys, err := gw.GetSystem(ctx, in.Name, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			return nil, mapSystemErr(err)
		}
		rows, err := gw.ListSystemLogs(ctx, sys.ID, rng, logReadLimit, in.filter(), a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, huma.Error500InternalServerError("read system logs")
		}
		sources, err := gw.ListSystemLogSources(ctx, sys.ID, rng, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, huma.Error500InternalServerError("read system log sources")
		}
		out := &systemLogsOutput{}
		out.Body.System = sys.Name
		out.Body.Sources = nonNilStrings(sources)
		out.Body.Logs = make([]systemLogBody, 0, len(rows))
		for _, l := range rows {
			managed, scheduled := lineUpstream(l)
			out.Body.Logs = append(out.Body.Logs, systemLogBody{
				TS: l.TS, ReceivedAt: l.ReceivedAt, Source: l.Source, Severity: l.Severity, Facility: l.Facility, Instance: l.Instance,
				Message: l.Message, Attributes: l.Attributes, Labels: l.Labels, CorrelationID: l.CorrelationID,
				Component: l.Component, ManagedBy: managed, ScheduledBy: scheduled,
			})
		}
		ls := out.Body.Logs
		refs := logUpstreamRefs(func(i int) *upstreamComponentBody { return ls[i].ManagedBy }, func(i int) *upstreamComponentBody { return ls[i].ScheduledBy }, len(ls))
		if err := a.scrubUpstreams(ctx, gw, refs); err != nil {
			return nil, huma.Error500InternalServerError("read system logs")
		}
		return out, nil
	})
}

// nonNilStrings keeps an empty list an empty JSON array, never null.
func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
