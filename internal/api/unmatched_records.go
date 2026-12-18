package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A service's unmatched records (#1282, ADR-1282 point 7, #3633): what it
// reported that no observation relationship names. Read under component:read
// on the service, so it discloses only what that service heard.

type unmatchedRecordsInput struct {
	Name string `path:"name" example:"hq.$comp.ucc-platform" doc:"The service component's name, or a dotted address (e.g. hq.$comp.ucc-platform)"`
}

type unmatchedRecordBody struct {
	Key          string            `json:"key" doc:"The record's key: a registered property type naming what kind of id the value is (e.g. ucc-room-id)"`
	Value        string            `json:"value" doc:"The record's value: the service's own id for what it reported on"`
	Count        int64             `json:"count" doc:"How many samples named the record, across the time it has been heard"`
	FirstHeardAt time.Time         `json:"first_heard_at" doc:"When the service first reported the record with no relationship for it"`
	LastHeardAt  time.Time         `json:"last_heard_at" doc:"When the service last reported the record"`
	KeysCarried  []string          `json:"keys_carried" doc:"The metrics, properties and events its samples carried, which an observation relationship would land on its system or component"`
	Says         []recordFieldBody `json:"says" doc:"What the service says the thing is, its make and model first: the properties its driver matches by, its manufacturer and its model number"`
	Match        *recordMatchBody  `json:"match,omitempty" doc:"Why the driver's match did not link it; absent when its driver does not match records of this key, or it has not been looked at yet"`
	Values       []recordValueBody `json:"values" doc:"The latest value of each metric and property its samples sent, with no history: what it is and how it is doing before it links. Its events and logs are not kept"`
}

type recordValueBody struct {
	Key            string    `json:"key" doc:"The metric or property type's name"`
	Label          string    `json:"label" doc:"The type's label"`
	Kind           string    `json:"kind" enum:"metric,property" doc:"Whether it is a metric or a property"`
	Value          string    `json:"value" doc:"The latest value it sent, as text"`
	Unit           string    `json:"unit,omitempty" doc:"A metric's unit, when its type has one"`
	LastObservedAt time.Time `json:"last_observed_at" doc:"When it was last heard, to within a minute"`
}

type unmatchedRecordsOutput struct {
	Body struct {
		Component string                `json:"component" doc:"The service component"`
		Records   []unmatchedRecordBody `json:"records" doc:"The records it reported that no relationship names, most recently heard first"`
	}
}

func registerUnmatchedRecordRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-unmatched-records",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/components/{name}/unmatched",
		Summary:     "List the records a service reported that no relationship names",
		Description: "A service component reports records about other systems and components. A record's values land on the system or component its observation relationship names. A record with no relationship lands on nothing and is kept here, one row per key and value, with how many samples named it, when it was first and last heard, what its samples carried, what the service says the thing is, the latest value of each metric and property it sent, and, when the service's driver matches records to components and systems by itself, why this one did not match. A component or system it found that the caller cannot read is counted, never named. A service keeps at most 1024, the least recently heard going first, and one not heard for seven days goes. Making an observation relationship for a record (POST /relationships) takes it off this list, and its next values land. Gated by component:read; a service outside it is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *unmatchedRecordsInput) (*unmatchedRecordsOutput, error) {
		read := a.scopeFor(ctx, "component", "read")
		comp, err := gw.GetComponent(ctx, in.Name, read)
		if err != nil {
			return nil, mapComponentErr(err)
		}
		rows, err := gw.ListUnmatchedRecords(ctx, comp.ID, read, a.scopeFor(ctx, "system", "read"))
		if err != nil {
			if refErr, ok := mapRefErr(err); ok {
				return nil, refErr
			}
			return nil, mapComponentErr(err)
		}
		out := &unmatchedRecordsOutput{}
		out.Body.Component = comp.Name
		out.Body.Records = make([]unmatchedRecordBody, 0, len(rows))
		for _, u := range rows {
			keys := u.Keys
			if keys == nil {
				keys = []string{}
			}
			out.Body.Records = append(out.Body.Records, unmatchedRecordBody{Key: u.Key, Value: u.Value, Count: u.Count,
				FirstHeardAt: u.FirstHeardAt, LastHeardAt: u.LastHeardAt, KeysCarried: keys,
				Says: toRecordFieldBodies(u.Says), Match: toRecordMatchBody(u.Match), Values: toRecordValueBodies(u.Values)})
		}
		return out, nil
	})
}

func toRecordValueBodies(vs []storage.RecordReading) []recordValueBody {
	out := make([]recordValueBody, 0, len(vs))
	for _, v := range vs {
		out = append(out, recordValueBody{Key: v.Key, Label: v.Label, Kind: v.Kind, Value: v.Value, Unit: v.Unit, LastObservedAt: v.LastObservedAt})
	}
	return out
}
