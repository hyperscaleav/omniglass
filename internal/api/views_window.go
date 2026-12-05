package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The windowed value read (#3173): one key on one owner, period over period,
// from the recorded series at read time. It is a views read: gated by
// view:read as the binding routes are, with the owner kind's read as the
// fence, so the owner resolves only inside that read's scope.

type windowedValueInput struct {
	Kind   string `query:"kind" enum:"component,system" doc:"The owner's kind. The read needs <kind>:read on top of view:read, and resolves the owner only inside that read's scope"`
	Ref    string `query:"ref" required:"true" maxLength:"200" example:"codec-a" doc:"The owner, by name, uuid or dotted address; one outside the caller's scope is the same 404 as one that does not exist"`
	Key    string `query:"key" required:"true" maxLength:"200" example:"room-temperature" doc:"The metric or property read, by name or id (a property is looked for first, then a metric), as a calc rule's input names a key"`
	Window string `query:"window" required:"true" maxLength:"100" example:"month" doc:"A standard window: last_<N><m|h|d>, day, week, week(<weekday>), month, quarter or year, optionally inside over(...) or previous(...). default is refused: it is a rule owner's default window, resolved per owner, not here"`
	Zone   string `query:"zone" maxLength:"100" example:"America/Denver" doc:"The IANA zone a calendar window is resolved in; UTC when unset, ignored by a rolling window"`
}

type windowedSpanBody struct {
	Start time.Time `json:"start" doc:"The span's first instant, inclusive"`
	End   time.Time `json:"end" doc:"The span's end, exclusive; the next span begins here"`
}

type windowedSampleBody struct {
	Value     any       `json:"value" doc:"The recorded value: a number, a bool or a string, by the key's value_type"`
	At        time.Time `json:"at" doc:"The instant the value was recorded; for a value from the hourly trend, the start of its hour"`
	FromTrend bool      `json:"from_trend,omitempty" required:"false" doc:"True when the value is the last of an hourly trend, read because the raw samples before the instant were pruned"`
}

type windowedValueOutput struct {
	Body struct {
		Owner        viewEntityBody      `json:"owner" doc:"The owner the value is read on"`
		Key          string              `json:"key" doc:"The key's name"`
		ValueType    string              `json:"value_type" enum:"number,bool,text" doc:"The key's value type: only a number has a change"`
		Window       string              `json:"window" doc:"The window's canonical expression"`
		Zone         string              `json:"zone,omitempty" required:"false" doc:"The IANA zone the window was resolved in; absent for a rolling window, which has none"`
		Now          time.Time           `json:"now" doc:"The database clock the spans were resolved at"`
		CurrentSpan  windowedSpanBody    `json:"current_span" doc:"The window's current span at now"`
		PreviousSpan windowedSpanBody    `json:"previous_span" doc:"The span immediately before the current one"`
		Current      *windowedSampleBody `json:"current,omitempty" required:"false" doc:"The key's value on the owner's aggregate instance as of the earlier of the current span's end and now: the newest observed or calculated sample at or before it. Absent when none is recorded"`
		Previous     *windowedSampleBody `json:"previous,omitempty" required:"false" doc:"The key's value as of the previous span's end: the newest sample before it, of any age, since a steady value is recorded only when it changes. Absent when nothing is held before that end, never an invented value (covered_from says whether the tier could still hold it)"`
		CoveredFrom  time.Time           `json:"covered_from" doc:"The earliest instant the key's storage tier still holds on this owner: the raw samples' floor, or for an observed metric its hourly trend's. A current or previous absent for an instant before it was pruned; one absent for an instant after it was never recorded"`
		Change       *float64            `json:"change,omitempty" required:"false" doc:"current minus previous. Absent unless both are present and the key is a number"`
	}
}

func registerWindowedValueView(api huma.API, a *authenticator, gw storage.Gateway, log *slog.Logger) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "get-windowed-value-view",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/views/windowed-value",
		Summary:     "Read a key's value period over period",
		Description: "Reads one metric or property on one component or system as of the end of a standard window's current span (or now, while that span runs) and of its previous span, with both spans and their change, computed at read time from the recorded series: no rule computes twice and no output key is duplicated. The window is month, last_30d, previous(week) and the like, in an IANA zone for a calendar window. A value is the newest observed or calculated sample on the owner's aggregate instance before the instant, of any age; one with nothing recorded before the previous span's end has no previous and no change. A text or bool key has current and previous but no change. Metric samples are read through the series read; an observed metric's instants older than its raw samples come from its hourly trend (the last value of the newest hour that ended by then), so it reaches back as far as retention.trend_days, and covered_from says the earliest instant the key's tier holds. A calculated metric is not trended: a window whose spans reach past its raw retention (retention.metric_days) is a 422 naming the limit. Instants are the database's. Gated by view:read, and by the owner kind's read (component:read or system:read) in whose scope the owner resolves: an owner outside it is a non-disclosing 404.",
	}, "view", "read"), func(ctx context.Context, in *windowedValueInput) (*windowedValueOutput, error) {
		kind := in.Kind
		if kind == "" {
			kind = "component"
		}
		if !a.allows(ctx, kind, "read") {
			return nil, huma.Error403Forbidden(fmt.Sprintf("this read needs %s:read", kind))
		}
		got, err := gw.ReadWindowedValue(ctx, storage.WindowedRead{
			Kind: kind, Ref: in.Ref, Key: in.Key, Window: in.Window, Zone: in.Zone,
			Read: a.scopeFor(ctx, kind, "read"),
		})
		switch {
		case errors.Is(err, storage.ErrZoneInvalid):
			return nil, huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: invalid zone: "), &huma.ErrorDetail{Message: "not an IANA zone", Location: "query.zone", Value: in.Zone})
		case errors.Is(err, storage.ErrWindowBeyondRetention):
			return nil, huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: window beyond retention: "), &huma.ErrorDetail{Message: "the window reaches past what the key keeps", Location: "query.window", Value: in.Window})
		case errors.Is(err, storage.ErrWindowInvalid):
			return nil, huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "storage: invalid window: "), &huma.ErrorDetail{Message: "not a standard window", Location: "query.window", Value: in.Window})
		case errors.Is(err, storage.ErrSampleKeyNotFound):
			return nil, huma.Error404NotFound(fmt.Sprintf("%q is not a registered property or metric", in.Key))
		case err != nil:
			return nil, viewReadErr(ctx, log, err)
		}
		out := &windowedValueOutput{}
		b := &out.Body
		b.Owner = viewEntityBody{ID: got.Owner.ID, Name: got.Owner.Name, Kind: got.Owner.Kind}
		b.Key, b.ValueType, b.Window, b.Zone, b.Now = got.Key, got.ValueType, got.Window, got.Zone, got.Now
		b.CurrentSpan = windowedSpanBody{Start: got.Current.Start, End: got.Current.End}
		b.PreviousSpan = windowedSpanBody{Start: got.Previous.Start, End: got.Previous.End}
		if got.CurrentValue != nil {
			b.Current = &windowedSampleBody{Value: got.CurrentValue.Value, At: got.CurrentValue.At, FromTrend: got.CurrentValue.FromTrend}
		}
		if got.PreviousValue != nil {
			b.Previous = &windowedSampleBody{Value: got.PreviousValue.Value, At: got.PreviousValue.At, FromTrend: got.PreviousValue.FromTrend}
		}
		b.CoveredFrom = got.CoveredFrom
		b.Change = got.Change
		return out, nil
	})
}
