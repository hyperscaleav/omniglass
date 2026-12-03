package api

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// removalOp is one operation as the removal rules read it from the spec: its
// method and path, the x-removal kind it declares (empty when none), whether it
// is deprecated (and what replaces it), and the names of its query parameters.
type removalOp struct {
	method, path, opID string
	kind               removalKind
	deprecated         bool
	replacedBy         string
	query              []string
}

// permanentSynonyms are the custom verbs that would remove permanently under
// another name, matched case-insensitively. :purge is the one permanent removal
// (ADR-2916); a synonym is refused outright, declared or not, so nobody coins
// one, and so is any other verb spelled purge-something (a :purgeAll).
var permanentSynonyms = map[string]bool{
	"delete": true, "harddelete": true, "forcedelete": true, "permanentdelete": true,
	"deletepermanently": true, "hard-delete": true, "destroy": true, "erase": true,
	"wipe": true, "expunge": true, "obliterate": true,
}

// removalSynonyms are the custom verbs that would do the standard DELETE's job
// (a soft or hard removal) under another name, matched case-insensitively: the
// :end of #2910, an :archive, a :remove. They are refused on every operation
// that is not a deprecated alias naming its replacement (the released
// POST /users/{id}:archive). A verb that removes a part, not the resource
// (:removeTag, :removeAvatar), or ends something that is not a resource (a
// session's :revoke, an identity's :unlink), is a different word and passes.
var removalSynonyms = map[string]bool{
	"archive": true, "end": true, "remove": true, "retire": true, "trash": true,
	"discard": true, "softdelete": true, "soft-delete": true,
}

// forceParams are the query flags that would turn a DELETE into a permanent
// removal (a DELETE ?force=true beside a soft DELETE): refused on any DELETE.
var forceParams = map[string]bool{"force": true, "hard": true, "permanent": true, "purge": true}

// customVerb is the :verb suffix of a path's last segment, or "" for a standard
// method's path (/users/{id}:purge is "purge", /users/{id} is "").
func customVerb(path string) string {
	last := path[strings.LastIndex(path, "/")+1:]
	if i := strings.LastIndex(last, ":"); i >= 0 {
		return last[i+1:]
	}
	return ""
}

// resourcePath is the path with its :verb suffix cut, the resource the custom
// method acts on (/users/{id}:purge is /users/{id}).
func resourcePath(path string) string {
	if v := customVerb(path); v != "" {
		return strings.TrimSuffix(path, ":"+v)
	}
	return path
}

// removalViolations applies the removal vocabulary (ADR-2916) to a spec's
// operations and returns one line per broken rule, sorted:
//
//  1. purge is the custom method :purge and nothing else removes permanently:
//     an operation declaring purge is POST .../{x}:purge, a :purge route declares
//     purge, no custom verb is a permanent-removal synonym, and no DELETE takes a
//     force-style query flag;
//  2. :purge (and :undelete, its inverse) exists only on a resource whose DELETE
//     is declared soft, and a bare :restore (undelete or fork undo?) is refused
//     unless it is a deprecated alias;
//  3. a soft or hard removal is only ever the standard DELETE, never a custom
//     verb, declared (a :remove stamped hard) or not (an :end, an :archive that
//     is no deprecated alias naming its replacement);
//  4. every DELETE declares soft or hard.
func removalViolations(ops []removalOp) []string {
	deletes := map[string]removalKind{} // resource path -> its DELETE's kind
	for _, op := range ops {
		if op.method == "DELETE" {
			deletes[op.path] = op.kind
		}
	}
	var out []string
	add := func(op removalOp, msg string) {
		out = append(out, op.method+" "+op.path+": "+msg)
	}
	for _, op := range ops {
		verb := customVerb(op.path)
		lverb := strings.ToLower(verb)
		switch op.kind {
		case "", removalSoft, removalHard, removalPurge:
		default:
			add(op, "declares an unknown removal kind "+string(op.kind)+" (soft, hard or purge)")
			continue
		}
		// Rule 4: every DELETE says which kind of removal it is.
		if op.method == "DELETE" && op.kind != removalSoft && op.kind != removalHard {
			add(op, "a DELETE must declare its removal soft or hard (rule 4)")
		}
		// Rule 1: :purge is the one permanent removal.
		if op.kind == removalPurge && (op.method != "POST" || lverb != "purge") {
			add(op, "only the custom method POST .../{x}:purge may declare purge (rule 1)")
		}
		if lverb == "purge" && op.kind != removalPurge {
			add(op, ":purge must declare its removal purge (rule 1)")
		}
		if permanentSynonyms[lverb] || (lverb != "purge" && strings.HasPrefix(lverb, "purge")) {
			add(op, ":"+verb+" is a synonym for a permanent removal; the verb is :purge (rule 1)")
		}
		if op.method == "DELETE" {
			for _, q := range op.query {
				if forceParams[q] {
					add(op, "a DELETE ?"+q+" flag removes permanently under another name; the verb is :purge (rule 1)")
				}
			}
		}
		// Rule 2: :purge and :undelete need a soft DELETE to stand beside.
		if lverb == "purge" || lverb == "undelete" {
			if k, ok := deletes[resourcePath(op.path)]; !ok || k != removalSoft {
				add(op, ":"+verb+" is allowed only on a resource whose DELETE is declared soft (rule 2)")
			}
		}
		// Rule 2's other half: bringing something back is :undelete (a deleted
		// resource) or :restoreDefaults (a discarded fork), never a bare
		// :restore that could mean either; the released ones are aliases.
		if lverb == "restore" && op.replacedBy == "" {
			add(op, ":restore is ambiguous; the verb is :undelete (a soft-deleted resource) or :restoreDefaults (a fork) (rule 2)")
		}
		// Rule 3: soft and hard removals are the standard DELETE, declared or not.
		if removalSynonyms[lverb] && op.replacedBy == "" {
			add(op, ":"+verb+" is a synonym for a removal; the verb is the standard DELETE (rule 3)")
		}
		if (op.kind == removalSoft || op.kind == removalHard) && (op.method != "DELETE" || verb != "") {
			add(op, "a "+string(op.kind)+" removal is the standard DELETE, never a custom verb (rule 3)")
		}
	}
	sort.Strings(out)
	return out
}

// specRemovalOps reads every operation of the generated spec in the shape the
// rules take.
func specRemovalOps(t *testing.T, raw []byte) []removalOp {
	t.Helper()
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	var ops []removalOp
	for path, methods := range spec.Paths {
		for method, rawOp := range methods {
			if method == "parameters" {
				continue
			}
			var op struct {
				OperationID string `json:"operationId"`
				Removal     string `json:"x-removal"`
				Deprecated  bool   `json:"deprecated"`
				ReplacedBy  string `json:"x-replaced-by"`
				Parameters  []struct {
					Name string `json:"name"`
					In   string `json:"in"`
				} `json:"parameters"`
			}
			if err := json.Unmarshal(rawOp, &op); err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			r := removalOp{method: strings.ToUpper(method), path: path, opID: op.OperationID, kind: removalKind(op.Removal), deprecated: op.Deprecated, replacedBy: op.ReplacedBy}
			for _, p := range op.Parameters {
				if p.In == "query" {
					r.query = append(r.query, p.Name)
				}
			}
			ops = append(ops, r)
		}
	}
	return ops
}

func liveSpec(t *testing.T) []byte {
	t.Helper()
	raw, err := OpenAPIJSON(storage.UnimplementedGateway{})
	if err != nil {
		t.Fatalf("generate spec: %v", err)
	}
	return raw
}

// TestEveryRemovalFollowsTheVocabulary is the guard over the live surface: every
// operation the API registers obeys the four removal rules, so a DELETE that
// declares no kind, a second permanent-removal verb, or a :purge beside a hard
// DELETE fails here at the registration that broke it.
func TestEveryRemovalFollowsTheVocabulary(t *testing.T) {
	t.Parallel()
	for _, v := range removalViolations(specRemovalOps(t, liveSpec(t))) {
		t.Error(v)
	}
}

// TestRemovalRulesRefuseEachBreak feeds the rules a synthetic spec that breaks
// each one in turn, so every rule is shown to bite on its own, and a clean
// resource (soft DELETE, :undelete, :purge; a hard DELETE beside it) passes.
func TestRemovalRulesRefuseEachBreak(t *testing.T) {
	t.Parallel()
	clean := []removalOp{
		{method: "DELETE", path: "/widgets/{id}", kind: removalSoft},
		{method: "POST", path: "/widgets/{id}:undelete"},
		{method: "POST", path: "/widgets/{id}:purge", kind: removalPurge},
		{method: "DELETE", path: "/gadgets/{id}", kind: removalHard},
		{method: "POST", path: "/gadgets/{id}:rename"},
		{method: "POST", path: "/gadgets/{id}:removeTag"},
		{method: "POST", path: "/widgets/{id}:archive", deprecated: true, replacedBy: "DELETE /widgets/{id}"},
		{method: "POST", path: "/widgets/{id}:restore", deprecated: true, replacedBy: "POST /widgets/{id}:undelete"},
		{method: "POST", path: "/gadgets/{id}:restoreDefaults"},
	}
	if got := removalViolations(clean); len(got) != 0 {
		t.Fatalf("a clean spec broke the rules: %v", got)
	}
	cases := []struct {
		name string
		ops  []removalOp
		want string
	}{
		{"rule 1: purge declared on a DELETE", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalPurge},
		}, "only the custom method POST .../{x}:purge may declare purge (rule 1)"},
		{"rule 1: purge declared on another verb", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalSoft},
			{method: "POST", path: "/widgets/{id}:erase", kind: removalPurge},
		}, "only the custom method POST .../{x}:purge may declare purge (rule 1)"},
		{"rule 1: an undeclared :purge", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalSoft},
			{method: "POST", path: "/widgets/{id}:purge"},
		}, ":purge must declare its removal purge (rule 1)"},
		{"rule 1: a :hardDelete synonym", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalSoft},
			{method: "POST", path: "/widgets/{id}:hardDelete"},
		}, ":hardDelete is a synonym for a permanent removal; the verb is :purge (rule 1)"},
		{"rule 1: a :destroy synonym", []removalOp{
			{method: "POST", path: "/widgets/{id}:destroy"},
		}, ":destroy is a synonym for a permanent removal; the verb is :purge (rule 1)"},
		{"rule 1: an undeclared :Expunge, any case", []removalOp{
			{method: "POST", path: "/widgets/{id}:Expunge"},
		}, ":Expunge is a synonym for a permanent removal; the verb is :purge (rule 1)"},
		{"rule 1: a collection :purgeAll", []removalOp{
			{method: "POST", path: "/widgets:purgeAll"},
		}, ":purgeAll is a synonym for a permanent removal; the verb is :purge (rule 1)"},
		{"rule 1: DELETE ?force", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalSoft, query: []string{"force"}},
		}, "a DELETE ?force flag removes permanently under another name; the verb is :purge (rule 1)"},
		{"rule 2: :purge beside a hard DELETE", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalHard},
			{method: "POST", path: "/widgets/{id}:purge", kind: removalPurge},
		}, ":purge is allowed only on a resource whose DELETE is declared soft (rule 2)"},
		{"rule 2: :purge with no DELETE at all", []removalOp{
			{method: "POST", path: "/widgets/{id}:purge", kind: removalPurge},
		}, ":purge is allowed only on a resource whose DELETE is declared soft (rule 2)"},
		{"rule 1: an undeclared :Purge, any case", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalSoft},
			{method: "POST", path: "/widgets/{id}:Purge"},
		}, ":purge must declare its removal purge (rule 1)"},
		{"rule 2: :unDelete beside a hard DELETE, any case", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalHard},
			{method: "POST", path: "/widgets/{id}:unDelete"},
		}, ":unDelete is allowed only on a resource whose DELETE is declared soft (rule 2)"},
		{"rule 2: :undelete beside a hard DELETE", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalHard},
			{method: "POST", path: "/widgets/{id}:undelete"},
		}, ":undelete is allowed only on a resource whose DELETE is declared soft (rule 2)"},
		{"rule 2: a bare :restore that is no deprecated alias", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalSoft},
			{method: "POST", path: "/widgets/{id}:restore"},
		}, ":restore is ambiguous; the verb is :undelete (a soft-deleted resource) or :restoreDefaults (a fork) (rule 2)"},
		{"rule 3: a hard removal as a custom verb", []removalOp{
			{method: "POST", path: "/widgets/{id}:remove", kind: removalHard},
		}, "a hard removal is the standard DELETE, never a custom verb (rule 3)"},
		{"rule 3: a soft removal as a custom verb (the :end of #2910)", []removalOp{
			{method: "POST", path: "/widgets/{id}:end", kind: removalSoft},
		}, "a soft removal is the standard DELETE, never a custom verb (rule 3)"},
		{"rule 3: an undeclared :end (the #2910 shape)", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: removalHard},
			{method: "POST", path: "/widgets/{id}/instances/{instance}:end"},
		}, ":end is a synonym for a removal; the verb is the standard DELETE (rule 3)"},
		{"rule 3: an undeclared :archive that is no deprecated alias", []removalOp{
			{method: "POST", path: "/widgets/{id}:archive", deprecated: true},
		}, ":archive is a synonym for a removal; the verb is the standard DELETE (rule 3)"},
		{"rule 3: an undeclared :Remove, any case", []removalOp{
			{method: "POST", path: "/widgets/{id}:Remove"},
		}, ":Remove is a synonym for a removal; the verb is the standard DELETE (rule 3)"},
		{"rule 4: a DELETE that declares nothing", []removalOp{
			{method: "DELETE", path: "/widgets/{id}"},
		}, "a DELETE must declare its removal soft or hard (rule 4)"},
		{"an unknown kind", []removalOp{
			{method: "DELETE", path: "/widgets/{id}", kind: "archive"},
		}, "declares an unknown removal kind archive (soft, hard or purge)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := removalViolations(tc.ops)
			found := false
			for _, v := range got {
				if strings.HasSuffix(v, tc.want) {
					found = true
				}
			}
			if !found {
				t.Errorf("violations = %v, want one ending %q", got, tc.want)
			}
		})
	}
}

// TestRemovalKindIsDocumentedOnTheOperation holds the reference rendering: the
// declared kind lands in the operation's description, which is what the API
// reference, the CLI help and the MCP tool text all print.
func TestRemovalKindIsDocumentedOnTheOperation(t *testing.T) {
	t.Parallel()
	var spec struct {
		Paths map[string]map[string]struct {
			Description string `json:"description"`
			Removal     string `json:"x-removal"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(liveSpec(t), &spec); err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	for path, methods := range spec.Paths {
		for method, op := range methods {
			if op.Removal == "" {
				continue
			}
			if want := removalSentence[removalKind(op.Removal)]; !strings.HasSuffix(op.Description, want) {
				t.Errorf("%s %s declares %s but its description does not end %q: %q", method, path, op.Removal, want, op.Description)
			}
		}
	}
}

// TestReplacedRoutesStayAsDeprecatedAliases pins the compatibility promise of
// #2916: the released :archive and :restore routes still register, marked
// deprecated, each naming the route that replaces it.
func TestReplacedRoutesStayAsDeprecatedAliases(t *testing.T) {
	t.Parallel()
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Description string `json:"description"`
			Deprecated  bool   `json:"deprecated"`
			ReplacedBy  string `json:"x-replaced-by"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(liveSpec(t), &spec); err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	for _, tc := range []struct{ path, replacedBy string }{
		{"/users/{id}:archive", "DELETE /users/{id}"},
		{"/users/{id}:restore", "POST /users/{id}:undelete"},
		{"/component-types/{namespace}/{id}:restore", "POST /component-types/{namespace}/{id}:restoreDefaults"},
		{"/location-types/{namespace}/{id}:restore", "POST /location-types/{namespace}/{id}:restoreDefaults"},
	} {
		op, ok := spec.Paths[tc.path]["post"]
		if !ok {
			t.Errorf("POST %s is gone; a released route stays as a deprecated alias", tc.path)
			continue
		}
		if !op.Deprecated || op.ReplacedBy != tc.replacedBy || !strings.Contains(op.Description, tc.replacedBy) {
			t.Errorf("POST %s = deprecated:%v x-replaced-by:%q, want deprecated and replaced by %q named in its description", tc.path, op.Deprecated, op.ReplacedBy, tc.replacedBy)
		}
	}
	for _, tc := range []struct{ method, path string }{
		{"delete", "/users/{id}"}, {"post", "/users/{id}:undelete"}, {"post", "/component-types/{namespace}/{id}:restoreDefaults"}, {"post", "/location-types/{namespace}/{id}:restoreDefaults"},
	} {
		if op, ok := spec.Paths[tc.path][tc.method]; !ok || op.Deprecated {
			t.Errorf("%s %s missing or deprecated; it is the replacement", tc.method, tc.path)
		}
	}
}
