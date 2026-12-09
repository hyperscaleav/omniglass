package outpost

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// The outpost reads the server's version from each worklist reply (#3403). On
// one it does not work with, it warns, and warns again only every
// releaseWarnEvery while it stays so; on a compatible one it says it is
// sending again. A patch apart is compatible.
func TestTheOutpostWarnsWhileTheServerVersionDoesNotWorkWithIt(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	g := newReleaseGate("v0.1.0", slog.New(slog.NewTextHandler(&buf, nil)))
	g.now = func() time.Time { return now }
	lines := func() []string {
		out := strings.Split(strings.TrimSpace(buf.String()), "\n")
		buf.Reset()
		if len(out) == 1 && out[0] == "" {
			return nil
		}
		return out
	}

	g.observe("v0.1.3")
	if got := lines(); len(got) != 0 || g.paused() {
		t.Fatalf("a patch apart: paused %v, logged %q", g.paused(), got)
	}
	g.observe("v0.2.0")
	got := lines()
	if !g.paused() || len(got) != 1 || !strings.Contains(got[0], "level=WARN") || !strings.Contains(got[0], "update the outpost to v0.2.0") {
		t.Fatalf("another minor: paused %v, logged %q", g.paused(), got)
	}
	now = now.Add(releaseWarnEvery - time.Second)
	g.observe("v0.2.0")
	if got := lines(); len(got) != 0 {
		t.Fatalf("warned again before the reminder was due: %q", got)
	}
	now = now.Add(time.Second)
	g.observe("v0.2.0")
	if got := lines(); len(got) != 1 {
		t.Fatalf("no reminder once it was due: %q", got)
	}
	g.observe("")
	if got := lines(); len(got) != 0 || !g.paused() {
		t.Fatalf("a reply naming no version changed the state: paused %v, logged %q", g.paused(), got)
	}
	g.observe("v0.1.0")
	got = lines()
	if g.paused() || len(got) != 1 || !strings.Contains(got[0], "level=INFO") {
		t.Fatalf("compatible again: paused %v, logged %q", g.paused(), got)
	}
}
