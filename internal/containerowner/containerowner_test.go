package containerowner

import (
	"slices"
	"strconv"
	"testing"
)

func owned(id, host, pid string) Container {
	return Container{ID: id, Labels: map[string]string{LabelHost: host, LabelPID: pid}}
}

func TestOrphansPicksOnlyDeadOwnersOnThisHost(t *testing.T) {
	alive := func(pid int) bool { return pid == 100 }
	cs := []Container{
		owned("dead-here", "box/ns1", "200"),
		owned("live-here", "box/ns1", "100"),
		owned("dead-elsewhere", "other/ns1", "200"),
		owned("dead-other-ns", "box/ns2", "200"),
		owned("bad-pid", "box/ns1", "nope"),
		owned("zero-pid", "box/ns1", "0"),
		{ID: "unlabelled"},
	}
	got := Orphans(cs, "box/ns1", alive)
	if want := []string{"dead-here"}; !slices.Equal(got, want) {
		t.Fatalf("Orphans = %v, want %v", got, want)
	}
}

func TestOrphansEmptyHostMatchesNothing(t *testing.T) {
	cs := []Container{owned("a", "", "200")}
	if got := Orphans(cs, "", func(int) bool { return false }); len(got) != 0 {
		t.Fatalf("an empty owner key must never sweep, got %v", got)
	}
}

func TestLabelsNameThisProcess(t *testing.T) {
	l := Labels()
	if l[LabelHost] == "" || l[LabelHost] != hostKey() {
		t.Fatalf("host label = %q, want %q", l[LabelHost], hostKey())
	}
	pid, err := strconv.Atoi(l[LabelPID])
	if err != nil || pid <= 0 {
		t.Fatalf("pid label = %q", l[LabelPID])
	}
	if !processAlive(pid) {
		t.Fatalf("own pid %d reported dead", pid)
	}
}
