package storage_test

import (
	"regexp"
	"testing"
)

// linkWriteSQL is SQL that adds or takes away a link a rule can read.
var linkWriteSQL = []*regexp.Regexp{
	regexp.MustCompile(`\b(?:insert\s+into|update|delete\s+from|merge\s+into)\s+(?:only\s+)?(?:membership_relationship|slot_fill|connection_relationship|connection_edge|manages_relationship)\b`),
	// A delete of a component takes its connections with it.
	regexp.MustCompile(`\bdelete\s+from\s+component\b`),
}

// dynamicWriteSQL is a write of a table the code names at run time. It is a
// write of a link in a function that asks a relationship type for its table.
var dynamicWriteSQL = []*regexp.Regexp{
	regexp.MustCompile(`\b(?:insert\s+into|update|delete\s+from)\s+(?:\?|dyntable)`),
}

// linkFuncs is every function of the package, with its writes of a link.
func linkFuncs(t *testing.T) map[string]*placeFunc {
	t.Helper()
	funcs := placeFuncs(t, ".", linkWriteSQL)
	for name, fn := range placeFuncs(t, ".", dynamicWriteSQL) {
		if len(fn.calls["Table"]) > 0 || len(fn.calls["relationshipTable"]) > 0 {
			funcs[name].writes = append(funcs[name].writes, fn.writes...)
		}
	}
	return funcs
}

// rerunPaths are the calls that have the rules run again after a write.
// memberMoved and noteRules are the paths of one member and of a service's
// record.
var rerunPaths = []string{"rerunRules", "portsGoWith", "beforeComponentDelete", "memberMoved", "noteRules"}

// linkHelpers write a link and leave the rerun to each function that calls
// them.
var linkHelpers = map[string]bool{
	"addChildMemberTx": true, "addMemberTx": true, "carryAssignment": true, "carryStaffing": true,
	"endSlotSystemMemberships": true, "releaseAssignment": true,
}

// linkWritesAllowed are the writes no rule runs again for. Each says why no
// rule reads anything new.
var linkWritesAllowed = map[string]string{
	"SwapPositions":            "two members swap positions: nothing is added or taken away",
	"moveLinkFill":             "a slot keeps its service, on the link that replaces the old one",
	"setPrimaryMemberOnce":     "names the default system of a member already there",
	"promoteSolePrimary":       "the same, when one system is left",
	"releaseSystemMembers":     "the system goes with its members, and its rules with it",
	"insertHostLink":           "a declared path's dependency, which no rule reads",
	"connectionEdgesSQL":       "writeConnection runs it, and reruns",
	"insertRecordRelationship": "a record link wakes its rules after it commits: CreateRelationship and the approvals call linked",
	"purgeRelationship":        "only an ended link is purged, which no rule reads",
}

// unrerun is each function that writes a link, or calls a helper that does,
// and reaches no rerun path; and every function it looked at.
func unrerun(funcs map[string]*placeFunc, helpers map[string]bool, allowed map[string]string) (wrong, writers map[string]string) {
	wrong, writers = map[string]string{}, map[string]string{}
	var check func(name string)
	check = func(name string) {
		fn := funcs[name]
		if _, seen := writers[name]; seen {
			return
		}
		writers[name] = fn.at
		if _, ok := allowed[name]; ok {
			return
		}
		for _, path := range rerunPaths {
			if len(fn.calls[path]) > 0 {
				return
			}
		}
		if !helpers[name] {
			wrong[name] = fn.at
			return
		}
		for caller, c := range funcs {
			if len(c.calls[name]) > 0 && caller != name {
				check(caller)
			}
		}
	}
	for name, fn := range funcs {
		if len(fn.writes) > 0 {
			check(name)
		}
	}
	return wrong, writers
}

// A write of a link has the rules that read it run again (ADR-4411): it calls
// rerunRules, or it is a helper and every function that calls it does.
func TestAWriteOfALinkRunsTheRulesAgain(t *testing.T) {
	t.Parallel()
	wrong, writers := unrerun(linkFuncs(t), linkHelpers, linkWritesAllowed)
	for name, at := range wrong {
		t.Errorf("%s at %s writes a link and no rule runs again: call rerunRules, or say in linkWritesAllowed why no rule reads it", name, at)
	}
	for _, name := range []string{"writeConnection", "endConnection", "addMemberTx", "assignSlotTx", "insertPlatformComponent", "insertRecordRelationship", "endLockedRelationship"} {
		if writers[name] == "" {
			t.Errorf("the guard does not see that %s writes a link", name)
		}
	}
	for name := range linkWritesAllowed {
		if writers[name] == "" {
			t.Errorf("%s is allowed to skip the rerun and writes no link: take it off the list", name)
		}
	}
}
