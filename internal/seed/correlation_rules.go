package seed

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

//go:embed correlation_rules.yaml
var correlationRulesYAML []byte

// correlationRuleDoc is one rule as correlation_rules.yaml says it, and as the
// docs table reads it.
type correlationRuleDoc struct {
	Name        string `yaml:"name" json:"name"`
	Label       string `yaml:"label" json:"label"`
	Description string `yaml:"description" json:"description"`
	Event       struct {
		SampleKey string `yaml:"sample_key" json:"sample_key"`
	} `yaml:"event" json:"event"`
	Related struct {
		SampleKey   string `yaml:"sample_key" json:"sample_key"`
		AlarmEffect string `yaml:"alarm_effect" json:"alarm_effect"`
		Caused      *bool  `yaml:"caused" json:"caused,omitempty"`
	} `yaml:"related_event" json:"related_event"`
	Relationship struct {
		Side      string   `yaml:"side" json:"side"`
		Protocols []string `yaml:"protocols" json:"protocols"`
		SamePort  bool     `yaml:"same_port" json:"same_port"`
	} `yaml:"relationship" json:"relationship"`
	TimeLimit string `yaml:"time_limit" json:"time_limit"`
	When      string `yaml:"when" json:"when,omitempty"`
	Cause     bool   `yaml:"cause" json:"cause"`
}

// parseCorrelationRules reads the rules strictly: a field nothing reads is an
// error, as it is on a write through the API.
func parseCorrelationRules(raw []byte) ([]correlationRuleDoc, error) {
	var doc struct {
		CorrelationRules []correlationRuleDoc `yaml:"correlation_rules"`
	}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(&doc); err != nil {
		return nil, fmt.Errorf("seed: parse correlation_rules: %w", err)
	}
	return doc.CorrelationRules, nil
}

// CorrelationRules are the shipped correlation rules, each switched on.
func CorrelationRules() ([]storage.CorrelationRuleSpec, error) {
	docs, err := parseCorrelationRules(correlationRulesYAML)
	if err != nil {
		return nil, err
	}
	out := make([]storage.CorrelationRuleSpec, len(docs))
	for i, r := range docs {
		limit, err := time.ParseDuration(r.TimeLimit)
		if err != nil {
			return nil, fmt.Errorf("seed: correlation_rule %s: time_limit: %w", r.Name, err)
		}
		out[i] = storage.CorrelationRuleSpec{Name: r.Name, Label: r.Label, Description: r.Description,
			Event:        storage.CorrelationEvent{SampleKey: r.Event.SampleKey},
			Related:      storage.CorrelationRelated{CorrelationEvent: storage.CorrelationEvent{SampleKey: r.Related.SampleKey}, AlarmEffect: r.Related.AlarmEffect, Caused: r.Related.Caused},
			Relationship: storage.CorrelationRelationship{Side: r.Relationship.Side, Protocols: r.Relationship.Protocols, SamePort: r.Relationship.SamePort},
			TimeLimit:    limit, When: r.When, Cause: r.Cause, Enabled: true}
	}
	return out, nil
}

// CorrelationFactsJSON is the shipped rules as the docs read them
// (docs/src/generated/correlation-rules.json).
func CorrelationFactsJSON() ([]byte, error) {
	docs, err := parseCorrelationRules(correlationRulesYAML)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err = enc.Encode(struct {
		Rules     []correlationRuleDoc `json:"rules"`
		NoticeGap string               `json:"notice_gap"`
	}{docs, strings.TrimSuffix(correlate.NoticeGap.String(), "0s")})
	return out.Bytes(), err
}

// seedCorrelationRules installs the shipped correlation rules (#4174).
func seedCorrelationRules(ctx context.Context, gw storage.Gateway) error {
	specs, err := CorrelationRules()
	if err != nil {
		return err
	}
	if err := gw.UpsertCorrelationRules(ctx, specs); err != nil {
		return fmt.Errorf("seed: correlation rules: %w", err)
	}
	return nil
}
