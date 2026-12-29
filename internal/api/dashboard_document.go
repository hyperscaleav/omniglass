package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// The dashboard document (#1829, ADR-1829). These types are the one place its
// shape is written: the API reference, the console's types, the CLI and the
// JSON Schema at api/dashboard.schema.json are all generated from them.

// dashboardSchemaVersion is the version of the document this server reads and
// writes. A change an older document would not survive takes the next number.
const dashboardSchemaVersion = 1

// dashboardColumns is how many columns the grid has.
const dashboardColumns = 24

// DashboardDocument is one whole dashboard as a person or an agent writes it.
type DashboardDocument struct {
	SchemaVersion int `json:"schema_version" enum:"1" doc:"The version of the document format. This server reads version 1 and refuses any other"`
	CatalogCreateNamespace
	Name        string                `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" example:"system-health" doc:"The dashboard's name, unique among yours (lowercase letters, digits and hyphens). Fixed once created"`
	Label       string                `json:"label,omitempty" maxLength:"200" doc:"What people see in place of the name"`
	Description string                `json:"description,omitempty" maxLength:"2000" doc:"What the dashboard is for"`
	TemplateRef *dashboardTemplateRef `json:"template_ref,omitempty" doc:"The template this dashboard was copied from, for the record. Nothing is read from it again: the copy is its own dashboard"`
	Variables   []dashboardVariable   `json:"variables,omitempty" maxItems:"20" doc:"What a person picks to point the dashboard at something"`
	Widgets     []dashboardWidget     `json:"widgets,omitempty" maxItems:"100" doc:"What the dashboard shows"`
}

type dashboardTemplateRef struct {
	Name    string `json:"name" minLength:"1" maxLength:"100" doc:"The template's name"`
	Version string `json:"version,omitempty" maxLength:"64" doc:"The template's version when it was copied"`
}

type dashboardVariable struct {
	Name    string          `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" example:"system" doc:"The name a widget uses it by, unique in the dashboard"`
	Label   string          `json:"label,omitempty" maxLength:"200" doc:"What people see in place of the name"`
	Kind    string          `json:"kind" enum:"component,system" doc:"The kind of thing it picks, one a view binding can read"`
	Filter  *viewFilterBody `json:"filter,omitempty" doc:"Narrows what may be picked, as a binding's filter does. A person is only ever offered what they can see"`
	Multi   bool            `json:"multi,omitempty" doc:"Whether more than one may be picked at once. Its value is a list either way"`
	Default []string        `json:"default,omitempty" maxItems:"200" doc:"What it starts on: a list of names, uuids or dotted addresses, at most one unless multi is true"`
}

type dashboardWidget struct {
	ID         string           `json:"id" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" example:"temperature" doc:"The widget's own id, unique in the dashboard. You choose it, and it stays the same however the widget is moved or changed"`
	Type       string           `json:"type" minLength:"1" maxLength:"64" pattern:"^[a-z0-9][a-z0-9-]*$" example:"metric-chart" doc:"The kind of widget that draws it. Any name is accepted"`
	Label      string           `json:"label,omitempty" maxLength:"200" doc:"The heading over the widget"`
	Grid       dashboardGrid    `json:"grid" doc:"Where it sits"`
	StackOrder *int             `json:"stack_order,omitempty" minimum:"0" maximum:"10000" doc:"Where it comes when the widgets stack in one column on a narrow screen, lowest first. Unset, widgets stack in reading order: top to bottom, then left to right"`
	Variable   string           `json:"variable,omitempty" maxLength:"100" doc:"The dashboard variable whose picks the binding reads. The binding names the same kind and gives no refs or filter of its own"`
	Binding    *viewBindingBody `json:"binding,omitempty" doc:"The query the widget reads by, exactly what POST /views:run takes. It is stored as written and run as whoever opens the dashboard, so they see only what their own scope reaches. Its range may be left out, for whoever runs it to fill in"`
	Options    dashboardOptions `json:"options,omitempty" doc:"Settings for this type of widget. What they mean is not checked. Every value is kept as sent, though not the order of the keys. A number may take 100 characters written out in full"`
}

// dashboardOptions is a JSON object kept as the text it was sent as. Reading
// it into Go values would round a large whole number, and a widget nobody
// touched would change when the one beside it did.
type dashboardOptions json.RawMessage

func (o dashboardOptions) MarshalJSON() ([]byte, error) { return json.RawMessage(o).MarshalJSON() }

func (o *dashboardOptions) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		*o = nil
		return nil
	}
	return (*json.RawMessage)(o).UnmarshalJSON(raw)
}

// Schema says it is an object with any fields.
func (dashboardOptions) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, AdditionalProperties: &huma.Schema{}}
}

// exponentLength is how many characters the numbers in raw grow by when their
// exponents are written out, as the database does. It refuses a number that
// takes more than numberLengthLimit that way, since 1e-9999 is short to send
// and long to read back.
func exponentLength(raw []byte) (int, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	total := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return 0, err
		}
		n, ok := tok.(json.Number)
		if !ok {
			continue
		}
		grows := 0
		if i := strings.IndexAny(n.String(), "eE"); i >= 0 {
			if grows, err = strconv.Atoi(n.String()[i+1:]); err != nil {
				grows = numberLengthLimit
			}
			grows = max(grows, -grows)
		}
		if len(n)+grows > numberLengthLimit {
			return 0, fmt.Errorf("the number %.20s takes more than %d characters written out in full", n, numberLengthLimit)
		}
		total += grows
	}
}

type dashboardGrid struct {
	X int `json:"x" minimum:"0" maximum:"23" doc:"The column its left edge is in, from 0. The grid has 24"`
	Y int `json:"y" minimum:"0" maximum:"10000" doc:"The row its top edge is in, from 0"`
	W int `json:"w" minimum:"1" maximum:"24" doc:"Its width in columns; x plus w is at most 24"`
	H int `json:"h" minimum:"1" maximum:"1000" doc:"Its height in rows"`
}

// checkDashboardVersion refuses a document in a version this server does not
// know, before anything else in it is read: another version's fields may mean
// something else, so errors about them would mislead. A missing version, or
// one that is not a whole number, is left to the schema.
func checkDashboardVersion(body []byte) error {
	var doc struct {
		SchemaVersion json.RawMessage `json:"schema_version"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil
	}
	v, ok := new(big.Int).SetString(string(doc.SchemaVersion), 10)
	if !ok || v.Cmp(big.NewInt(dashboardSchemaVersion)) == 0 {
		return nil
	}
	return &huma.ErrorDetail{
		Location: "body.schema_version", Value: json.RawMessage(doc.SchemaVersion),
		Message: fmt.Sprintf("schema_version %s is not one this server knows; it reads version %d", v, dashboardSchemaVersion),
	}
}

// dashboardProblems is everything wrong with a document that its schema cannot
// say: names used twice, a widget off the grid, a binding the read would
// refuse, a variable that does not fit its widget. It returns all of them,
// each at its field. It runs only on a document its schema accepts, so fixing
// what the schema refused can bring these out.
func dashboardProblems(variables []dashboardVariable, widgets []dashboardWidget) []error {
	var out []error
	at := func(location, format string, args ...any) {
		out = append(out, &huma.ErrorDetail{Location: location, Message: fmt.Sprintf(format, args...)})
	}
	kinds := map[string]string{}
	for i, v := range variables {
		loc := fmt.Sprintf("body.variables[%d]", i)
		if _, taken := kinds[v.Name]; taken {
			at(loc+".name", "another variable is already named %s", v.Name)
		}
		kinds[v.Name] = v.Kind
		// The binding's own check, so a variable takes the filters a binding takes.
		if _, err := toViewBinding(viewBindingBody{Primitive: "event", Kind: v.Kind, Filter: v.Filter, WindowSeconds: 1}); err != nil {
			at(loc+".filter", "%s", err)
		}
		if len(v.Default) > 1 && !v.Multi {
			at(loc+".default", "%d picked, but multi is not set", len(v.Default))
		}
		if slices.Contains(v.Default, "") {
			at(loc+".default", "a ref is empty")
		}
	}
	seen := map[string]bool{}
	for i, w := range widgets {
		loc := fmt.Sprintf("body.widgets[%d]", i)
		if seen[w.ID] {
			at(loc+".id", "another widget already has the id %s", w.ID)
		}
		seen[w.ID] = true
		if w.Grid.X+w.Grid.W > dashboardColumns {
			at(loc+".grid", "x plus w is %d, past the grid's %d columns", w.Grid.X+w.Grid.W, dashboardColumns)
		}
		if _, err := exponentLength(w.Options); err != nil {
			at(loc+".options", "%s", err)
		}
		if b := w.Binding; b != nil {
			if b.Page != "" {
				at(loc+".binding.page", "a page is a place in one read's results; a stored binding starts at the first")
			}
			if err := checkStoredBinding(*b); err != nil {
				at(loc+".binding", "%s", err)
			}
		}
		if w.Variable == "" {
			continue
		}
		kind, declared := kinds[w.Variable]
		switch {
		case !declared:
			at(loc+".variable", "the dashboard has no variable named %s", w.Variable)
		case w.Binding == nil:
			at(loc+".variable", "a variable fills in what a binding reads, and the widget has no binding")
		case len(w.Binding.Refs) > 0 || w.Binding.Filter != nil:
			at(loc+".variable", "the variable says what is read, so the binding gives no refs or filter")
		case w.Binding.Kind != kind:
			at(loc+".binding.kind", "the variable %s picks a %s, not a %s", w.Variable, kind, w.Binding.Kind)
		}
	}
	return out
}

// checkStoredBinding holds a stored binding to the rules the read runs it
// under. One with no range at all is fine here: whoever runs it fills one in,
// and any range stands in for it.
func checkStoredBinding(b viewBindingBody) error {
	b.Page = ""
	if b.From == nil && b.To == nil && b.WindowSeconds == 0 {
		b.WindowSeconds = 1
	}
	_, err := toViewBinding(b)
	return err
}

// DashboardSchemaJSON is the document's JSON Schema on its own, for an editor
// or an agent to check a dashboard against without the rest of the API
// (`make gen` writes it to api/dashboard.schema.json).
func DashboardSchemaJSON() ([]byte, error) {
	reg := huma.NewMapRegistry("#/$defs/", huma.DefaultSchemaNamer)
	root := huma.SchemaFromType(reg, reflect.TypeFor[DashboardDocument]())
	raw, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	doc := map[string]any{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	doc["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	doc["title"] = "Omniglass dashboard"
	doc["description"] = "The shape of a dashboard. A schema cannot say everything the server checks: that names and ids are not used twice, that a widget ends inside the grid, that a binding is one a read would run, that a widget's variable is declared and fits its binding, or how large the whole may be."
	doc["$defs"] = reg.Map()
	// The server takes the line an editor finds the schema by, and drops it.
	doc["properties"].(map[string]any)["$schema"] = map[string]any{"type": "string", "description": "Where an editor finds this schema. Not stored"}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
