package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What a service reported on others (#3739): a service's own page shows the
// values, events and log lines it sent that landed on another component or a
// system, the other side of a value's observed_by. Each read starts from the
// service's observation relationships, ended ones too, so past data still
// shows. It needs component:read on the service, and on each owner the view of
// that owner's tier (component:read or system:read); what landed on an owner
// the caller cannot view is counted in hidden and never named.

const reportedValuesLimit = 200

type reportedValueBody struct {
	Kind              string          `json:"kind" enum:"metric,property" doc:"Whether the value is a metric or a property"`
	Key               string          `json:"key" doc:"The metric or property type's name"`
	Label             string          `json:"label,omitempty" doc:"The type's label, when it has one"`
	Unit              string          `json:"unit,omitempty" doc:"The metric's unit, when it has one"`
	Instance          string          `json:"instance,omitempty" doc:"The row it describes, for a value read per row; empty for the owner's own value"`
	Endpoint          string          `json:"endpoint,omitempty" doc:"The service's endpoint the value came through. A service that reports one key through two endpoints has two rows, and this tells them apart"`
	RelationshipEnded bool            `json:"relationship_ended,omitempty" doc:"True when every relationship that placed the value on its owner has ended, so it is history and not current"`
	Value             json.RawMessage `json:"value" doc:"The newest value the service reported"`
	TS                time.Time       `json:"ts" doc:"When that value last changed. A property is stored only when it changes, so this is older than observed_at for one that stood still; for a metric it is the newest sample's time"`
	ObservedAt        time.Time       `json:"observed_at" doc:"When the service last reported the value, the time an operator reads as last reported, the same field the owner's own read carries"`
	OwnerKind         string          `json:"owner_kind" enum:"component,system" doc:"What the value landed on"`
	Owner             string          `json:"owner" doc:"The component or system it landed on, by its current name"`
	OwnerLabel        string          `json:"owner_label,omitempty" doc:"What an operator reads for it; absent when it has no label, and owner stands in"`
	OwnerID           string          `json:"owner_id" doc:"Its uuid, the stable form of owner"`
}

type reportedValuesInput struct {
	Name      string `path:"name" doc:"The service's name, or a dotted address"`
	Limit     int    `query:"limit" minimum:"1" maximum:"1000" default:"200" doc:"The most rows to return, by owner, key and instance"`
	OwnerKind string `query:"owner_kind" enum:"component,system" doc:"Narrow to what the service reported on one thing: its kind. Needs owner"`
	Owner     string `query:"owner" doc:"Narrow to what the service reported on one thing: its name or uuid. Needs owner_kind. One the caller may not view answers as one that does not exist"`
}

type reportedValuesOutput struct {
	Body struct {
		Component string              `json:"component" doc:"The service"`
		Values    []reportedValueBody `json:"values" doc:"The newest value of each series the service reported on a component or system the caller may view"`
		Total     int                 `json:"total" doc:"How many series the caller may view in all, which is more than values when the limit cut the list"`
		Hidden    int                 `json:"hidden" doc:"How many series the service reported on components and systems the caller may not view. Counted, never named"`
	}
}

type reportedEventBody struct {
	TS         time.Time       `json:"ts" doc:"When the occurrence happened"`
	Key        string          `json:"key" doc:"The event type's name"`
	Instance   string          `json:"instance,omitempty" doc:"The row it describes, when it describes one"`
	Message    string          `json:"message,omitempty" doc:"The occurrence's message"`
	Attributes json.RawMessage `json:"attributes,omitempty" doc:"Structured fields it carried, when present"`
	OwnerKind  string          `json:"owner_kind" enum:"component,system" doc:"What the occurrence landed on"`
	Owner      string          `json:"owner" doc:"The component or system it landed on, by its current name"`
	OwnerLabel string          `json:"owner_label,omitempty" doc:"What an operator reads for it; absent when it has no label, and owner stands in"`
	OwnerID    string          `json:"owner_id" doc:"Its uuid, the stable form of owner"`
}

type reportedEventsInput struct {
	Name      string    `path:"name" doc:"The service's name, or a dotted address"`
	Since     time.Time `query:"since" doc:"Only the occurrences at or after this RFC 3339 time. Defaults to 24 hours before until, or before now when until is absent" example:"2026-11-23T00:00:00Z"`
	Until     time.Time `query:"until" doc:"Only the occurrences at or before this RFC 3339 time. Defaults to now; must not be earlier than since" example:"2026-11-24T00:00:00Z"`
	OwnerKind string    `query:"owner_kind" enum:"component,system" doc:"Narrow to what the service reported on one thing: its kind. Needs owner"`
	Owner     string    `query:"owner" doc:"Narrow to what the service reported on one thing: its name or uuid. Needs owner_kind. One the caller may not view answers as one that does not exist"`
}

type reportedEventsOutput struct {
	Body struct {
		Component    string              `json:"component" doc:"The service"`
		Events       []reportedEventBody `json:"events" doc:"The occurrences the service reported on components and systems the caller may view, newest first, the newest 200"`
		More         bool                `json:"more" doc:"True when the caller may view more in the range than events holds; narrow the range to see them"`
		Hidden       int                 `json:"hidden" doc:"How many it reported in the range on components and systems the caller may not view, counted up to 1000. Counted, never named, and by the range alone"`
		HiddenCapped bool                `json:"hidden_capped,omitempty" doc:"True when hidden stopped counting at 1000 and there are more"`
	}
}

type reportedLogBody struct {
	TS            time.Time       `json:"ts" doc:"The line's time: the one it carried when its collector read it from the line, else when it arrived"`
	ReceivedAt    *time.Time      `json:"received_at,omitempty" doc:"When the server received the line, beside the time it claims"`
	Source        string          `json:"source,omitempty" doc:"The channel the line arrived on"`
	Severity      string          `json:"severity,omitempty" doc:"The line's severity, when classified"`
	Facility      string          `json:"facility,omitempty" doc:"The line's facility, when classified"`
	Message       string          `json:"message" doc:"The raw log text"`
	Attributes    json.RawMessage `json:"attributes,omitempty" doc:"Structured fields parsed from the line, when present"`
	Labels        json.RawMessage `json:"labels,omitempty" doc:"Freeform classification labels, when present"`
	CorrelationID string          `json:"correlation_id,omitempty" doc:"Threads related lines and their derived events"`
	OwnerKind     string          `json:"owner_kind" enum:"component" doc:"What the line landed on: always a component, since a system keeps no log of its own"`
	Owner         string          `json:"owner" doc:"The component it landed on, by its current name"`
	OwnerLabel    string          `json:"owner_label,omitempty" doc:"What an operator reads for it; absent when it has no label, and owner stands in"`
	OwnerID       string          `json:"owner_id" doc:"Its uuid, the stable form of owner"`
}

type reportedLogsInput struct {
	Name      string    `path:"name" doc:"The service's name, or a dotted address"`
	Severity  string    `query:"severity" enum:"emergency,alert,critical,error,warning,notice,info,debug" doc:"Only lines at this severity or more severe (RFC 5424's eight levels); a line with no severity is left out"`
	Q         string    `query:"q" maxLength:"200" doc:"Only lines whose message contains this text, case-insensitively"`
	Since     time.Time `query:"since" doc:"Only the lines at or after this RFC 3339 time. Defaults to 24 hours before until, or before now when until is absent" example:"2026-11-23T00:00:00Z"`
	Until     time.Time `query:"until" doc:"Only the lines at or before this RFC 3339 time. Defaults to now; must not be earlier than since" example:"2026-11-24T00:00:00Z"`
	OwnerKind string    `query:"owner_kind" enum:"component,system" doc:"Narrow to what the service reported on one thing: its kind. Needs owner"`
	Owner     string    `query:"owner" doc:"Narrow to what the service reported on one thing: its name or uuid. Needs owner_kind. One the caller may not view answers as one that does not exist"`
}

type reportedLogsOutput struct {
	Body struct {
		Component    string            `json:"component" doc:"The service"`
		Logs         []reportedLogBody `json:"logs" doc:"The lines the service reported on components the caller may view, newest first, the newest 200"`
		More         bool              `json:"more" doc:"True when the caller may view more matching lines in the range than logs holds; narrow the range or the filter to see them"`
		Hidden       int               `json:"hidden" doc:"How many it reported in the range on components the caller may not view, counted up to 1000. Counted, never named, and by the range alone: the severity and text filters do not change it"`
		HiddenCapped bool              `json:"hidden_capped,omitempty" doc:"True when hidden stopped counting at 1000 and there are more"`
	}
}

func registerReportedRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	// service resolves the path's component in the caller's view, and the two
	// tiers' views its owners are held to.
	type view struct {
		id, name  string
		comp, sys scope.Set
	}
	resolve := func(ctx context.Context, ref string) (view, error) {
		comp, err := gw.GetComponent(ctx, ref, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return view{}, mapComponentErr(err)
		}
		return view{id: comp.ID, name: comp.Name, comp: a.scopeFor(ctx, "component", "read"), sys: a.scopeFor(ctx, "system", "read")}, nil
	}

	// only resolves the owner a read was narrowed to, in the caller's view of
	// that owner's tier. An owner the caller may not view is the same 404 as one
	// that does not exist, so a narrowed read is no way to ask about it.
	only := func(ctx context.Context, kind, ref string) ([]storage.ReportedOwner, error) {
		switch {
		case kind == "" && ref == "":
			return nil, nil
		case kind == "" || ref == "":
			return nil, huma.Error422UnprocessableEntity("owner and owner_kind go together: give both, or neither")
		case kind == "system":
			sys, err := gw.GetSystem(ctx, ref, a.scopeFor(ctx, "system", "read"))
			if err != nil {
				return nil, mapSystemErr(err)
			}
			return []storage.ReportedOwner{{Kind: "system", ID: sys.ID}}, nil
		default:
			comp, err := gw.GetComponent(ctx, ref, a.scopeFor(ctx, "component", "read"))
			if err != nil {
				return nil, mapComponentErr(err)
			}
			return []storage.ReportedOwner{{Kind: "component", ID: comp.ID}}, nil
		}
	}

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-reported-values",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/reported/values",
		Summary:     "List the values a component reported on others",
		Description: "Returns the newest value of each metric and property the component, a service, reported on the components and systems it observes, by owner, key and instance, past relationships that have ended included. The value's own page names this component as the service it came through. Gated by component:read on the service; each owner is held to its own tier's view (component:read or system:read), and what landed on one the caller cannot view is counted in hidden and never named.",
	}, "component", "read"), func(ctx context.Context, in *reportedValuesInput) (*reportedValuesOutput, error) {
		v, err := resolve(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		one, err := only(ctx, in.OwnerKind, in.Owner)
		if err != nil {
			return nil, err
		}
		res, err := gw.ReportedValues(ctx, v.id, in.Limit, v.comp, v.sys, one...)
		if err != nil {
			return nil, huma.Error500InternalServerError("read what the service reported")
		}
		out := &reportedValuesOutput{}
		out.Body.Component, out.Body.Total, out.Body.Hidden = v.name, res.Total, res.Hidden
		out.Body.Values = make([]reportedValueBody, 0, len(res.Rows))
		for _, r := range res.Rows {
			out.Body.Values = append(out.Body.Values, reportedValueBody{Kind: r.Kind, Key: r.Key, Label: r.Label, Unit: r.Unit, Instance: r.Instance, Endpoint: r.Endpoint, RelationshipEnded: r.RelationshipEnded,
				Value: r.Value, TS: r.TS, ObservedAt: r.ObservedAt, OwnerKind: r.OwnerKind, Owner: r.Owner, OwnerID: r.OwnerID})
		}
		labels, err := gw.EntityLabels(ctx, valueOwnerIDs(out.Body.Values))
		if err != nil {
			return nil, huma.Error500InternalServerError("read what the service reported")
		}
		for i := range out.Body.Values {
			out.Body.Values[i].OwnerLabel = labels[out.Body.Values[i].OwnerID]
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-reported-events",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/reported/events",
		Summary:     "List the events a component reported on others",
		Description: "Returns the occurrences the component, a service, reported on the components and systems it observes, newest first, over the since..until range (the last 24 hours when neither is given; since after until is a 400), past relationships that have ended included. Gated by component:read on the service; each owner is held to its own tier's view, and what landed on one the caller cannot view is counted in hidden (up to 1000) and never named. Past the newest 200 it says more.",
	}, "component", "read"), func(ctx context.Context, in *reportedEventsInput) (*reportedEventsOutput, error) {
		rng, err := historyRange(in.Since, in.Until, eventHistoryWindow)
		if err != nil {
			return nil, err
		}
		v, err := resolve(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		one, err := only(ctx, in.OwnerKind, in.Owner)
		if err != nil {
			return nil, err
		}
		res, err := gw.ReportedEvents(ctx, v.id, rng, eventReadLimit, v.comp, v.sys, one...)
		if err != nil {
			return nil, huma.Error500InternalServerError("read what the service reported")
		}
		out := &reportedEventsOutput{}
		out.Body.Component, out.Body.Hidden, out.Body.HiddenCapped, out.Body.More = v.name, res.Hidden, res.HiddenCapped, res.More
		out.Body.Events = make([]reportedEventBody, 0, len(res.Rows))
		for _, e := range res.Rows {
			out.Body.Events = append(out.Body.Events, reportedEventBody{TS: e.TS, Key: e.Key, Instance: e.Instance, Message: e.Message,
				Attributes: json.RawMessage(e.Attributes), OwnerKind: e.OwnerKind, Owner: e.Owner, OwnerID: e.OwnerID})
		}
		labels, err := gw.EntityLabels(ctx, eventOwnerIDs(out.Body.Events))
		if err != nil {
			return nil, huma.Error500InternalServerError("read what the service reported")
		}
		for i := range out.Body.Events {
			out.Body.Events[i].OwnerLabel = labels[out.Body.Events[i].OwnerID]
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-reported-logs",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/reported/logs",
		Summary:     "List the log lines a component reported on others",
		Description: "Returns the log lines the component, a service, reported on the components it observes, newest first, over the since..until range (the last 24 hours when neither is given; since after until is a 400), narrowed by an optional severity threshold and message text, past relationships that have ended included. A line about a system stays on the service and is not here. Gated by component:read on the service; each component is held to component:read, and what landed on one the caller cannot view is counted in hidden (up to 1000, by the range alone, never by the filter) and never named. Past the newest 200 it says more.",
	}, "component", "read"), func(ctx context.Context, in *reportedLogsInput) (*reportedLogsOutput, error) {
		rng, err := historyRange(in.Since, in.Until, logHistoryWindow)
		if err != nil {
			return nil, err
		}
		v, err := resolve(ctx, in.Name)
		if err != nil {
			return nil, err
		}
		one, err := only(ctx, in.OwnerKind, in.Owner)
		if err != nil {
			return nil, err
		}
		res, err := gw.ReportedLogs(ctx, v.id, rng, logReadLimit, storage.LogFilter{Severity: in.Severity, Text: in.Q}, v.comp, one...)
		if err != nil {
			if errors.Is(err, storage.ErrUnknownSeverity) {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			return nil, huma.Error500InternalServerError("read what the service reported")
		}
		out := &reportedLogsOutput{}
		out.Body.Component, out.Body.Hidden, out.Body.HiddenCapped, out.Body.More = v.name, res.Hidden, res.HiddenCapped, res.More
		out.Body.Logs = make([]reportedLogBody, 0, len(res.Rows))
		for _, l := range res.Rows {
			out.Body.Logs = append(out.Body.Logs, reportedLogBody{TS: l.TS, ReceivedAt: l.ReceivedAt, Source: l.Source, Severity: l.Severity, Facility: l.Facility,
				Message: l.Message, Attributes: json.RawMessage(l.Attributes), Labels: json.RawMessage(l.Labels), CorrelationID: l.CorrelationID,
				OwnerKind: "component", Owner: l.Component, OwnerID: l.ComponentID})
		}
		labels, err := gw.EntityLabels(ctx, logOwnerIDs(out.Body.Logs))
		if err != nil {
			return nil, huma.Error500InternalServerError("read what the service reported")
		}
		for i := range out.Body.Logs {
			out.Body.Logs[i].OwnerLabel = labels[out.Body.Logs[i].OwnerID]
		}
		return out, nil
	})
}

func valueOwnerIDs(rows []reportedValueBody) []string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.OwnerID
	}
	return ids
}

func eventOwnerIDs(rows []reportedEventBody) []string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.OwnerID
	}
	return ids
}

func logOwnerIDs(rows []reportedLogBody) []string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.OwnerID
	}
	return ids
}
