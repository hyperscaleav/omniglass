// Command cligen generates the cobra command tree for the CLI from the committed
// OpenAPI document (api/openapi.json), the second stage of the generation
// pipeline after the spec itself. It is run by `make gen`. Every API operation
// becomes a command: the resource and verb come from the AIP-style path and
// method (a `:verb` custom method maps to its own subcommand), path parameters
// become positional args, the request body becomes --flags, and the help and
// example come from the operation summary and description. The output,
// internal/cli/generated.go, is committed and reviewed like any code; the
// hand-written commands (bootstrap, server, migrate) live elsewhere and compose
// with the generated tree on the same root. The runtime the generated tree calls
// (the client and connection flags) is the hand-written api_hooks.go.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"log"
	"os"
	"sort"
	"strings"
	"text/template"
)

func main() {
	raw, err := os.ReadFile("api/openapi.json")
	if err != nil {
		log.Fatalf("cligen: read spec: %v", err)
	}
	var doc spec
	if err := json.Unmarshal(raw, &doc); err != nil {
		log.Fatalf("cligen: parse spec: %v", err)
	}

	base := "/api/v1"
	if len(doc.Servers) > 0 && doc.Servers[0].URL != "" {
		base = strings.TrimRight(doc.Servers[0].URL, "/")
	}

	cmds := buildCommands(doc, base)
	roots, err := tree(cmds)
	if err != nil {
		log.Fatalf("%v", err)
	}

	out, err := render(roots)
	if err != nil {
		log.Fatalf("cligen: render: %v", err)
	}
	formatted, err := format.Source(out)
	if err != nil {
		log.Fatalf("cligen: gofmt: %v\n%s", err, out)
	}
	const dst = "internal/cli/api_gen.go"
	if err := os.WriteFile(dst, formatted, 0o644); err != nil {
		log.Fatalf("cligen: write: %v", err)
	}
	log.Printf("wrote %s (%d commands)", dst, len(cmds))
}

// --- OpenAPI model (only the fields the generator needs) --------------------

type spec struct {
	Servers    []server            `json:"servers"`
	Paths      map[string]pathItem `json:"paths"`
	Components components          `json:"components"`
}

type server struct {
	URL string `json:"url"`
}

type pathItem map[string]operation

type operation struct {
	OperationID string       `json:"operationId"`
	Summary     string       `json:"summary"`
	Description string       `json:"description"`
	Parameters  []param      `json:"parameters"`
	RequestBody *requestBody `json:"requestBody"`
	// CLIExample is a worked command the Go operation declares in its
	// Extensions ("x-cli-example"), for a create whose generated line would
	// not run as written: a field the server needs but the schema does not
	// mark required, or a flag whose placeholder is not a real value (#3545).
	// It replaces the generated example line, verbatim.
	CLIExample string `json:"x-cli-example"`
}

type param struct {
	Name        string      `json:"name"`
	In          string      `json:"in"`
	Description string      `json:"description"`
	Required    bool        `json:"required"`
	Schema      paramSchema `json:"schema"`
}

type paramSchema struct {
	Type schemaType `json:"type"`
	// Examples carries a path parameter's `example:` tag (Huma writes it into
	// the parameter's schema), which the command's Example line shows in place
	// of a placeholder (#1133), so the CLI's help teaches a name, not <id>.
	Examples []any `json:"examples"`
}

// schemaType is a JSON Schema "type": a string, or a list of them when the
// schema is nullable (Huma writes ["array","null"] for a slice query parameter).
// It reads as the first type that is not "null".
type schemaType string

func (t *schemaType) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*t = schemaType(one)
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	for _, m := range many {
		if m != "null" {
			*t = schemaType(m)
			return nil
		}
	}
	return nil
}

type requestBody struct {
	Required bool `json:"required"`
	Content  map[string]struct {
		Schema bodySchema `json:"schema"`
	} `json:"content"`
}

// bodySchema is a request body's schema: a $ref to a component, or the schema
// inline (Huma inlines a body that is a bare map, which is how a free-form merge
// patch arrives).
type bodySchema struct {
	Ref        string              `json:"$ref"`
	Type       jsonType            `json:"type"`
	Properties map[string]property `json:"properties"`
	// Examples is a free-form body's worked document, from the Go field's
	// `example:` tag; the command's Example line shows the first one.
	Examples []json.RawMessage `json:"examples"`
}

type components struct {
	Schemas map[string]schema `json:"schemas"`
}

type schema struct {
	Type       jsonType            `json:"type"`
	Required   []string            `json:"required"`
	Properties map[string]property `json:"properties"`
}

type property struct {
	Description string            `json:"description"`
	Type        jsonType          `json:"type"`
	Examples    []json.RawMessage `json:"examples"`
}

// jsonType is an OpenAPI `type` that may be a single string ("string") or, for a
// nullable schema, an array (`["array", "null"]`). Name is the first non-null
// member, or "" for an absent/untyped `any` (a bare $ref included, since a $ref
// carries no type of its own).
//
// Nullable is kept rather than discarded because it decides the FLAG: a typed
// scalar flag has no way to send `null`, and `null` is the value that clears a
// field named in an update mask (ADR-0106).
type jsonType struct {
	Name     string
	Nullable bool
}

func (t *jsonType) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		t.Name = s
		return nil
	}
	var arr []string
	if json.Unmarshal(b, &arr) == nil {
		for _, x := range arr {
			if x == "null" {
				t.Nullable = true
				continue
			}
			if t.Name == "" {
				t.Name = x
			}
		}
	}
	return nil // an absent or unexpected shape resolves to the untyped ""
}

var httpMethods = []string{"get", "post", "put", "patch", "delete"}

// --- command model ----------------------------------------------------------

type command struct {
	Words       []string // command path, e.g. ["location", "get"] or ["healthz"]
	Method      string   // GET, POST, ...
	APIPath     string   // Go format template, e.g. /api/v1/locations/%s
	OperationID string   // OpenAPI operationId, named in a path-collision error
	Args        []string // positional arg names, in path order
	// ArgExamples parallels Args: the OpenAPI example for that path parameter,
	// or "" where it has none.
	ArgExamples []string
	// Slots are the Go expressions filling APIPath's %s slots, in order; a
	// catalog pair fills two from one positional (Pairs).
	Slots []string
	Pairs []catalogPair
	Body  []bodyField
	// FreeBody marks a request body that is an object with no declared
	// properties (a merge patch whose keys belong to the thing patched): it has no
	// per-property flags, so it takes the whole document as --body or --body-file
	// (#1333). BodyRequired is the spec's `required` for that body;
	// BodyExample is its first worked document, "" when the schema gives none.
	FreeBody     bool
	BodyRequired bool
	BodyExample  string
	Query        []queryField // OpenAPI query parameters, as optional flags
	Short        string
	Long         string
	Example      string
}

type bodyField struct {
	Name     string
	Flag     string // hyphenated flag name
	Var      string // generated Go variable name
	Desc     string
	Required bool
	GoType   string // Go flag variable type: string, int, float64, bool
	FlagFunc string // cobra flag setter: StringVar, IntVar, Float64Var, BoolVar
	Zero     string // Go source for the flag default: "", 0, false
	// JSON marks a field whose value has no scalar flag type of its own (an
	// object, an array, an untyped `any`, or a nullable scalar): its flag takes a
	// string, and the string is parsed as JSON (with a bare-string fallback)
	// before it enters the request body, so `--value 30` sends the number 30 and
	// `--fields '{"k":"v"}'` sends the object, not their quoted-string forms.
	JSON bool
	// Container marks a JSON field the schema says is a list or an object, so the
	// flag's help names the shape (see flagHelp).
	Container bool
}

// flagShape maps one body property's schema type to the cobra flag that carries
// it (#711). It is the whole of the decision, so it is one function.
//
// A scalar the shell can type takes that flag TYPE, because the type is a fact
// the schema already states and restating it as a string moves the refusal from
// the shell to the server's 422. That is the generate-first rule applied to the
// generator itself.
//
// Everything else keeps ONE string flag parsed as JSON, and that is a decision
// rather than a leftover:
//
//   - An object or an array has no shell-native flag type. The alternatives are a
//     repeated key=value pair (pflag's StringToString), which cannot express
//     nesting or an array member, or a flag per leaf, which would make the flag
//     NAMES depend on how deep a $ref happens to nest and rename them whenever it
//     changes. One JSON string is the shape the wire already has.
//   - `null` must stay sendable. A nullable object or array is cleared by naming
//     it in `update_mask` and sending null (ADR-0106), and a typed flag has no
//     null: `--name-rule null` is the only spelling of that clear. A nullable
//     NUMBER or BOOLEAN keeps the JSON spelling for that reason, though the spec
//     carries none today: the rule lives here rather than being rediscovered.
//   - An untyped `any` (a property with no `type`, which is how a $ref and a
//     free-shape value both arrive) has nothing to derive a flag type from, and
//     jsonOrString's bare-string fallback is what lets `--value HDMI1` stay
//     unquoted while `--value 30` sends the number.
//
// A nullable STRING is the one nullable case that stays a plain string flag: a
// string field on this API is cleared by the empty string rather than by null,
// and routing it through JSON would hand it the quoting hazard the string
// passthrough exists to avoid (a name that is literally `30`).
func flagShape(t jsonType) (goType, flagFunc, zero string, asJSON bool) {
	switch t.Name {
	case "string":
		return "string", "StringVar", `""`, false
	case "integer", "number", "boolean":
		if t.Nullable {
			break
		}
		if t.Name == "integer" {
			return "int", "IntVar", "0", false
		}
		if t.Name == "number" {
			return "float64", "Float64Var", "0", false
		}
		return "bool", "BoolVar", "false", false
	}
	return "string", "StringVar", `""`, true
}

// queryField is one OpenAPI query parameter surfaced as a cobra flag. The flag
// is optional by default: only a flag the operator actually sets is appended to
// the request query string, so an unset param keeps the server default.
type queryField struct {
	Name     string // OpenAPI param name (snake_case), the query-string key
	Flag     string // kebab-case flag name
	Var      string // generated Go variable name
	GoType   string // Go flag variable type: string, bool, int
	FlagFunc string // cobra flag setter: StringVar, BoolVar, IntVar
	Zero     string // Go source for the flag default: "", false, 0
	Desc     string
	Required bool
	Array    bool // a repeatable flag: each value is its own query-string pair
}

// nameOverride names an operation the route cannot. With the parent-qualified
// rule in commandWords, that is now only the **non-AIP** routes: the /auth family
// is a session surface rather than a resource collection, so deriving from its
// path gives `auth me session list` where an operator expects `session list`.
//
// This list used to hold fifty entries and every one of them was working around
// the old leaf-noun rule (its comments each said so: sessions, members, types,
// properties, all collapsing into one group). Those are gone, because the rule
// now does what they were doing by hand. An entry here should be rare and should
// say what is irregular about the ROUTE, never what collides.
var nameOverride = map[string]([]string){
	"get-healthz":             {"healthz"},
	"get-auth-me":             {"auth", "me"},
	"update-auth-me":          {"auth", "update-profile"},
	"change-auth-me-password": {"auth", "change-password"},
	"remove-auth-me-avatar":   {"auth", "remove-avatar"},
	"set-auth-me-avatar":      {"auth", "set-avatar"},
	"stop-impersonation":      {"auth", "stop-impersonation"},
	"get-auth-me-avatar":      {"auth", "avatar"},
	// The caller's agent policy is one document, read not listed.
	"get-auth-me-agent-policy": {"auth", "agent-policy"},
	"create-auth-me-token":     {"auth", "create-token"},
	// Guest sign-in (#3226) is POST /auth/guest, a verb on auth, not a
	// create of a guest collection.
	"guest-sign-in": {"auth", "guest"},
	// The self-service session surface: an operator manages their own sessions,
	// so these are `session <verb>` rather than four levels under /auth/me.
	"list-auth-me-sessions":       {"session", "list"},
	"revoke-auth-me-session":      {"session", "revoke"},
	"revoke-all-auth-me-sessions": {"session", "revoke-all"},
	// The webhook receiver's URL is one item route carrying three methods; the
	// verb the route derives for a POST on an item is `get`, so name the two the
	// CLI emits (HEAD is not generated).
	"verify-webhook":  {"webhook", "verify"},
	"receive-webhook": {"webhook", "receive"},
	// An outpost has one simulator: a singular read, not a list.
	"get-outpost-simulation": {"outpost", "simulation"},
	// A health read is one report, not a list. The generator calls a GET on a
	// last segment that is no parameter a list, which made the per-item reads
	// `health list <name>` and left the bulk read of every system as the bare
	// `system health`. A collection lists and an item gets (#2324).
	"list-system-health":    {"system", "health", "list"},
	"list-component-health": {"component", "health", "list"},
	"get-system-health":     {"system", "health", "get"},
	"get-location-health":   {"location", "health", "get"},
	"get-component-health":  {"component", "health", "get"},
	// The capacity view is one report of the deployment, not a list: read it
	// with `get`, size a deployment beside it.
	"get-platform-capacity": {"platform", "capacity", "get"},
	// A component has one impairment: read and set, not list and update.
	"get-component-impairment": {"component", "impairment", "get"},
	// An owner's At a glance (#3069) is one view read of the owner, so it sits
	// beside the owner's own commands rather than four words under view.
	"get-component-glance-view": {"component", "glance"},
	"get-system-glance-view":    {"system", "glance"},
	"set-component-impairment":  {"component", "impairment", "set"},
	// The meeting in a simulated component's room (#4301), beside what is broken.
	"get-component-simulation-meeting":    {"component", "meeting", "get"},
	"start-component-simulation-meeting":  {"component", "meeting", "start"},
	"update-component-simulation-meeting": {"component", "meeting", "set"},
	"end-component-simulation-meeting":    {"component", "meeting", "end"},
	// An owner has one placement binding (#3514): set it and delete it, not
	// update and delete a list.
	"set-component-outpost-binding":    {"component", "outpost-binding", "set"},
	"delete-component-outpost-binding": {"component", "outpost-binding", "delete"},
	"set-location-outpost-binding":     {"location", "outpost-binding", "set"},
	"delete-location-outpost-binding":  {"location", "outpost-binding", "delete"},
	"set-platform-outpost-binding":     {"platform", "outpost-binding", "set"},
	"delete-platform-outpost-binding":  {"platform", "outpost-binding", "delete"},
	// An owner has one schedule assignment (#4172): set it and delete it
	// (the platform's is set and read, never removed), not update and delete a
	// list.
	"set-location-service-hours":    {"location", "service-hours", "set"},
	"delete-location-service-hours": {"location", "service-hours", "delete"},
	"set-system-service-hours":      {"system", "service-hours", "set"},
	"delete-system-service-hours":   {"system", "service-hours", "delete"},
	"set-platform-service-hours":    {"platform", "service-hours", "set"},
	"get-platform-service-hours":    {"platform", "service-hours", "get"},
	// The simulated fleet: one group for the fleet, its catalog and adding a
	// device; a component's own simulation beside its impairment.
	"get-simulation":                    {"simulation", "get"},
	"list-simulation-profiles":          {"simulation", "profiles"},
	"add-outpost-simulation-component":  {"simulation", "add-component"},
	"plan-outpost-simulation-component": {"simulation", "plan-component"},
	"plan-simulation-system":            {"simulation", "plan-system"},
	"add-outpost-simulation-system":     {"simulation", "add-system"},
	"get-component-simulation":          {"component", "simulation", "get"},
	"fire-component-simulation":         {"component", "simulation", "fire"},
	// A contract line has a PUT that writes all of it and a PATCH that changes
	// part of it (#4208): the PUT keeps `update`, the PATCH is `patch`.
	"patch-standard-property":      {"standard", "property", "patch"},
	"patch-standard-metric":        {"standard", "metric", "patch"},
	"patch-location-type-property": {"location-type", "property", "patch"},
	"patch-location-type-metric":   {"location-type", "metric", "patch"},
	"patch-product-property":       {"product", "property", "patch"},
	"patch-product-metric":         {"product", "metric", "patch"},
	"login":                        {"auth", "login"},
	"logout":                       {"auth", "logout"},
}

func buildCommands(doc spec, base string) []command {
	var cmds []command
	paths := make([]string, 0, len(doc.Paths))
	for p := range doc.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	for _, p := range paths {
		item := doc.Paths[p]
		for _, method := range httpMethods {
			op, ok := item[method]
			if !ok {
				continue
			}
			cmds = append(cmds, buildCommand(doc, base, p, method, op))
		}
	}
	return cmds
}

func buildCommand(doc spec, base, path, method string, op operation) command {
	words := commandWords(path, method, op.OperationID)

	// Path params become positional args and %s slots, in path order. A custom
	// method fuses the param and the verb in one segment ({id}:archive); the param
	// still binds as a positional arg and the ":verb" suffix stays literal.
	//
	// A catalog key's {namespace}/{key} pair (ADR-0318) is one positional,
	// written ns/key or as a bare name the search path resolves
	// (catalogAddress), filling both slots.
	apiPath := base
	var args, argExamples, slots []string
	var pairs []catalogPair
	segs := splitPath(path)
	for i := 0; i < len(segs); i++ {
		seg := segs[i]
		name, suffix, ok := pathParamSeg(seg)
		if !ok {
			apiPath += "/" + seg
			continue
		}
		if collection := catalogCollection(segs, i); collection != "" {
			key, keySuffix, _ := pathParamSeg(segs[i+1])
			n := len(args)
			apiPath += "/%s/%s" + keySuffix
			pairs = append(pairs, catalogPair{Arg: n, Collection: collection})
			slots = append(slots, fmt.Sprintf("ns%d", n), fmt.Sprintf("key%d", n))
			args = append(args, key)
			argExamples = append(argExamples, pathParamExample(op, key))
			i++
			continue
		}
		apiPath += "/%s" + suffix
		slots = append(slots, fmt.Sprintf("pathSegment(args[%d])", len(args)))
		args = append(args, name)
		argExamples = append(argExamples, pathParamExample(op, name))
	}

	c := command{
		Words:       words,
		Method:      strings.ToUpper(method),
		APIPath:     apiPath,
		OperationID: op.OperationID,
		Args:        args,
		ArgExamples: argExamples,
		Slots:       slots,
		Pairs:       pairs,
		Short:       op.Summary,
		Long:        withArgHelp(op.Description, op, args),
	}
	c.Body = bodyFields(doc, op)
	c.Query = queryFields(op)
	if free, required, ex := freeFormSchema(doc, op); free {
		c.FreeBody, c.BodyRequired, c.BodyExample = true, required, ex
		c.Long = withBodyHelp(c.Long)
	}
	c.Example = example(words, args, argExamples, c.Body)
	if op.CLIExample != "" {
		c.Example = "  " + op.CLIExample
	}
	if c.FreeBody {
		c.Example += bodyExample(c.BodyExample)
	}
	return c
}

// repeatedNameHelp is the line a tree-entity argument's help carries: a name is
// not unique, so a repeated one is refused and the operator is told how to say
// which row they mean (#1134).
const repeatedNameHelp = "a name more than one row you can see answers to is refused with a 409 listing each match; pass its uuid or its dotted address instead"

// withArgHelp appends an Arguments section to a command's long help: each path
// argument that the API addresses by a dotted address (its OpenAPI description
// says so) is documented with that description and the repeated-name rule. An
// argument that is a single global token, or a uuid alone, has no such rule and
// gets no line.
func withArgHelp(long string, op operation, args []string) string {
	var lines []string
	for _, a := range args {
		for _, p := range op.Parameters {
			if p.In == "path" && p.Name == a && strings.Contains(p.Description, "dotted address") {
				lines = append(lines, fmt.Sprintf("  <%s>  %s; %s.", a, strings.TrimSuffix(p.Description, "."), repeatedNameHelp))
				break
			}
		}
	}
	if len(lines) == 0 {
		return long
	}
	help := "Arguments:\n" + strings.Join(lines, "\n")
	if long == "" {
		return help
	}
	return long + "\n\n" + help
}

// pathParamExample is the first example the operation's path parameter carries,
// as a string, or "" when it carries none.
func pathParamExample(op operation, name string) string {
	for _, p := range op.Parameters {
		if p.In != "path" || p.Name != name || len(p.Schema.Examples) == 0 {
			continue
		}
		if s, ok := p.Schema.Examples[0].(string); ok {
			return s
		}
		return fmt.Sprint(p.Schema.Examples[0])
	}
	return ""
}

// queryFields maps an operation's OpenAPI query parameters (in: query) to
// optional cobra flags, in spec order. The OpenAPI type selects the flag setter
// (string -> StringVar, boolean -> BoolVar, integer -> IntVar); any other type
// falls back to a string flag. Path and other parameter locations are ignored.
func queryFields(op operation) []queryField {
	var out []queryField
	for _, p := range op.Parameters {
		if p.In != "query" {
			continue
		}
		goType, flagFunc, zero := "string", "StringVar", `""`
		array := false
		switch p.Schema.Type {
		case "array":
			goType, flagFunc, zero, array = "[]string", "StringSliceVar", "nil", true
		case "boolean":
			goType, flagFunc, zero = "bool", "BoolVar", "false"
		case "integer":
			goType, flagFunc, zero = "int", "IntVar", "0"
		}
		out = append(out, queryField{
			Name:     p.Name,
			Flag:     strings.ReplaceAll(p.Name, "_", "-"),
			Var:      "q" + goIdent(p.Name),
			GoType:   goType,
			FlagFunc: flagFunc,
			Zero:     zero,
			Desc:     p.Description,
			Required: p.Required,
			Array:    array,
		})
	}
	return out
}

// commandWords derives the cobra command path from the route, and it is the
// whole naming rule: **every collection segment contributes a level**, so a
// subresource is always addressed under the resource that owns it
// (`/components/{name}/properties` is `component property list`), and the verb
// is last.
//
// This replaces a rule that used only the collection nearest the leaf. That rule
// could not distinguish two parents ending in the same noun, so
// `/users/{id}/grants` and `/user-groups/{id}/grants` both became
// `grant create` and one silently shadowed the other. Across the 195 operations
// it produced 24 collisions (`property list` seven ways), each of which had to
// be found by a person typing it and then patched by hand in nameOverride. The
// overrides were the rule, written out fifty times.
//
// Qualifying by the parent produces no collisions, and it does so structurally:
// a command's name depends only on its own route, never on which other routes
// happen to exist, so adding a route can never rename an existing command.
func commandWords(path, method, opID string) []string {
	if w, ok := nameOverride[opID]; ok {
		return w
	}
	segs := splitPath(path)
	last := segs[len(segs)-1]

	// A custom method's verb is explicit; otherwise the HTTP method plus whether
	// the route addresses an item or a collection decides it.
	verb := ""
	if i := strings.Index(last, ":"); i >= 0 {
		verb = last[i+1:]
		segs[len(segs)-1] = last[:i]
		last = segs[len(segs)-1]
	}
	if verb == "" {
		if _, isItem := pathParam(last); isItem {
			switch method {
			case "patch", "put":
				verb = "update"
			case "delete":
				verb = "delete"
			default:
				verb = "get"
			}
		} else if method == "post" {
			verb = "create"
		} else {
			verb = "list"
		}
	}

	// The nouns are the collection segments: an {id} addresses an instance of the
	// collection before it and adds no level. A custom method on a collection
	// (`/sessions:revokeAll`) leaves that collection as the final noun.
	var nouns []string
	for _, sg := range segs {
		if _, isParam := pathParam(sg); isParam {
			continue
		}
		nouns = append(nouns, singular(sg))
	}
	return append(nouns, verb)
}

// isContainer reports whether a schema type is a list or an object.
func isContainer(t jsonType) bool { return t.Name == "array" || t.Name == "object" }

// flagHelp is a body flag's help. A list or an object has one string flag that is
// parsed as JSON, so a bare word such as `--faults cable-pulled-ge2` is refused by
// the server; the help says so, once, after the field's own doc (#3821). A doc that
// already names JSON is left alone. When the Go field declares an `example:`, the
// help shows it, compact, so the shape is in front of the operator.
func flagHelp(desc string, t jsonType, examples []json.RawMessage) string {
	if !isContainer(t) || strings.Contains(desc, "JSON") {
		return desc
	}
	shape := "a JSON array"
	if t.Name == "object" {
		shape = "a JSON object"
	}
	if len(examples) > 0 {
		var compact bytes.Buffer
		if json.Compact(&compact, examples[0]) == nil {
			return desc + " (" + shape + ", e.g. " + compact.String() + ")"
		}
	}
	return desc + " (" + shape + ")"
}

func bodyFields(doc spec, op operation) []bodyField {
	if op.RequestBody == nil {
		return nil
	}
	ct, ok := op.RequestBody.Content["application/json"]
	if !ok {
		return nil
	}
	name := strings.TrimPrefix(ct.Schema.Ref, "#/components/schemas/")
	sc, ok := doc.Components.Schemas[name]
	if !ok {
		return nil
	}
	required := map[string]bool{}
	for _, r := range sc.Required {
		required[r] = true
	}
	var props []string
	for k := range sc.Properties {
		if k == "$schema" { // Huma's meta property, not an operator field
			continue
		}
		props = append(props, k)
	}
	sort.Strings(props)

	var fields []bodyField
	for _, k := range props {
		goType, flagFunc, zero, asJSON := flagShape(sc.Properties[k].Type)
		fields = append(fields, bodyField{
			Name:      k,
			Flag:      strings.ReplaceAll(k, "_", "-"),
			Var:       "f" + goIdent(k),
			Desc:      flagHelp(sc.Properties[k].Description, sc.Properties[k].Type, sc.Properties[k].Examples),
			Required:  required[k],
			GoType:    goType,
			FlagFunc:  flagFunc,
			Zero:      zero,
			JSON:      asJSON,
			Container: asJSON && isContainer(sc.Properties[k].Type),
		})
	}
	return fields
}

// freeFormSchema reports whether an operation's JSON request body is an object
// that declares no properties: a free-form document (`additionalProperties`, a
// bare `type: object`, or a $ref to one) that bodyFields can make no flags from
// (#1333). It returns the spec's `required` for the body and its first worked
// example document, so the one rule serves any future free-form body, not the
// settings patch alone.
func freeFormSchema(doc spec, op operation) (free, required bool, example string) {
	if op.RequestBody == nil {
		return false, false, ""
	}
	ct, ok := op.RequestBody.Content["application/json"]
	if !ok {
		return false, false, ""
	}
	sc := ct.Schema
	if sc.Ref != "" {
		c, ok := doc.Components.Schemas[strings.TrimPrefix(sc.Ref, "#/components/schemas/")]
		if !ok {
			return false, false, ""
		}
		sc = bodySchema{Type: c.Type, Properties: c.Properties}
	}
	if sc.Type.Name != "object" || hasOperatorProperty(sc.Properties) {
		return false, false, ""
	}
	if len(sc.Examples) > 0 {
		var compact bytes.Buffer
		if json.Compact(&compact, sc.Examples[0]) == nil {
			example = compact.String()
		}
	}
	return true, op.RequestBody.Required, example
}

// hasOperatorProperty reports whether a schema declares any property an
// operator would set, Huma's `$schema` meta property aside (as bodyFields does).
func hasOperatorProperty(props map[string]property) bool {
	for k := range props {
		if k != "$schema" {
			return true
		}
	}
	return false
}

// withBodyHelp appends the --body contract to a free-form body command's long
// help, the one place the flags the generator invented are explained.
func withBodyHelp(long string) string {
	return strings.TrimSpace(long) + "\n\nThe request body is a JSON object: pass it inline with --body, or from a file (or - for stdin) with --body-file. A malformed document is refused before any request is made."
}

// bodyExample is the " --body '<doc>'" tail of a free-form body's Example line;
// a schema with no worked document shows an empty object.
func bodyExample(doc string) string {
	if doc == "" {
		doc = "{}"
	}
	return " --body " + shellWord(doc)
}

func example(words, args, argExamples []string, body []bodyField) string {
	parts := append([]string{"omniglass"}, words...)
	for i, a := range args {
		if i < len(argExamples) && argExamples[i] != "" {
			parts = append(parts, shellWord(argExamples[i]))
			continue
		}
		parts = append(parts, "<"+a+">")
	}
	for _, f := range body {
		if f.Required {
			parts = append(parts, "--"+f.Flag+" "+placeholder(f))
		}
	}
	return "  " + strings.Join(parts, " ")
}

// shellWord renders a value as one shell word that runs as printed: bare when
// it holds nothing a POSIX shell would expand or split, otherwise single-quoted
// (a single quote inside closing, escaping and reopening the quote). A dotted
// address carries a $comp accessor, which an unquoted shell would expand away.
func shellWord(v string) string {
	if v != "" && strings.IndexFunc(v, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@%+=,", r))
	}) < 0 {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// placeholder is what a required flag shows in the rendered example. A string
// flag keeps the field name, which reads as the value an operator would type
// there; every other flag names what it TAKES, because `--position position` is a
// line that looks runnable and is not, and with a typed flag it is now refused by
// the parser rather than by the server.
func placeholder(f bodyField) string {
	if f.JSON {
		return "<json>"
	}
	if f.GoType == "string" {
		return f.Name
	}
	return "<" + f.GoType + ">"
}

// --- grouping ---------------------------------------------------------------

// node is one level of the command tree. A node may carry a command of its own,
// have children, or both (`type location list` makes `type` a pure group and
// `location` a group under it). Cmd is nil for a pure group.
type node struct {
	Name string
	Cmd  *command
	Kids []*node
}

// HasCmd and HasKids keep the template free of nil checks.
func (n *node) HasCmd() bool  { return n.Cmd != nil }
func (n *node) HasKids() bool { return len(n.Kids) > 0 }

// Use is the cobra Use string for this node: its own name plus any positional
// placeholders when it carries a command.
func (n *node) Use() string {
	use := n.Name
	if n.Cmd != nil {
		for _, a := range n.Cmd.Args {
			use += " <" + a + ">"
		}
	}
	return use
}

// tree builds the command forest from each command's full Words path. It is
// N-level on purpose: the previous version bucketed by Words[0] and used only
// the LAST word as the leaf name, so a three-word path like
// `component property list` rendered as `component list` and silently collided
// with the real one. Any depth the route implies is a real level here.
//
// Two operations that derive one command path cannot both be emitted, and
// keeping one would silently drop the other from the CLI and its reference. tree
// refuses it with an error naming both operations and the path, so `make gen`
// fails at the cause. (Repro: register POST /x/{name}:test and POST /x:test;
// both derive `x test` and the reference lists one.) A path that is both a
// command and a group (`component property` beside `component property list`)
// is not a collision: cobra runs the command and lists the children.
func tree(cmds []command) ([]*node, error) {
	var roots []*node
	find := func(kids *[]*node, name string) *node {
		for _, k := range *kids {
			if k.Name == name {
				return k
			}
		}
		n := &node{Name: name}
		*kids = append(*kids, n)
		return n
	}
	for i := range cmds {
		c := cmds[i]
		cur := find(&roots, c.Words[0])
		for _, w := range c.Words[1:] {
			cur = find(&cur.Kids, w)
		}
		if cur.Cmd != nil {
			return nil, collision(&c, cur.Cmd, c.Words)
		}
		cur.Cmd = &c
	}
	var sortRec func(ns []*node)
	sortRec = func(ns []*node) {
		sort.Slice(ns, func(i, j int) bool { return ns[i].Name < ns[j].Name })
		for _, n := range ns {
			n.noteShadowedArg()
			sortRec(n.Kids)
		}
	}
	sortRec(roots)
	return roots, nil
}

// noteShadowedArg documents the one way to reach a command's path argument when
// a child's word equals it. A command with a path argument and children shares
// one position between the argument and the children's words, and cobra matches
// a subcommand name first, so `simulation observation` runs the child group, not
// the read of a node named `observation` (#1667). The `--` separator ends
// subcommand matching, so `simulation -- observation` reaches the argument.
func (n *node) noteShadowedArg() {
	if n.Cmd == nil || len(n.Cmd.Args) == 0 || len(n.Kids) == 0 {
		return
	}
	words := make([]string, len(n.Kids))
	for i, k := range n.Kids {
		words[i] = k.Name
	}
	sort.Strings(words)
	note := fmt.Sprintf("A value equal to a subcommand name (%s) runs that subcommand; put -- before it to pass it as <%s>, e.g. `%s -- %s`.",
		strings.Join(words, ", "), n.Cmd.Args[0], strings.Join(n.Cmd.Words, " "), words[0])
	if n.Cmd.Long == "" {
		n.Cmd.Long = note
	} else {
		n.Cmd.Long += "\n\n" + note
	}
}

// collision is the error for two operations that derive one command path: each
// is named by operationId, method and path, then the command path they share.
func collision(a, b *command, path []string) error {
	return fmt.Errorf("cligen: %s and %s both derive %q", b.describe(), a.describe(), strings.Join(path, " "))
}

func (c *command) describe() string {
	return fmt.Sprintf("%s %s (%s)", c.Method, c.APIPath, c.OperationID)
}

// --- path helpers -----------------------------------------------------------

func splitPath(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func pathParam(seg string) (string, bool) {
	if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
		return seg[1 : len(seg)-1], true
	}
	return "", false
}

// pathParamSeg recognizes a path-parameter segment, including a custom-method
// segment where the param and the verb are fused ({id}:archive). It returns the
// param name and any trailing literal (":archive", or "" for a plain {id}). A
// non-param segment (a collection, or a collection:verb) returns ok == false.
func pathParamSeg(seg string) (name, suffix string, ok bool) {
	if !strings.HasPrefix(seg, "{") {
		return "", "", false
	}
	end := strings.Index(seg, "}")
	if end < 0 {
		return "", "", false
	}
	return seg[1:end], seg[end+1:], true
}

// notPlural are nouns the -s rule would mangle: they end in s without being
// plural. `status` became `statu`, which shipped as a real command. The list is
// the whole irregular set in use; a noun that needs more than this belongs in
// nameOverride.
var notPlural = map[string]bool{
	"status": true, "healthz": true, "me": true, "dns": true, "https": true,
}

// singular depluralizes an AIP collection noun (locations, properties). It is
// deliberately small: the route vocabulary is ours, so the irregulars are a
// known set rather than an open English problem.
func singular(s string) string {
	if notPlural[s] {
		return s
	}
	if strings.HasSuffix(s, "ies") && len(s) > 3 {
		return s[:len(s)-3] + "y" // properties -> property
	}
	if strings.HasSuffix(s, "s") && len(s) > 1 {
		return s[:len(s)-1]
	}
	return s
}

// goIdent turns a snake_case field into an exported-ish camel suffix for a Go
// variable name (label -> Label).
func goIdent(s string) string {
	parts := strings.Split(s, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, "")
}

// leafUse is the cobra Use string for a child command: the verb plus <arg>
// placeholders.
func (c command) LeafUse() string {
	use := c.Words[len(c.Words)-1]
	for _, a := range c.Args {
		use += " <" + a + ">"
	}
	return use
}

// StandaloneUse is the cobra Use for a parentless command (its single word plus
// any args).
func (c command) StandaloneUse() string { return c.LeafUse() }

// --- rendering --------------------------------------------------------------

func render(roots []*node) ([]byte, error) {
	var b strings.Builder
	if err := tmpl.Execute(&b, roots); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

var tmpl = template.Must(template.New("gen").Funcs(template.FuncMap{
	"quote": func(s string) string { return fmt.Sprintf("%q", s) },
}).Parse(`// Code generated by cmd/cligen from api/openapi.json. DO NOT EDIT.

package cli

import (
	"fmt"
	"net/url"

	"github.com/spf13/cobra"
)

// generatedCommands returns the API-backed command tree built from the OpenAPI.
// clientFor resolves the server and token from the invoking command at run time.
func generatedCommands() []*cobra.Command {
	var roots []*cobra.Command
{{range $n := .}}
	roots = append(roots, {{template "node" $n}})
{{- end}}
	return roots
}

{{define "node"}}
	{{- if .HasCmd}}func() *cobra.Command {
		cmd := {{template "leaf" .Cmd}}
		{{- range $k := .Kids}}
		cmd.AddCommand({{template "node" $k}})
		{{- end}}
		return cmd
	}(){{else}}func() *cobra.Command {
		parent := &cobra.Command{
			Use:   {{quote .Name}},
			Short: {{quote (printf "Commands for the %s resource" .Name)}},
		}
		{{- range $k := .Kids}}
		parent.AddCommand({{template "node" $k}})
		{{- end}}
		return parent
	}(){{end}}
{{- end}}

{{define "leaf"}}func() *cobra.Command {
		{{- range $f := .Body}}
		var {{$f.Var}} {{$f.GoType}}
		{{- end}}
		{{- range $q := .Query}}
		var {{$q.Var}} {{$q.GoType}}
		{{- end}}
		{{- if .FreeBody}}
		var fBody, fBodyFile string
		{{- end}}
		cmd := &cobra.Command{
			Use:     {{quote .LeafUse}},
			Short:   {{quote .Short}},
			Long:    {{quote .Long}},
			Example: {{quote .Example}},
			Args:    pathArgs({{len .Args}}),
			RunE: func(cmd *cobra.Command, args []string) error {
				{{- range $p := .Pairs}}
				ns{{$p.Arg}}, key{{$p.Arg}}, err := catalogAddress(cmd, {{quote $p.Collection}}, args[{{$p.Arg}}])
				if err != nil {
					return err
				}
				{{- end}}
				path := fmt.Sprintf({{quote .APIPath}}{{range $e := .Slots}}, {{$e}}{{end}})
				{{- if .Query}}
				q := url.Values{}
				{{- range $qp := .Query}}
				if cmd.Flags().Changed({{quote $qp.Flag}}) {
					{{- if $qp.Array}}
					for _, v := range {{$qp.Var}} {
						q.Add({{quote $qp.Name}}, v)
					}
					{{- else}}
					q.Set({{quote $qp.Name}}, fmt.Sprintf("%v", {{$qp.Var}}))
					{{- end}}
				}
				{{- end}}
				if enc := q.Encode(); enc != "" {
					path += "?" + enc
				}
				{{- end}}
				{{- if .FreeBody}}
				body, err := freeFormBody(cmd, fBody, fBodyFile, {{.BodyRequired}})
				if err != nil {
					return err
				}
				return runAPICommand(cmd, {{quote .Method}}, path, body)
				{{- else if .Body}}
				body := map[string]any{}
				{{- range $f := .Body}}
				if cmd.Flags().Changed({{quote $f.Flag}}) {
					body[{{quote $f.Name}}] = {{if $f.JSON}}jsonOrString({{$f.Var}}){{else}}{{$f.Var}}{{end}}
				}
				{{- end}}
				return runAPICommand(cmd, {{quote .Method}}, path, body)
				{{- else}}
				return runAPICommand(cmd, {{quote .Method}}, path, nil)
				{{- end}}
			},
		}
		{{- range $f := .Body}}
		cmd.Flags().{{$f.FlagFunc}}(&{{$f.Var}}, {{quote $f.Flag}}, {{$f.Zero}}, {{quote $f.Desc}})
		{{- if $f.Required}}
		_ = cmd.MarkFlagRequired({{quote $f.Flag}})
		{{- end}}
		{{- end}}
		{{- if .FreeBody}}
		cmd.Flags().StringVar(&fBody, "body", "", "the request body as a JSON object")
		cmd.Flags().StringVar(&fBodyFile, "body-file", "", "read the request body, a JSON object, from this file (- for stdin)")
		{{- end}}
		{{- range $qp := .Query}}
		cmd.Flags().{{$qp.FlagFunc}}(&{{$qp.Var}}, {{quote $qp.Flag}}, {{$qp.Zero}}, {{quote $qp.Desc}})
		{{- if $qp.Required}}
		_ = cmd.MarkFlagRequired({{quote $qp.Flag}})
		{{- end}}
		{{- end}}
		return cmd
	}(){{end}}
`))

// catalogPair is one positional a catalog key's {namespace}/{key} path pair
// reads from: the argument's index and the catalog's collection, where a bare
// name is looked up.
type catalogPair struct {
	Arg        int
	Collection string
}

// catalogChildCollections is the catalog a child collection's key reads in
// (a product's metrics are metric types).
var catalogChildCollections = map[string]string{"metrics": "metric-types", "properties": "property-types"}

// catalogCollection is the collection a {namespace} parameter at segs[i]
// addresses a key of, followed by the key's parameter: the segment before it,
// or the catalog a child collection reads in. "" when segs[i] is no catalog
// namespace (ADR-0318).
func catalogCollection(segs []string, i int) string {
	name, _, ok := pathParamSeg(segs[i])
	if !ok || i == 0 || i+1 >= len(segs) || (name != "namespace" && !strings.HasSuffix(name, "_namespace")) {
		return ""
	}
	if _, _, ok := pathParamSeg(segs[i+1]); !ok {
		return ""
	}
	if c, ok := catalogChildCollections[segs[i-1]]; ok {
		return c
	}
	return segs[i-1]
}
