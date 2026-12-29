package cli

import (
	"strings"
	"testing"
)

// TestDashboardFromTheCLI drives the dashboard commands as a person would
// (#1829): create one from its widgets, move one widget by its id, read it
// back, and delete it. Skipped under -short.
func TestDashboardFromTheCLI(t *testing.T) {
	r := newPlatformHealthRig(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, append([]string{"dashboard"}, append(args, "--server", r.url, "--token", r.owner)...)...)
		if err != nil {
			t.Fatalf("omniglass dashboard %v: %v\n%s", args, err, out)
		}
		return out
	}
	run("create", "--name", "lobby", "--schema-version", "1", "--widgets",
		`[{"id":"a","type":"text","grid":{"x":0,"y":0,"w":1,"h":1}},{"id":"b","type":"text","grid":{"x":1,"y":0,"w":1,"h":1}}]`)
	run("widget", "update", "lobby", "b", "--grid", `{"x":2,"y":7,"w":3,"h":4}`)
	got := strings.Join(strings.Fields(run("get", "local/lobby")), "")
	if !strings.Contains(got, `"y":7`) || !strings.Contains(got, `"id":"a"`) {
		t.Errorf("the dashboard after moving one widget:\n%s", got)
	}
	if got := run("list"); !strings.Contains(got, "lobby") {
		t.Errorf("the list does not name it:\n%s", got)
	}
	// Replacing the list takes the revision it was made from: 2, after the move.
	list := []string{"dashboard", "update", "lobby", "--schema-version", "1", "--widgets", "[]", "--server", r.url, "--token", r.owner, "--revision"}
	if out, err := runCLI(t, append(list, "1")...); err == nil || !strings.Contains(out+err.Error(), "changed since you read it") {
		t.Errorf("a list from an old revision = %v %s, want it refused", err, out)
	}
	if out, err := runCLI(t, append(list, "2")...); err != nil {
		t.Errorf("a list from the current revision: %v %s", err, out)
	}
	run("delete", "lobby")
	if got := run("list"); strings.Contains(got, "lobby") {
		t.Errorf("the list still names a deleted dashboard:\n%s", got)
	}
}
