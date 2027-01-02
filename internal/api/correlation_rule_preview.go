package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The preview of a change to a correlation rule (#4197): what switching one on or
// off, changing it or deleting it would do to the alarms that are open, and would
// have done to those that cleared lately. It reads as the other rules' previews do:
// a saved rule by name with the body's fields standing in for its own, or a new one
// the body spells.

type previewCorrelationRuleInput struct {
	Body struct {
		Name string `json:"name,omitempty" required:"false" doc:"The saved rule to preview a change to, by name or uuid: its own fields stand in for any the body leaves out, enabled among them. Absent for a new rule, which is previewed as switched on"`
		CorrelationRuleChanges
		Delete bool   `json:"delete,omitempty" required:"false" doc:"Preview deleting the saved rule"`
		CopyOf string `json:"copy_of,omitempty" required:"false" doc:"For a new rule, the shipped rule it is copied from, by name, so that turn_off_original can be previewed before it is saved"`
	}
}

type correlationEndBody struct {
	AlarmID     string `json:"alarm_id"`
	Component   string `json:"component" doc:"The component the alarm is on, by name"`
	ComponentID string `json:"component_id"`
}

type correlationThroughBody struct {
	Rule      string             `json:"rule" doc:"The other rule, by name"`
	RuleLabel string             `json:"rule_label,omitempty" doc:"Its label"`
	Cause     correlationEndBody `json:"cause" doc:"The alarm that rule has as the direct cause"`
}

type correlationToldBody struct {
	Target      string `json:"target,omitempty" doc:"The notification target, by name; absent for a person's own rule"`
	Channel     string `json:"channel" doc:"How it is sent"`
	Personal    bool   `json:"personal" doc:"Whether it goes to one person"`
	Recipient   string `json:"recipient,omitempty" doc:"That person; absent when the caller may not see who"`
	RecipientID string `json:"recipient_id,omitempty"`
}

type correlationMoveBody struct {
	AlarmID     string                  `json:"alarm_id"`
	Component   string                  `json:"component" doc:"The component the alarm is on, by name"`
	ComponentID string                  `json:"component_id"`
	Severity    string                  `json:"severity"`
	Message     string                  `json:"message"`
	Instance    string                  `json:"instance,omitempty" doc:"What the alarm is about within its component, such as the endpoint that stopped answering; absent when its rule names none"`
	RaisedAt    time.Time               `json:"raised_at"`
	Change      string                  `json:"change" enum:"grouped,apart,moved,relinked" doc:"What happens to it. grouped: it stands alone and goes under a root. apart: it is under a root and stands alone. moved: it goes under another root. relinked: it stays under its root, by another cause"`
	From        *correlationEndBody     `json:"from,omitempty" doc:"The root it is under now; absent when it stands alone"`
	To          *correlationEndBody     `json:"to,omitempty" doc:"The root it goes under; absent when it comes to stand alone"`
	Pair        *correlationPairBody    `json:"pair,omitempty" doc:"The entry of each side of the rule that would link it; absent when it comes to stand alone"`
	Through     *correlationThroughBody `json:"through,omitempty" doc:"The other rule that links it, when the one previewed does not: a change can move an alarm it never names, by giving a cause to one another rule reads"`
	Told        []correlationToldBody   `json:"told,omitempty" doc:"For an open alarm that is grouped or comes apart: who the notification rules tell of it while it stands alone. Once grouped, those of them who can open the root are not told. Once apart, they are told, except the people who were told before"`
	AlreadyTold bool                    `json:"already_told" doc:"Whether somebody has been told of it already"`
}

type CorrelationOutcomeBody struct {
	Evaluated int                   `json:"evaluated" doc:"How many alarms were asked"`
	NotSaved  int                   `json:"not_saved" doc:"How many opened before any rule read a value that this rule reads. The rule can't be asked about them, so none of them fits"`
	Grouped   int                   `json:"grouped" doc:"How many stand alone and go under a root"`
	Apart     int                   `json:"apart" doc:"How many are under a root and come to stand alone"`
	Moved     int                   `json:"moved" doc:"How many go under another root"`
	Relinked  int                   `json:"relinked" doc:"How many stay under their root, by another cause"`
	Alarms    []correlationMoveBody `json:"alarms" doc:"Those alarms, newest first, at most 200 of them"`
}

type previewCorrelationRuleOutput struct {
	Body struct {
		Rule         string                 `json:"rule,omitempty" doc:"The saved rule previewed, by name; absent for a new rule"`
		EnabledNow   bool                   `json:"enabled_now" doc:"Whether the rule is on today"`
		Enabled      bool                   `json:"enabled" doc:"Whether it is on after the change. A rule that is off before and after does nothing"`
		OpenAlarms   CorrelationOutcomeBody `json:"open_alarms" doc:"What the change does to the alarms open now, if they are included"`
		ClosedAlarms struct {
			CorrelationOutcomeBody
			From             time.Time `json:"from" doc:"The alarms that cleared since then were asked"`
			Truncated        bool      `json:"truncated" doc:"Whether some cleared alarms were left out: there were more than a preview reads, so only the newest were asked, or they reach further than it follows"`
			HostLinksPartial bool      `json:"host_links_partial" doc:"The rule goes along host links, which keep no history: one removed since is missing here, so an alarm it would have explained reads as standing alone"`
		} `json:"closed_alarms" doc:"What the change would have done to the alarms that cleared in the last seven days, each asked by the connections and the alarms there were when it happened"`
		TellsPeople bool   `json:"tells_people" doc:"Whether told is given: the caller may read notifications"`
		Preview     string `json:"preview,omitempty" doc:"What an update or a delete with include_open_alarms sends to say that this is the change it means. Absent for a new rule, which has to be saved first, and for a caller who may not read every component, who cannot include the open alarms"`
		Failed      string `json:"failed,omitempty" doc:"Why the rule's when could not be run on some alarm, when it failed. Each such alarm is taken not to fit"`
	}
}

func toCorrelationOutcomeBody(o storage.CorrelationOutcome) CorrelationOutcomeBody {
	end := func(e *storage.CorrelationEnd) *correlationEndBody {
		if e == nil {
			return nil
		}
		return &correlationEndBody{AlarmID: e.AlarmID, Component: e.ComponentName, ComponentID: e.ComponentID}
	}
	out := CorrelationOutcomeBody{Evaluated: o.Evaluated, NotSaved: o.NotSaved, Grouped: o.By[storage.CorrelationGrouped], Apart: o.By[storage.CorrelationApart],
		Moved: o.By[storage.CorrelationMoved], Relinked: o.By[storage.CorrelationRelinked], Alarms: make([]correlationMoveBody, 0, len(o.Moves))}
	for _, m := range o.Moves {
		b := correlationMoveBody{AlarmID: m.AlarmID, Component: m.ComponentName, ComponentID: m.ComponentID, Severity: m.Severity, Message: m.Message, Instance: m.Instance,
			RaisedAt: m.RaisedAt, Change: m.Change, From: end(m.From), To: end(m.To), AlreadyTold: m.AlreadyTold,
			Pair: toPairBody(m.EventKey, m.RelatedKey)}
		if x := m.Through; x != nil {
			b.Through = &correlationThroughBody{Rule: x.RuleName, RuleLabel: x.RuleLabel, Cause: *end(&x.Cause)}
		}
		for _, t := range m.Told {
			b.Told = append(b.Told, correlationToldBody(t))
		}
		out.Alarms = append(out.Alarms, b)
	}
	return out
}

func registerCorrelationRulePreviewRoute(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "preview-correlation-rule",
		Extensions:  mcpExposed(),
		Method:      http.MethodPost,
		Path:        "/correlation-rules:preview",
		Summary:     "Preview a change to a correlation rule",
		Description: "Shows what a change to a correlation rule would do, writing nothing: a saved rule (name) with the fields the body gives standing in for its own (enabled to switch it on or off), or deleted (delete), or a new one, as switched on. For the alarms open now it says which would be grouped, come apart or move, under which root, and who their raise goes to while they stand alone: what an update or delete with include_open_alarms and this answer's preview field then does, or refuses to. For those that cleared in the last seven days it says what would have happened, by the connections there were then. A rule's when reads the values saved as each alarm opened, never those of now. Everything the caller may not read is left out before the rule is asked, so no name and no count tells of it. A change that a write would refuse is refused the same way. Gated by rule:read, and by alarm:read since it lists alarms (a 403).",
	}, "rule", "read"), func(ctx context.Context, in *previewCorrelationRuleInput) (*previewCorrelationRuleOutput, error) {
		if !a.allows(ctx, "alarm", "read") {
			return nil, huma.Error403Forbidden("a preview lists alarms, so it needs alarm:read")
		}
		b := in.Body
		patch, err := b.patch()
		if err != nil {
			return nil, err
		}
		change := storage.CorrelationRuleChange{Ref: b.Name, Patch: patch, Delete: b.Delete}
		if b.Name == "" {
			if b.Delete {
				return nil, huma.Error422UnprocessableEntity("delete needs name, the saved rule to delete", &huma.ErrorDetail{Location: "body.name", Message: "required with delete"})
			}
			change.New = &storage.CorrelationRuleSpec{Event: patch.Event, Related: patch.Related, Relationship: deref(patch.Relationship),
				TimeLimit: deref(patch.TimeLimit), When: deref(patch.When), Type: deref(patch.Type), CopyOf: b.CopyOf}
		}
		var people *storage.RecipientView
		if a.allows(ctx, "notification", "read") {
			people = new(recipientView(ctx, a))
		}
		p, err := gw.PreviewCorrelationRule(ctx, change, a.scopeFor(ctx, "component", "read"), people)
		if err != nil {
			return nil, mapCorrelationRuleErr(err)
		}
		out := &previewCorrelationRuleOutput{}
		out.Body.Rule, out.Body.EnabledNow, out.Body.Enabled = p.Rule, p.WasOn, p.On
		out.Body.OpenAlarms = toCorrelationOutcomeBody(p.Open)
		out.Body.ClosedAlarms.CorrelationOutcomeBody = toCorrelationOutcomeBody(p.Closed)
		out.Body.ClosedAlarms.From, out.Body.ClosedAlarms.Truncated, out.Body.ClosedAlarms.HostLinksPartial = p.ClosedFrom, p.ClosedPartly, p.HostLinksUnknown
		out.Body.TellsPeople, out.Body.Preview, out.Body.Failed = p.TellsPeople, p.Mark, strings.TrimPrefix(p.Failed, "storage: ")
		return out, nil
	})
}

// deref is what p points at, and the zero value for nil.
func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
