package template_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/labcatalog"
	"github.com/hyperscaleav/omniglass/internal/template"
)

const ruleStd = `
  - kind: standard_template
    name: r
    label: R
    standard:
      slots: [{ name: projection, label: Projection }]
      rules:
        - name: lamp
          label: Lamp
          fire_criteria: { expr: 'slot.projection["light-source-hours"] > 20000' }
          clear_criteria: { expr: 'slot.projection["light-source-hours"] < 100' }
          fire_sustain: 15s
          clear_sustain: 1m
`

// A template's rule speaks the API's shape (#3329): criteria are {expr}
// objects and sustains Go durations, as POST /system-event-rules takes them,
// so a rule moves between a template and the API unchanged.
func TestATemplateRuleSpeaksTheAPIShape(t *testing.T) {
	cat, err := template.Load(map[string][]byte{"t.yaml": []byte("templates:\n" + ruleStd)})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	tpl, err := cat.GetKind("r", template.KindStandard)
	if err != nil {
		t.Fatal(err)
	}
	f, err := template.StandardSpec(tpl, template.StandardOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := f.Rules[0]
	if *r.FireCriteria != `slot.projection["light-source-hours"] > 20000` || *r.ClearCriteria != `slot.projection["light-source-hours"] < 100` {
		t.Errorf("criteria = %q / %q", *r.FireCriteria, *r.ClearCriteria)
	}
	if r.FireSustain == nil || *r.FireSustain != 15*time.Second || r.ClearSustain == nil || *r.ClearSustain != time.Minute {
		t.Errorf("sustains = %v / %v, want 15s / 1m", r.FireSustain, r.ClearSustain)
	}
}

// The retired spellings and a sustain that is no duration are refused at
// load, naming what is wrong.
func TestATemplateRuleRefusesTheRetiredShape(t *testing.T) {
	for name, c := range map[string]struct{ from, to, want string }{
		"fire string":          {"fire_criteria: { expr: 'slot.projection[\"light-source-hours\"] > 20000' }", "fire: 'x'", "fire"},
		"seconds sustain":      {"fire_sustain: 15s", "fire_sustain_seconds: 15", "fire_sustain_seconds"},
		"sustain not duration": {"fire_sustain: 15s", "fire_sustain: soon", "fire_sustain"},
		"negative sustain":     {"clear_sustain: 1m", "clear_sustain: -1m", "clear_sustain"},
		"no fire criteria":     {"fire_criteria: { expr: 'slot.projection[\"light-source-hours\"] > 20000' }", "fire_criteria: { expr: '' }", "fire_criteria"},
	} {
		body := strings.Replace(ruleStd, c.from, c.to, 1)
		if err := load(t, body); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: Load = %v, want a refusal naming %q", name, err, c.want)
		}
	}
}

// Every rule a shipped or lab template ships under one name is defined the
// same way in each (#3329): a difference, even in its description, would
// split it into two catalog rules under one label (the classroom's
// no-picture-projection did), which the console lists as twins; and two
// different rules never share a label, for the same reason.
func TestATemplateRuleNameIsOneDefinition(t *testing.T) {
	for _, cat := range []*template.Catalog{template.Shipped(), labcatalog.Templates()} {
		seen := map[string]template.Rule{}
		labels := map[string]string{}
		for _, tpl := range cat.List(template.KindStandard) {
			for _, r := range tpl.Standard.Rules {
				if prev, ok := seen[r.Name]; ok && !reflect.DeepEqual(prev, r) {
					t.Errorf("%s: rule %s differs from another template's rule of that name", tpl.Name, r.Name)
				}
				seen[r.Name] = r
				if other, ok := labels[r.Label]; ok && other != r.Name {
					t.Errorf("%s: rule %s is labelled %q, as %s is", tpl.Name, r.Name, r.Label, other)
				}
				labels[r.Label] = r.Name
			}
		}
	}
}
