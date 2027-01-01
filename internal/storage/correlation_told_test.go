package storage_test

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// When a rule is deleted for the open alarms too, they come apart, and nobody hears
// of one twice (#4510): not somebody told as it opened on its own, and not somebody
// told past its cause. The preview names exactly who hears of each.
func TestNobodyIsToldTwiceOfAnIncludedAlarmThatComesApart(t *testing.T) {
	t.Parallel()
	f := switched(t, storage.DeliveryInbox)
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "strip-1"}, f.all, f.all, f.all, f.all, f.all); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"display-1", "display-2"} {
		if _, err := storagetest.Connect(f.ctx, f.gw, "", name, storagetest.Link{Upstream: "strip-1", Kind: connection.KindPowerCord, Port: name}, f.all); err != nil {
			t.Fatal(err)
		}
	}
	const rule = "camera-lost-power"
	preview := func(c storage.CorrelationRuleChange) *storage.CorrelationRulePreview {
		t.Helper()
		p, err := f.gw.PreviewCorrelationRule(f.ctx, c, f.all, &storage.RecipientView{All: true})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	for _, rule := range []string{"upstream-power-lost", "upstream-down"} {
		if _, err := f.gw.UpdateCorrelationRule(f.ctx, "", rule, storage.CorrelationRulePatch{Enabled: new(false)}, storage.CorrelationInclude{}, f.all); err != nil {
			t.Fatal(err)
		}
	}

	// display-1 opens on its own and is taken in by the rule, display-2 opens under it.
	stopAnswering(t, f.ctx, f.gw, "strip-1")
	early := stopAnswering(t, f.ctx, f.gw, "display-1")
	f.want(t, early.ID, "raised", "alice sent, hook queued")
	if _, err := f.gw.CreateCorrelationRule(f.ctx, "", powerRule(""), f.all, f.all); err != nil {
		t.Fatal(err)
	}
	p := preview(turned(rule, true))
	if _, err := f.gw.UpdateCorrelationRule(f.ctx, "", rule, storage.CorrelationRulePatch{Enabled: new(true)},
		storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
	late := stopAnswering(t, f.ctx, f.gw, "display-2")
	const heldBack = "alice suppressed, bob sent, hook suppressed"
	f.want(t, late.ID, "raised", heldBack)

	p = preview(storage.CorrelationRuleChange{Ref: rule, Delete: true})
	told := map[string]string{}
	for _, m := range p.Open.Moves {
		var who []string
		for _, x := range m.Told {
			if x.Recipient != "" {
				who = append(who, x.Recipient)
			} else {
				who = append(who, x.Target)
			}
		}
		sort.Strings(who)
		told[m.ComponentName] = m.Change + " " + strings.Join(who, ", ")
	}
	if len(told) != 2 || told["display-1"] != "apart hook" || told["display-2"] != "apart alice, hook" {
		t.Errorf("the preview says %q, want both apart, and nobody told who was told before", told)
	}
	if err := f.gw.DeleteCorrelationRule(f.ctx, "", rule, storage.CorrelationInclude{OpenAlarms: true, Preview: p.Mark, Read: f.all}, f.all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.SweepEventRules(f.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.want(t, early.ID, "raised", "alice sent, hook queued, hook queued")
	f.want(t, late.ID, "raised", "alice sent, alice suppressed, bob sent, hook queued, hook suppressed")
}
