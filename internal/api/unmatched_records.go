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
// reported that no relationship names. Only someone who could match a record
// sees them (ADR-3624 decision 9): matching one is making a relationship on
// it, which costs update on the service (the type's upstream permission). So
// the list is gated by component:update on the service. The downstream is not
// chosen yet, so its update is checked when the relationship is made.

type unmatchedRecordsInput struct {
	Name string `path:"name" example:"hq.$comp.ucc-platform" doc:"The service's name, or a dotted address (e.g. hq.$comp.ucc-platform)"`
}

type unmatchedRecordBody struct {
	Key              string    `json:"key" doc:"The record's key: a registered property type naming what kind of id the value is (e.g. ucc-room-id)"`
	Value            string    `json:"value" doc:"The record's value: the service's own id for what it reported on"`
	RelationshipType string    `json:"relationship_type" enum:"manages,schedules" doc:"The relationship that would match it, the type its service's driver provides for its key: manages, or schedules for a booking service's record. Matching it is POST /relationships with this type"`
	Count            int64     `json:"count" doc:"How many samples named the record, across the time it has been heard"`
	FirstHeardAt     time.Time `json:"first_heard_at" doc:"When the service first reported the record with no relationship for it"`
	LastHeardAt      time.Time `json:"last_heard_at" doc:"When the service last reported the record"`
	KeysCarried      []string  `json:"keys_carried" doc:"The metrics, properties and events its samples carried, which a relationship would land on its system or component"`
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
		Description: "A service reports records about other systems and components. A record's values land on the system or component its relationship (manages or schedules) names. A record with no relationship lands on nothing and is kept here, one row per key and value, with how many samples named it, when it was first and last heard, and what its samples carried. A service keeps at most 1024, the least recently heard going first, and one not heard for seven days goes. Making a relationship for a record (POST /relationships) takes it off this list, and its next values land. Only someone who can match a record sees the list: gated by component:update on the service, the write a match costs there. A service outside the caller's read is a non-disclosing 404, and one it reads but cannot update a 403.",
	}, "component", "update"), func(ctx context.Context, in *unmatchedRecordsInput) (*unmatchedRecordsOutput, error) {
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		update := a.scopeFor(ctx, "component", "update")
		if _, err := gw.GetComponent(ctx, in.Name, update); errors.Is(err, storage.ErrComponentNotFound) {
			return nil, huma.Error403Forbidden("only someone who can match a record sees a service's unmatched records: this needs component:update on " + comp.Name)
		} else if err != nil {
			return nil, mapComponentErr(err)
		}
		rows, err := gw.ListUnmatchedRecords(ctx, comp.ID, update)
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
			out.Body.Records = append(out.Body.Records, unmatchedRecordBody{Key: u.Key, Value: u.Value, RelationshipType: u.RelationshipType, Count: u.Count,
				FirstHeardAt: u.FirstHeardAt, LastHeardAt: u.LastHeardAt, KeysCarried: keys})
		}
		return out, nil
	})
}
