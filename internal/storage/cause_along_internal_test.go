package storage

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
)

// The docs table shows a cause's Along and the walk follows its Protocols.
// Along is every kind of dependency that carries one of those protocols, so
// the table cannot say one thing while the walk does another (#3752).
func TestEveryCauseIsShownAlongWhatTheWalkFollows(t *testing.T) {
	t.Parallel()
	for _, c := range correlate.Causes {
		var want []string
		if slices.Contains(c.Protocols, connection.ProtocolHost) {
			want = append(want, DependencyHost)
		}
		for _, w := range dependencyWords {
			kind, ok := connection.KindByName(w.connection)
			if !ok {
				t.Fatalf("%q is no kind of connection", w.connection)
			}
			if !slices.ContainsFunc(kind.Carries, func(p connection.Carried) bool {
				return p.Provider != connection.EndNone && slices.Contains(c.Protocols, p.Protocol)
			}) {
				continue
			}
			word := w.kind
			if w.role != "" {
				word += " (" + w.role + ")"
			}
			want = append(want, word)
		}
		got := slices.Clone(c.Along)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s causes %s: the docs say it travels along %v, and the walk follows %v", c.Key, c.Causes, got, want)
		}
	}
}
