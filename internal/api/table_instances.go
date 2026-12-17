package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The table instance surface (#2887, ADR-2877 point 4): an operator deletes
// an instance of a component, a soft delete (the alarm clear's precedent,
// DELETE /components/{name}/alarms/{id}): its row ends now, its history kept. An instance is a row of a table one of the
// component's endpoints reads (a port, an outlet), named the same whichever
// observer reads it, so the end addresses the component and the instance.
// Gated as the component's update and scope-injected on it, as a property
// write is, so an out-of-scope component is a non-disclosing 404 and one
// readable but not updatable a 403. The instance read (#2889) lists each
// key's live and missing instances, gated and scoped as the component's
// property reads; the metric read's per-instance entries
// (effective_metrics.go) name each instance's presence too.

type deleteInstanceInput struct {
	Name     string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"core-switch"`
	Endpoint string `query:"endpoint" required:"false" doc:"With poll, the one table read to remove the row from: the endpoint whose poll reads the table. With neither, the row leaves every table of the component holding the instance" example:"snmp"`
	Poll     string `query:"poll" required:"false" doc:"With endpoint, the poll that reads the table to remove the row from" example:"ports"`
	Instance string `path:"instance" doc:"The instance to delete, as a row of a table the component's endpoints read names it (a port, an outlet); percent-encode a slash" example:"ge-0/0/2"`
}

type listInstancesInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)" example:"core-switch"`
	Key  string `query:"key" required:"false" doc:"One key to read (a property or metric name): its instances whenever it has one, the component's own value included; absent, every key read from a table or declared with static instances" example:"outlet-state"`
}

type instanceTableBody struct {
	Endpoint      string     `json:"endpoint" doc:"The component's endpoint whose poll reads the table"`
	Poll          string     `json:"poll" doc:"The poll (a function of the endpoint's driver) that reads the table"`
	ExpirySeconds int64      `json:"expiry_seconds" doc:"How long after it was last observed a missing row of the table ends: the poll's expiry, 7 days when it declares none"`
	ReadAt        time.Time  `json:"read_at" doc:"When the table's latest complete read arrived; a row it saw is live"`
	StaleSince    *time.Time `json:"stale_since,omitempty" required:"false" doc:"Since when the table's reads have failed (a timeout, a refusal, a cap) or its endpoint's gate has held them (unreachable, disrupted, upstream: no read is attempted), the earlier of the two: its rows are as the read at read_at left them, none made missing; absent while its reads complete and its gate is open"`
}

type keyInstanceBody struct {
	Instance       string           `json:"instance" doc:"Which value of the key it is (a port, an outlet, a channel), empty for the component's own value"`
	Value          json.RawMessage  `json:"value" doc:"Its latest value: the newest live observer's, or a missing row's last"`
	TS             time.Time        `json:"ts" doc:"When that value was taken"`
	Source         string           `json:"source" doc:"Who observed that value: the endpoint whose task collected it, a push sender, or <component>/<endpoint>"`
	Sources        []string         `json:"sources" doc:"Every live observer of the instance, newest first; a missing row's last observer alone"`
	Endpoint       bool             `json:"endpoint" doc:"True when the instance names an endpoint of the component (a probe key's instance)"`
	Presence       string           `json:"presence" enum:"live,missing" doc:"live while some observer still reads it (a table's row: while its table's latest complete read saw it); missing once a complete read of its table no longer did"`
	TableEndpoint  string           `json:"table_endpoint,omitempty" required:"false" doc:"The endpoint whose table holds the row; absent for a value that is no table's row"`
	TablePoll      string           `json:"table_poll,omitempty" required:"false" doc:"The poll that reads that table; absent for a value that is no table's row"`
	LastObservedAt *time.Time       `json:"last_observed_at,omitempty" required:"false" doc:"When a complete read of its table last saw the row; absent for a value that is no table's row"`
	MissingSince   *time.Time       `json:"missing_since,omitempty" required:"false" doc:"When the first complete read of its table without the row arrived; missing rows only"`
	ExpirySeconds  int64            `json:"expiry_seconds,omitempty" required:"false" doc:"A missing row's table expiry: it ends this long after it was last observed unless a read sees it again; missing rows only"`
	EndsAt         *time.Time       `json:"ends_at,omitempty" required:"false" doc:"When a missing row ends unless it returns: last_observed_at plus the expiry; missing rows only"`
	ValueOrigin    *valueOriginBody `json:"value_origin,omitempty" required:"false" doc:"Where the shown value came from (#2864): for a table's row the driver and the very poll that read the table, with the observing component it was fanned through when it was"`
}

type keyInstancesBody struct {
	Key       string              `json:"key" doc:"The property or metric name"`
	Lane      string              `json:"lane" enum:"property,metric" doc:"Which catalog the key is: a property (a state) or a metric (a number)"`
	Label     string              `json:"label,omitempty" doc:"The key's human label; omitted when unset"`
	DataType  string              `json:"data_type" doc:"The key's value type, from its catalog"`
	Unit      string              `json:"unit,omitempty" required:"false" doc:"A metric's display unit; omitted when it names none"`
	Table     bool                `json:"table" doc:"True when a table one of the component's endpoints reads emits the key, one instance per row"`
	Static    bool                `json:"static" doc:"True when a driver of the component's endpoints declares static instances of the key (an emit named key[instance], such as fan-speed[intake])"`
	Tables    []instanceTableBody `json:"tables" doc:"Those tables, each with its expiry, latest complete read and staleness"`
	Polls     []keyPollBody       `json:"polls" doc:"The polls of the component's endpoints that emit the key (a table read, or a poll declaring its static instances), by endpoint then poll, each with the noun its row takes. The keys one table read emits are one table, a column each"`
	Instances []keyInstanceBody   `json:"instances" doc:"The key's live instances in natural order (outlet 2 before outlet 10), then its missing ones; an ended instance is left out"`
}

type keyPollBody struct {
	Endpoint string `json:"endpoint" doc:"The component's endpoint whose driver declares the poll"`
	Poll     string `json:"poll" doc:"The poll (a function of the endpoint's driver) that emits the key"`
	Row      string `json:"row,omitempty" required:"false" doc:"What one row the poll reads is, as its driver names it (outlet, port); absent when it names none, read as instance"`
}

type listInstancesOutput struct {
	Body struct {
		Component string             `json:"component" doc:"The component's name, as the request addressed it"`
		Keys      []keyInstancesBody `json:"keys" doc:"Each key with its instances, in the order its table reads lay them out: by the first poll that emits it (endpoint, then poll), the keys of one poll as it emits them, then by name; a key no poll emits last. A probe key's per-endpoint instances and a key with no declared instances are not listed unless named by key"`
	}
}

func toKeyInstancesBodies(in []storage.KeyInstances) []keyInstancesBody {
	out := make([]keyInstancesBody, 0, len(in))
	for _, k := range in {
		b := keyInstancesBody{Key: k.Key, Lane: k.Lane, Label: k.Label, DataType: k.DataType, Unit: k.Unit, Table: k.Table, Static: k.Static,
			Tables: make([]instanceTableBody, 0, len(k.Tables)), Polls: make([]keyPollBody, 0, len(k.Polls)), Instances: make([]keyInstanceBody, 0, len(k.Instances))}
		for _, p := range k.Polls {
			b.Polls = append(b.Polls, keyPollBody{Endpoint: p.Endpoint, Poll: p.Poll, Row: p.Row})
		}
		for _, t := range k.Tables {
			b.Tables = append(b.Tables, instanceTableBody{Endpoint: t.Endpoint, Poll: t.Poll, ExpirySeconds: int64(t.Expiry / time.Second),
				ReadAt: t.ReadAt, StaleSince: t.StaleSince})
		}
		for _, in := range k.Instances {
			b.Instances = append(b.Instances, keyInstanceBody{Instance: in.Instance, Value: in.Value, TS: in.TS, Source: in.Source,
				Sources: in.Sources, Endpoint: in.Endpoint, Presence: in.Presence, TableEndpoint: in.TableEndpoint, TablePoll: in.TablePoll,
				LastObservedAt: in.LastObservedAt, MissingSince: in.MissingSince, ExpirySeconds: int64(in.Expiry / time.Second), EndsAt: in.EndsAt,
				ValueOrigin: toValueOriginBody(in.ValueOrigin)})
		}
		out = append(out, b)
	}
	return out
}

func registerTableInstanceRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-component-instances",
		Method:      http.MethodGet,
		Path:        "/components/{name}/instances",
		Summary:     "List a component's instances, key by key",
		Description: "Every key of the component read from a table one of its endpoints reads (a port, an outlet, a channel per row) or declared with static instances (fan-speed[intake]), with each live and missing instance: its latest value and who observed it, and for a table's row when a complete read last saw it, since when it is missing, and when it ends unless it returns (its table's expiry after it was last observed). An ended instance is left out; its history stays readable through the samples reads. key reads one key alone. Gated by component:read; an out-of-scope component is a non-disclosing 404.",
	}, "component", "read"), func(ctx context.Context, in *listInstancesInput) (*listInstancesOutput, error) {
		keys, err := gw.ComponentInstances(ctx, in.Name, in.Key, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		if err := a.redactOrigins(ctx, gw, instanceOriginPtrs(keys)); err != nil {
			return nil, huma.Error500InternalServerError("read value origins")
		}
		out := &listInstancesOutput{}
		out.Body.Component = in.Name
		out.Body.Keys = toKeyInstancesBodies(keys)
		return out, nil
	})
	huma.Register(api, a.gated(removes(removalSoft, huma.Operation{
		OperationID:   "delete-component-instance",
		Method:        http.MethodDelete,
		Path:          "/components/{name}/instances/{instance}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete an instance",
		Description:   "Takes the instance (a row of a table the component's endpoints read: a port, an outlet) out of the component's tables now, rather than at its table's expiry: a missing row an operator knows is gone for good, or one to retire. The row is kept: it ends with the reason operator in the one table read endpoint and poll name (both or neither), or with neither in every table of the component holding the instance; only the alarms held on keys an ended table emits clear, its history stays readable through the samples reads, and the delete is audited on the component. A later complete read that sees the row brings it back live, its series the one it had. Deleting an instance already ended changes nothing; an instance no table of the component holds (or the named one does not) is a 404, as is a table read the component does not have, and endpoint without poll or poll without endpoint is a 422. Gated by component:update; read and update scopes drive the 404 versus 403 split.",
	}), "component", "update"), func(ctx context.Context, in *deleteInstanceInput) (*struct{}, error) {
		var table *storage.InstanceTableRef
		switch {
		case in.Endpoint != "" && in.Poll != "":
			table = &storage.InstanceTableRef{Endpoint: in.Endpoint, Poll: in.Poll}
		case in.Endpoint != "" || in.Poll != "":
			return nil, huma.Error422UnprocessableEntity("endpoint and poll name one table read together: give both, or neither to remove the row from every table of the component")
		}
		if _, err := gw.EndInstance(ctx, actorID(ctx), in.Name, in.Instance, table,
			a.scopeFor(ctx, "component", "read"), a.scopeFor(ctx, "component", "update")); err != nil {
			if errors.Is(err, storage.ErrTableReadNotFound) {
				return nil, huma.Error404NotFound(fmt.Sprintf("the component has no table read by poll %q on endpoint %q", in.Poll, in.Endpoint))
			}
			if errors.Is(err, storage.ErrTableInstanceNotFound) {
				if table != nil {
					return nil, huma.Error404NotFound(fmt.Sprintf("the table read by %s/%s holds no row %q", in.Endpoint, in.Poll, in.Instance))
				}
				return nil, huma.Error404NotFound("no table of the component holds that instance")
			}
			return nil, mapComponentErr(err)
		}
		return nil, nil
	})
}
