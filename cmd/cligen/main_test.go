package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestBodyFieldsJSON asserts that a body property with no scalar flag type of its
// own (an untyped `any` value, an object) is marked JSON so its flag string is
// parsed as JSON before it enters the request body, while a string passes
// through. This is the fix that lets `variable create --value 30` send the number
// 30 and `secret create --fields '{...}'` send the object, not their
// quoted-string forms.
//
// The boolean's expectation MOVED with #711: it used to be a JSON-parsed string
// flag (`propagates.JSON == true`, rendering `jsonOrString(fPropagates)`) and is
// now a real bool flag, because a type the schema states is a type the flag can
// carry. The JSON spelling stays for exactly the shapes a shell flag cannot type.
func TestBodyFieldsJSON(t *testing.T) {
	const docRaw = `{"components":{"schemas":{"CreateBody":{
	  "required":["name","value"],
	  "properties":{
	    "name":{"type":"string"},
	    "value":{"description":"the value, any shape"},
	    "fields":{"type":"object"},
	    "propagates":{"type":"boolean"}
	  }}}}}`
	const opRaw = `{"operationId":"create-thing","requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/CreateBody"}}}}}`
	var doc spec
	if err := json.Unmarshal([]byte(docRaw), &doc); err != nil {
		t.Fatalf("doc: %v", err)
	}
	var op operation
	if err := json.Unmarshal([]byte(opRaw), &op); err != nil {
		t.Fatalf("op: %v", err)
	}

	byName := map[string]bodyField{}
	for _, f := range bodyFields(doc, op) {
		byName[f.Name] = f
	}
	if byName["name"].JSON {
		t.Errorf("string field name should not be JSON: %+v", byName["name"])
	}
	if !byName["value"].JSON {
		t.Errorf("untyped value field should be JSON: %+v", byName["value"])
	}
	if !byName["fields"].JSON {
		t.Errorf("object field should be JSON: %+v", byName["fields"])
	}
	if byName["propagates"].JSON {
		t.Errorf("boolean field should be a bool flag, not a JSON-parsed string: %+v", byName["propagates"])
	}

	// The rendered source parses the JSON fields and passes the typed ones through.
	cmd := buildCommand(doc, "/api/v1", "/things", "post", op)
	roots, err := tree([]command{cmd})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	out, err := render(roots)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	src := string(out)
	for _, want := range []string{
		`body["value"] = jsonOrString(fValue)`,
		`body["fields"] = jsonOrString(fFields)`,
		`body["propagates"] = fPropagates`,
		`body["name"] = fName`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("generated source missing %q", want)
		}
	}
}

// TestBodyFieldFlagsCarryTheSchemaType is #711: the flag's type is a fact the
// OpenAPI already states, so a body field whose schema says integer generates an
// integer flag and is refused by the flag parser rather than by the server's 422.
//
// The three-way split is the decision. A scalar the shell can type (string,
// integer, number, boolean) takes that flag type. Everything else (an object, an
// array, an untyped `any`, a $ref) keeps ONE string flag parsed as JSON, because
// there is no shell-native spelling of a nested value and the alternatives
// (repeated key=value pairs, a flag per leaf) can express neither nesting nor
// `null`. A NULLABLE scalar keeps the JSON spelling for the same reason: `null`
// is the value that clears a field under an update mask (ADR-0106), and a typed
// flag has no null to send.
func TestBodyFieldFlagsCarryTheSchemaType(t *testing.T) {
	const docRaw = `{"components":{"schemas":{"CreateBody":{
	  "properties":{
	    "name":{"type":"string"},
	    "settle_window_seconds":{"type":"integer","format":"int64"},
	    "ratio":{"type":"number"},
	    "propagates":{"type":"boolean"},
	    "fields":{"type":"object"},
	    "default_tags":{"type":["array","null"]},
	    "value":{"description":"any shape at all"},
	    "name_rule":{"$ref":"#/components/schemas/NameRuleBody"},
	    "retries":{"type":["integer","null"]},
	    "icon":{"type":["string","null"]}
	  }}}}}`
	const opRaw = `{"operationId":"create-thing","requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/CreateBody"}}}}}`
	var doc spec
	if err := json.Unmarshal([]byte(docRaw), &doc); err != nil {
		t.Fatalf("doc: %v", err)
	}
	var op operation
	if err := json.Unmarshal([]byte(opRaw), &op); err != nil {
		t.Fatalf("op: %v", err)
	}

	byName := map[string]bodyField{}
	for _, f := range bodyFields(doc, op) {
		byName[f.Name] = f
	}
	cases := []struct {
		field, goType, flagFunc, zero string
		json                          bool
	}{
		{"name", "string", "StringVar", `""`, false},
		{"settle_window_seconds", "int", "IntVar", "0", false},
		{"ratio", "float64", "Float64Var", "0", false},
		{"propagates", "bool", "BoolVar", "false", false},
		{"fields", "string", "StringVar", `""`, true},
		{"default_tags", "string", "StringVar", `""`, true},
		{"value", "string", "StringVar", `""`, true},
		{"name_rule", "string", "StringVar", `""`, true},
		{"retries", "string", "StringVar", `""`, true},
		// A nullable string is the one nullable case that stays a plain string
		// flag: this API clears a string with the empty string, and JSON-parsing
		// it would make a name that is literally `30` need quoting.
		{"icon", "string", "StringVar", `""`, false},
	}
	for _, tc := range cases {
		got, ok := byName[tc.field]
		if !ok {
			t.Fatalf("no body field %q, got %v", tc.field, byName)
		}
		if got.GoType != tc.goType || got.FlagFunc != tc.flagFunc || got.Zero != tc.zero || got.JSON != tc.json {
			t.Errorf("%s = {GoType:%s FlagFunc:%s Zero:%s JSON:%v}, want {GoType:%s FlagFunc:%s Zero:%s JSON:%v}",
				tc.field, got.GoType, got.FlagFunc, got.Zero, got.JSON,
				tc.goType, tc.flagFunc, tc.zero, tc.json)
		}
	}

	cmd := buildCommand(doc, "/api/v1", "/things", "post", op)
	roots, err := tree([]command{cmd})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	out, err := render(roots)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	src := string(out)
	for _, want := range []string{
		`var fSettleWindowSeconds int`,
		`var fPropagates bool`,
		`var fRatio float64`,
		`var fNameRule string`,
		`cmd.Flags().IntVar(&fSettleWindowSeconds, "settle-window-seconds", 0,`,
		`cmd.Flags().BoolVar(&fPropagates, "propagates", false,`,
		`cmd.Flags().Float64Var(&fRatio, "ratio", 0,`,
		`cmd.Flags().StringVar(&fNameRule, "name-rule", "",`,
		`body["settle_window_seconds"] = fSettleWindowSeconds`,
		`body["name_rule"] = jsonOrString(fNameRule)`,
		`body["retries"] = jsonOrString(fRetries)`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("generated source missing %q\n---\n%s", want, src)
		}
	}
}

// TestExamplePlaceholderNamesTheType keeps the rendered example honest once the
// flags are typed: `--position position` reads as a runnable line and is not one,
// and with an int flag it is now refused by the parser rather than by the server.
// A required flag's placeholder therefore names what the flag takes.
func TestExamplePlaceholderNamesTheType(t *testing.T) {
	const docRaw = `{"components":{"schemas":{"SwapBody":{
	  "required":["position","fields","label"],
	  "properties":{
	    "position":{"type":"integer"},
	    "fields":{"type":"object"},
	    "label":{"type":"string"}
	  }}}}}`
	const opRaw = `{"operationId":"swap-thing","requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/SwapBody"}}}}}`
	var doc spec
	if err := json.Unmarshal([]byte(docRaw), &doc); err != nil {
		t.Fatalf("doc: %v", err)
	}
	var op operation
	if err := json.Unmarshal([]byte(opRaw), &op); err != nil {
		t.Fatalf("op: %v", err)
	}
	cmd := buildCommand(doc, "/api/v1", "/things:swap", "post", op)
	for _, want := range []string{"--position <int>", "--fields <json>", "--label label"} {
		if !strings.Contains(cmd.Example, want) {
			t.Errorf("example %q missing %q", cmd.Example, want)
		}
	}
}

// TestBuildCommandPathParams asserts that the generated request path substitutes
// path parameters as %s slots and binds them as positional args, in path order,
// for regular item paths, nested collections, and AIP :verb custom methods (the
// last is the regression: a {id}:archive segment must still bind the id).
func TestBuildCommandPathParams(t *testing.T) {
	const base = "/api/v1"
	cases := []struct {
		name     string
		path     string
		method   string
		wantPath string
		wantArgs []string
	}{
		{"item get", "/users/{id}", "get", "/api/v1/users/%s", []string{"id"}},
		{"collection list", "/users", "get", "/api/v1/users", nil},
		{"nested collection", "/users/{id}/grants", "get", "/api/v1/users/%s/grants", []string{"id"}},
		{"custom method archive", "/users/{id}:archive", "post", "/api/v1/users/%s:archive", []string{"id"}},
		{"custom method resetPassword", "/users/{id}:resetPassword", "post", "/api/v1/users/%s:resetPassword", []string{"id"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := buildCommand(spec{}, base, tc.path, tc.method, operation{})
			if cmd.APIPath != tc.wantPath {
				t.Errorf("APIPath = %q, want %q", cmd.APIPath, tc.wantPath)
			}
			if strings.Contains(cmd.APIPath, "{") {
				t.Errorf("APIPath %q still holds a literal path parameter", cmd.APIPath)
			}
			if len(cmd.Args) != len(tc.wantArgs) {
				t.Fatalf("Args = %v, want %v", cmd.Args, tc.wantArgs)
			}
			for i, a := range tc.wantArgs {
				if cmd.Args[i] != a {
					t.Errorf("Args[%d] = %q, want %q", i, cmd.Args[i], a)
				}
			}
		})
	}
}

// TestBuildCommandQueryParams asserts that an operation's OpenAPI query
// parameters become optional cobra flags: snake_case names map to kebab-case
// flags, the OpenAPI type picks the flag setter, and a required param is marked
// required. The user-list op (kind + include_archived) is the worked case.
func TestBuildCommandQueryParams(t *testing.T) {
	op := operation{Parameters: []param{
		{Name: "kind", In: "query", Description: "Optionally filter by user kind", Schema: paramSchema{Type: "string"}},
		{Name: "include_archived", In: "query", Description: "Include archived users", Schema: paramSchema{Type: "boolean"}},
		{Name: "page", In: "query", Required: true, Schema: paramSchema{Type: "integer"}},
		{Name: "id", In: "path", Schema: paramSchema{Type: "string"}}, // must be ignored
	}}
	cmd := buildCommand(spec{}, "/api/v1", "/users", "get", op)

	if len(cmd.Query) != 3 {
		t.Fatalf("Query = %+v, want 3 query fields (path param excluded)", cmd.Query)
	}
	byFlag := map[string]queryField{}
	for _, q := range cmd.Query {
		byFlag[q.Flag] = q
	}

	kind, ok := byFlag["kind"]
	if !ok {
		t.Fatalf("missing --kind flag, got %+v", cmd.Query)
	}
	if kind.Name != "kind" || kind.FlagFunc != "StringVar" || kind.GoType != "string" || kind.Required {
		t.Errorf("kind flag = %+v, want string StringVar not required", kind)
	}

	ia, ok := byFlag["include-archived"]
	if !ok {
		t.Fatalf("missing --include-archived flag, got %+v", cmd.Query)
	}
	if ia.Name != "include_archived" || ia.FlagFunc != "BoolVar" || ia.GoType != "bool" {
		t.Errorf("include-archived flag = %+v, want bool BoolVar", ia)
	}

	page, ok := byFlag["page"]
	if !ok {
		t.Fatalf("missing --page flag, got %+v", cmd.Query)
	}
	if page.FlagFunc != "IntVar" || page.GoType != "int" || !page.Required {
		t.Errorf("page flag = %+v, want int IntVar required", page)
	}
}

// TestRenderQueryFlags asserts the generated Go source for an op with a query
// parameter both declares the flag and appends the set value to the request
// query string.
func TestRenderQueryFlags(t *testing.T) {
	op := operation{
		OperationID: "list-users",
		Summary:     "List users",
		Parameters: []param{
			{Name: "include_archived", In: "query", Description: "Include archived users", Schema: paramSchema{Type: "boolean"}},
		},
	}
	cmd := buildCommand(spec{}, "/api/v1", "/users", "get", op)
	roots, err := tree([]command{cmd})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	out, err := render(roots)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	src := string(out)
	for _, want := range []string{
		`cmd.Flags().BoolVar(&qIncludeArchived, "include-archived", false,`,
		`if cmd.Flags().Changed("include-archived") {`,
		`q.Set("include_archived", fmt.Sprintf("%v", qIncludeArchived))`,
		`path += "?" + enc`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("generated source missing %q\n---\n%s", want, src)
		}
	}
}

// TestTypeCatalogCommandNames pins the naming rule on the catalogs: a resource
// is ONE kebab-case noun, and a space beneath it means the thing it owns. So the
// catalog and its property contract share `location-type`, and neither needs an
// override.
//
// It previously asserted `type <kind> <verb>`, from when the CRUD sat under a
// `/types` umbrella while the contract sat on a flat `/location-types`. That gave
// one entity two command groups; ADR-0060 retired the umbrella. The standard
// catalog has always been the shape the others now have.
func TestTypeCatalogCommandNames(t *testing.T) {
	cases := []struct {
		opID, path, method string
		want               []string
	}{
		{"create-location-type", "/location-types", "post", []string{"location-type", "create"}},
		{"delete-location-type", "/location-types/{id}", "delete", []string{"location-type", "delete"}},
		{"list-secret-types", "/secret-types", "get", []string{"secret-type", "list"}},
		{"delete-standard", "/standards/{id}", "delete", []string{"standard", "delete"}},
		// The contract is a genuine sub-collection, so it nests under the same noun.
		{"list-location-type-properties", "/location-types/{id}/properties", "get",
			[]string{"location-type", "property", "list"}},
	}
	for _, tc := range cases {
		got := commandWords(tc.path, tc.method, tc.opID)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %v want %v", tc.opID, got, tc.want)
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: got %v want %v", tc.opID, got, tc.want)
			}
		}
	}
}

// TestExampleShowsThePathParamExample keeps the CLI's examples on names (#1133):
// a path parameter whose OpenAPI schema carries an example renders that example
// in the command's Example line instead of a <placeholder>, and a value the
// shell would expand (a dotted address's $comp accessor) is single-quoted so the
// line runs as printed. A parameter with no example keeps its placeholder.
func TestExampleShowsThePathParamExample(t *testing.T) {
	const opRaw = `{"operationId":"retry-endpoint","parameters":[
	  {"name":"endpoint","in":"path","required":true,"schema":{"type":"string","examples":["boi.17c.415a.$comp.display-1/https"]}},
	  {"name":"grantId","in":"path","required":true,"schema":{"type":"string"}}
	]}`
	var op operation
	if err := json.Unmarshal([]byte(opRaw), &op); err != nil {
		t.Fatalf("op: %v", err)
	}
	cmd := buildCommand(spec{}, "/api/v1", "/endpoints/{endpoint}/grants/{grantId}:retry", "post", op)
	want := `omniglass endpoint grant retry 'boi.17c.415a.$comp.display-1/https' <grantId>`
	if strings.TrimSpace(cmd.Example) != want {
		t.Errorf("example = %q, want %q", strings.TrimSpace(cmd.Example), want)
	}

	if got := shellWord("demo-panel-login"); got != "demo-panel-login" {
		t.Errorf("shellWord(a plain name) = %q, want it bare", got)
	}
	if got := shellWord("it's here"); got != `'it'\''s here'` {
		t.Errorf("shellWord(a quote) = %q, want it escaped inside single quotes", got)
	}
}

// TestArgHelpSaysHowToDisambiguateARepeatedName pins #1134's one line of arg
// doc: a tree-entity argument (one the API addresses by dotted address) says a
// uuid or a dotted address disambiguates a repeated name, and an argument with
// no address form does not claim it.
func TestArgHelpSaysHowToDisambiguateARepeatedName(t *testing.T) {
	const opRaw = `{"operationId":"list-system-alarms","description":"Lists the alarms.","parameters":[
	  {"name":"name","in":"path","required":true,"description":"The system's name, or a dotted address (e.g. boi.17c.$sys.av)","schema":{"type":"string"}},
	  {"name":"outpost","in":"path","required":true,"description":"The outpost's name","schema":{"type":"string"}}
	]}`
	var op operation
	if err := json.Unmarshal([]byte(opRaw), &op); err != nil {
		t.Fatalf("op: %v", err)
	}
	cmd := buildCommand(spec{}, "/api/v1", "/systems/{name}/outposts/{outpost}/alarms", "get", op)
	if !strings.HasPrefix(cmd.Long, "Lists the alarms.\n\nArguments:\n") {
		t.Errorf("long = %q, want the description then an Arguments section", cmd.Long)
	}
	for _, want := range []string{"<name>", "uuid or its dotted address"} {
		if !strings.Contains(cmd.Long, want) {
			t.Errorf("long = %q, want %q", cmd.Long, want)
		}
	}
	if strings.Contains(cmd.Long, "<outpost>") {
		t.Errorf("long = %q, documents <outpost>, which has no address form", cmd.Long)
	}
	if got := buildCommand(spec{}, "/api/v1", "/healthz", "get", operation{Description: "ok"}).Long; got != "ok" {
		t.Errorf("long of an argless command = %q, want it untouched", got)
	}
}

// TestTreeRefusesACommandPathCollision pins that `make gen` fails when two
// operations derive one CLI command path, instead of silently keeping the later
// one. Repro of the bug: register POST /auth/me/action-rules/{name}:test and
// POST /auth/me/action-rules:test, run make gen, read the CLI reference: one
// `omniglass auth me action-rule test`, the other operation gone. The runtime
// guard in internal/cli cannot see it because only one cobra command is emitted.
func TestTreeRefusesACommandPathCollision(t *testing.T) {
	op := func(id, method, path string, words ...string) command {
		return command{Words: words, OperationID: id, Method: method, APIPath: path}
	}
	named := op("test-auth-me-action-rule", "POST", "/api/v1/auth/me/action-rules/%s:test", "auth", "me", "action-rule", "test")
	draft := op("test-auth-me-action-rules", "POST", "/api/v1/auth/me/action-rules:test", "auth", "me", "action-rule", "test")

	_, err := tree([]command{named, draft})
	if err == nil {
		t.Fatal("tree returned no error for two operations deriving one path")
	}
	for _, w := range []string{
		"test-auth-me-action-rule", "POST /api/v1/auth/me/action-rules/%s:test",
		"test-auth-me-action-rules", "POST /api/v1/auth/me/action-rules:test",
		`both derive "auth me action-rule test"`,
	} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q lacks %q", err, w)
		}
	}

	t.Run("distinct paths generate cleanly", func(t *testing.T) {
		other := op("test-auth-me-action-rules", "POST", "/api/v1/auth/me/action-rules:test", "auth", "me", "action-rule", "test-draft")
		roots, err := tree([]command{named, other})
		if err != nil {
			t.Fatalf("tree: %v", err)
		}
		if len(roots) != 1 {
			t.Errorf("roots = %d, want 1 (auth)", len(roots))
		}
	})

	// A path that is both a command and a group is allowed (ADR-0059's tree has
	// `component property` beside `component property list`): only a duplicate
	// path is refused.
	t.Run("a command beside its own group is not a collision", func(t *testing.T) {
		group := op("list-component-properties", "GET", "/api/v1/components/%s/properties", "component", "property", "list")
		leaf := op("get-component-property", "GET", "/api/v1/components/%s/property", "component", "property")
		for _, cmds := range [][]command{{group, leaf}, {leaf, group}} {
			if _, err := tree(cmds); err != nil {
				t.Errorf("tree: %v", err)
			}
		}
	})
}

// TestCurrentSpecDerivesDistinctCommandPaths runs the real OpenAPI document
// through the generator's own path: no two operations may derive one command.
func TestCurrentSpecDerivesDistinctCommandPaths(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc spec
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if _, err := tree(buildCommands(doc, "/api/v1")); err != nil {
		t.Fatal(err)
	}
}

// TestAFreeFormBodyRendersABodyFlag is #1333. A request body that is an object
// with no declared properties (an RFC 7386 merge patch such as PATCH
// /settings/{namespace}, whose keys are the namespace's own) has nothing for
// bodyFields to turn into per-property flags. It used to render a leaf that
// passed a nil body, so the command could not carry the one thing it exists to
// send. The generator now emits a --body JSON flag (and --body-file) and passes
// the parsed document to runAPICommand. A schema that DOES declare properties
// keeps its per-property flags and gains neither.
func TestAFreeFormBodyRendersABodyFlag(t *testing.T) {
	const docRaw = `{"components":{"schemas":{"CreateBody":{"properties":{"name":{"type":"string"}}}}}}`
	var doc spec
	if err := json.Unmarshal([]byte(docRaw), &doc); err != nil {
		t.Fatalf("doc: %v", err)
	}
	opFor := func(schema string) operation {
		var op operation
		raw := `{"operationId":"patch-thing","requestBody":{"required":true,"content":{"application/json":{"schema":` + schema + `}}}}`
		if err := json.Unmarshal([]byte(raw), &op); err != nil {
			t.Fatalf("op: %v", err)
		}
		return op
	}
	renderOf := func(op operation) (command, string) {
		cmd := buildCommand(doc, "/api/v1", "/things/{name}", "patch", op)
		roots, err := tree([]command{cmd})
		if err != nil {
			t.Fatalf("tree: %v", err)
		}
		out, err := render(roots)
		if err != nil {
			t.Fatalf("render: %v", err)
		}
		return cmd, string(out)
	}

	for name, schema := range map[string]string{
		"additionalProperties": `{"type":"object","additionalProperties":{},"description":"a merge patch"}`,
		"bare object":          `{"type":"object"}`,
	} {
		cmd, src := renderOf(opFor(schema))
		if !cmd.FreeBody {
			t.Errorf("%s: a free-form object body was not marked FreeBody", name)
		}
		for _, want := range []string{
			`cmd.Flags().StringVar(&fBody, "body"`,
			`cmd.Flags().StringVar(&fBodyFile, "body-file"`,
			`freeFormBody(cmd, fBody, fBodyFile, true)`,
			`runAPICommand(cmd, "PATCH", path, body)`,
		} {
			if !strings.Contains(src, want) {
				t.Errorf("%s: generated source missing %q", name, want)
			}
		}
		if strings.Contains(src, `"PATCH", path, nil)`) {
			t.Errorf("%s: the leaf still passes a nil body", name)
		}
		if !strings.Contains(cmd.Example, `--body '{`) {
			t.Errorf("%s: the example does not show a --body document: %q", name, cmd.Example)
		}
	}

	declared := opFor(`{"$ref":"#/components/schemas/CreateBody"}`)
	cmd, src := renderOf(declared)
	if cmd.FreeBody || strings.Contains(src, `"body-file"`) {
		t.Errorf("a body with declared properties must keep per-property flags only:\n%s", src)
	}
}

// A repeatable query parameter (Huma writes its type as ["array","null"]) is a
// string-slice flag whose every value becomes its own query-string pair.
func TestBuildCommandRepeatableQueryParam(t *testing.T) {
	var ps paramSchema
	if err := json.Unmarshal([]byte(`{"type":["array","null"],"items":{"type":"string"}}`), &ps); err != nil {
		t.Fatalf("a nullable array schema must parse: %v", err)
	}
	op := operation{OperationID: "list-alarms", Parameters: []param{{Name: "severity", In: "query", Schema: ps}}}
	cmd := buildCommand(spec{}, "/api/v1", "/alarms", "get", op)
	if len(cmd.Query) != 1 || !cmd.Query[0].Array || cmd.Query[0].FlagFunc != "StringSliceVar" || cmd.Query[0].GoType != "[]string" {
		t.Fatalf("Query = %+v, want one repeatable []string flag", cmd.Query)
	}
	roots, err := tree([]command{cmd})
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	out, err := render(roots)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(string(out), `q.Add("severity", v)`) {
		t.Errorf("generated source does not add each value as its own pair:\n%s", out)
	}
}

// TestArgCommandWithChildNamesTheDoubleDashEscape is #1667: `node simulation
// <name>` has a child group `observation`, and cobra matches the subcommand
// first, so a node named `observation` is unreachable without `--`. The
// generated help says so.
func TestArgCommandWithChildNamesTheDoubleDashEscape(t *testing.T) {
	op := func(id string, args []string, words ...string) command {
		return command{Words: words, Args: args, OperationID: id, Method: "GET", APIPath: "/x"}
	}
	roots, err := tree([]command{
		op("get-node-simulation", []string{"name"}, "node", "simulation"),
		op("get-node-observation", []string{"name"}, "node", "simulation", "observation"),
		op("list-nodes", nil, "node", "list"),
	})
	if err != nil {
		t.Fatal(err)
	}
	var sim *node
	for _, k := range roots[0].Kids {
		if k.Name == "simulation" {
			sim = k
		}
	}
	for _, w := range []string{"observation", "put -- before it", "`node simulation -- observation`"} {
		if !strings.Contains(sim.Cmd.Long, w) {
			t.Errorf("long help %q lacks %q", sim.Cmd.Long, w)
		}
	}
	for _, k := range roots[0].Kids {
		if k.Name == "list" && k.Cmd.Long != "" {
			t.Errorf("a childless command gained help: %q", k.Cmd.Long)
		}
	}
}

// TestJSONFlagsSayTheyTakeJSON asserts that every body flag whose field is a list
// or an object says in its help that it takes JSON. Such a flag is one string
// parsed as JSON, so `--faults cable-pulled-ge2` is refused by the server, and the
// help is the only place an operator learns the shape (#3821). The check runs over
// the real API document, so a new list field cannot ship without it.
func TestJSONFlagsSayTheyTakeJSON(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	var doc spec
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	checked := 0
	for path, item := range doc.Paths {
		for method, op := range item {
			for _, f := range bodyFields(doc, op) {
				if !f.JSON || !f.Container {
					continue
				}
				checked++
				if !strings.Contains(f.Desc, "JSON") {
					t.Errorf("%s %s --%s does not say it takes JSON: %q", method, path, f.Flag, f.Desc)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no list or object flag found; the check is not looking at anything")
	}
}

// TestFlagHelpSaysJSON covers the wording: a list says "a JSON array", an object
// "a JSON object", an example follows when the field has one, and a doc that
// already names JSON is left alone.
func TestFlagHelpSaysJSON(t *testing.T) {
	ex := []json.RawMessage{json.RawMessage(`[ {"name": "lamp-near-end"} ]`)}
	cases := []struct {
		name, desc string
		typ        jsonType
		examples   []json.RawMessage
		want       string
	}{
		{"list", "The faults", jsonType{Name: "array", Nullable: true}, nil, "The faults (a JSON array)"},
		{"object", "The fields", jsonType{Name: "object"}, nil, "The fields (a JSON object)"},
		{"example", "The faults", jsonType{Name: "array"}, ex, `The faults (a JSON array, e.g. [{"name":"lamp-near-end"}])`},
		{"already", "A list as a JSON array", jsonType{Name: "array"}, ex, "A list as a JSON array"},
		{"scalar", "A name", jsonType{Name: "string"}, nil, "A name"},
		{"untyped", "Any shape", jsonType{}, nil, "Any shape"},
	}
	for _, tc := range cases {
		if got := flagHelp(tc.desc, tc.typ, tc.examples); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
