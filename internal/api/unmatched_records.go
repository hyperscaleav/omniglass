package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A service's unmatched records (#1282, ADR-1282 point 7, #3633): what it
// reported that no relationship names. Only someone who may update the service
// sees them (ADR-3624 decision 9), so the list is gated by component:update on
// it. Matching one is making a relationship on it, which takes more: what it
// takes on each end is checked when the relationship is made (#3889).

type unmatchedRecordsInput struct {
	Name string `path:"name" example:"hq.$comp.ucc-platform" doc:"The service's name, or a dotted address (e.g. hq.$comp.ucc-platform)"`
}

type unmatchedRecordBody struct {
	Key              string            `json:"key" doc:"The record's key: a registered property type naming what kind of id the value is (e.g. ucc-room-id)"`
	Value            string            `json:"value" doc:"The record's value: the service's own id for what it reported on"`
	RelationshipType string            `json:"relationship_type" enum:"manages,schedules" doc:"The relationship that would match it, the type its service's driver provides for its key: manages, or schedules for a booking service's record. Matching it is POST /relationships with this type"`
	DownstreamKind   string            `json:"downstream_kind,omitempty" enum:"component,system" doc:"The kind of thing the service's driver says the record is about: component or system. Absent when the driver does not say"`
	Count            int64             `json:"count" doc:"How many samples named the record, across the time it has been heard"`
	FirstHeardAt     time.Time         `json:"first_heard_at" doc:"When the service first reported the record with no relationship for it"`
	LastHeardAt      time.Time         `json:"last_heard_at" doc:"When the service last reported the record"`
	KeysCarried      []string          `json:"keys_carried" doc:"The metrics, properties and events its samples carried, which a relationship would land on its system or component"`
	Says             []recordFieldBody `json:"says" doc:"What the service says the thing is, its make and model first: the properties its driver matches by, its manufacturer and its model number"`
	Match            *recordMatchBody  `json:"match,omitempty" doc:"Why the driver's match did not link it; absent when its driver does not match records of this key, or it has not been looked at yet"`
	Values           []recordValueBody `json:"values" doc:"The latest value of each metric and property its samples sent: what it is and how it is doing before it links. Its older values, events and log lines are kept too, and show on what it is linked to once it is"`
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
		Component string                `json:"component" doc:"The service"`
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
		Description: "A service reports records about other systems and components. A record's values land on the system or component its relationship (manages or schedules) names. A record with no relationship is about none of them yet: its values are kept, and it is listed here, one row per key and value, with how many samples named it, when it was first and last heard, what its samples carried, what the service says the thing is, the latest value of each metric and property it sent, and, when the service's driver matches records to components and systems, what it found for this one: one that fits is pending in GET /approvals. A component or system it found that the caller cannot read is counted, never named. A service keeps at most 1024, the least recently heard going first, and one not heard for its time to live (the retention.unmatched_record_days setting, seven days by default) goes, keeping what it sent for as long as metrics, properties and logs are kept. Making a relationship for a record (POST /relationships) takes it off this list, and the values it sent since the relationship starts show on what it names. Only someone who may update the service sees the list, its values included: gated by component:update on it. Making a relationship takes more, on both of its ends: POST /relationships says what. A service outside the caller's read is a non-disclosing 404, and one it reads but cannot update a 403.",
	}, "component", "update"), func(ctx context.Context, in *unmatchedRecordsInput) (*unmatchedRecordsOutput, error) {
		read := a.scopeFor(ctx, "component", "read")
		comp, err := gw.GetComponent(ctx, in.Name, read)
		if err != nil {
			return nil, mapComponentErr(err)
		}
		update := a.scopeFor(ctx, "component", "update")
		if _, err := gw.GetComponent(ctx, in.Name, update); errors.Is(err, storage.ErrComponentNotFound) {
			return nil, huma.Error403Forbidden("only someone who may update a service sees its unmatched records: this needs component:update on " + comp.Name)
		} else if err != nil {
			return nil, mapComponentErr(err)
		}
		// What its records found is named within the caller's read, the same
		// as anywhere else: update only opens the list.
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
			out.Body.Records = append(out.Body.Records, unmatchedRecordBody{Key: u.Key, Value: u.Value, RelationshipType: u.RelationshipType, DownstreamKind: u.DownstreamKind, Count: u.Count,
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
