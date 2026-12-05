package devseed

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/seed"
)

// MethodGap is a collection method no healthy lab component exercises yet,
// and the issue that adds it (#1370). An unbuilt one is not in the binary at
// all (no driver, no registry transport) and is listed so the gap is said
// out loud.
type MethodGap struct {
	Issue   string
	Unbuilt bool
	// Why is the reason, one line, rendered beside the gap in the docs
	// (MethodFactsJSON).
	Why string
}

// MethodGaps are the collection methods the dev lab does not exercise, keyed
// by driver or transport name. The coverage test fails on a method neither
// exercised nor listed here, and on a listed one the lab exercises now; the
// lab's own check skips them.
var MethodGaps = map[string]MethodGap{
	"websocket":     {Issue: "#1414", Why: "no simulated device speaks a plain ws face, and no driver rides it"},
	"push-listener": {Issue: "#1148", Unbuilt: true, Why: "the shared push listener is not built"},
	"syslog":        {Issue: "#1149", Unbuilt: true, Why: "the syslog transport is not built"},
	"snmp-trap":     {Issue: "#1150", Unbuilt: true, Why: "the SNMP trap transport is not built"},
	// The teaching-space gear (#3176) is placed by the university world alone:
	// the corporate world has no lectern, capture or assistive listening.
	// #3191 has the coverage test accept a healthy component in the lab that
	// places it.
	"kestrel-folio-api":  {Issue: "#3191", Why: "the document camera's driver runs in the university lab; the corporate world places no document camera"},
	"basalt-agent-api":   {Issue: "#3191", Why: "the lectern PC's driver runs in the university lab; the corporate world places no lectern PC"},
	"shinra-capture-api": {Issue: "#3191", Why: "the capture appliance's driver runs in the university lab; the corporate world places no capture appliance"},
	"lyra-assist-api":    {Issue: "#3191", Why: "the assistive listening driver runs in the university lab; the corporate world places no transmitter"},
}

// MethodFacts is what the docs render of the collection-method coverage
// (docs/src/generated/methods.json, via cmd/labgen on make gen, #1419): the
// healthy and planted endpoints the training scene attaches beyond the plan's
// own, on the learner's world (the corporate scenario at SceneFactsSystems,
// ADR-2863), and the methods no lab exercises. Read from the scene and
// MethodGaps, so a moved endpoint or a closed gap changes the page and a stale
// one fails the drift test.
type MethodFacts struct {
	Methods []MethodRow `json:"methods"`
	Gaps    []GapRow    `json:"gaps"`
}

// MethodRow is one sim_endpoints entry: a driver attached, or a transport
// probed bare, on a component of the learner's world.
type MethodRow struct {
	Method string `json:"method"`
	// Kind is "driver" or "transport".
	Kind string `json:"kind"`
	// Transport is the wire a driver rides; empty on a transport row.
	Transport string `json:"transport,omitempty"`
	Component string `json:"component"`
	// PlaceKey is the name of the room the component sits in (stable; use for
	// filtering).
	PlaceKey string `json:"placeKey"`
	// Place is how the room reads: the label of the system it holds, then the
	// room's name ("Auditorium (hq-tower-12-01)").
	Place string `json:"place"`
	Label string `json:"label"`
	// Planted marks an endpoint broken on purpose: it does not count as the
	// method running healthy.
	Planted bool `json:"planted,omitempty"`
}

// GapRow is one MethodGaps entry.
type GapRow struct {
	Method  string `json:"method"`
	Issue   string `json:"issue"`
	Unbuilt bool   `json:"unbuilt,omitempty"`
	Why     string `json:"why"`
}

// MethodFactsScene is the scene whose endpoints the method table renders: the
// learner's lab's.
const MethodFactsScene = "training"

// BuildMethodFacts derives the facts from the training scene resolved on its
// scenario at SceneFactsSystems, the shipped driver specs and MethodGaps.
func BuildMethodFacts() (MethodFacts, error) {
	p, err := sceneFactsPlan(MethodFactsScene)
	if err != nil {
		return MethodFacts{}, err
	}
	k, err := shippedSceneDoc(MethodFactsScene, p.Scenario)
	if err != nil {
		return MethodFacts{}, err
	}
	labelOf := map[string]string{}
	for _, site := range p.Sites {
		for _, sys := range site.Systems {
			labelOf[sys.Name] = firstNonEmpty(sys.Label, sys.Name)
		}
	}
	facts := MethodFacts{Methods: []MethodRow{}, Gaps: []GapRow{}}
	for _, se := range k.SimEndpoints {
		r, err := scenario.ParseRole(se.Component)
		if err != nil {
			return MethodFacts{}, fmt.Errorf("devseed: sim endpoint %q: %w", se.Label, err)
		}
		got, ok := p.Pick(r)
		if !ok || got.Component == "" || got.System == "" {
			return MethodFacts{}, fmt.Errorf("devseed: sim endpoint %q names %q, which the learner's world does not place", se.Label, se.Component)
		}
		row := MethodRow{Component: got.Component, PlaceKey: got.Room, Place: labelOf[got.System] + " (" + got.Room + ")",
			Label: se.Label, Planted: se.PlantedFault != ""}
		if se.Driver != "" {
			spec, err := seed.ShippedDriverSpec(se.Driver)
			if err != nil {
				return MethodFacts{}, fmt.Errorf("devseed: sim endpoint %q: %w", se.Label, err)
			}
			row.Method, row.Kind, row.Transport = se.Driver, "driver", spec.Transport
		} else {
			row.Method, row.Kind = se.Transport, "transport"
		}
		facts.Methods = append(facts.Methods, row)
	}
	for name, g := range MethodGaps {
		facts.Gaps = append(facts.Gaps, GapRow{Method: name, Issue: g.Issue, Unbuilt: g.Unbuilt, Why: g.Why})
	}
	sort.Slice(facts.Gaps, func(i, j int) bool { return facts.Gaps[i].Method < facts.Gaps[j].Method })
	return facts, nil
}

// MethodFactsJSON renders BuildMethodFacts as the committed JSON the docs read.
func MethodFactsJSON() ([]byte, error) {
	facts, err := BuildMethodFacts()
	if err != nil {
		return nil, err
	}
	out, err := json.MarshalIndent(facts, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("devseed: method facts: %w", err)
	}
	return append(out, '\n'), nil
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
