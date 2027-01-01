package api_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"
)

// A write on a system that loses to the system's delete answers as it does for
// a system already gone, never with a server error (#4557).
func TestAWriteRacingASystemDeleteIsNotFoundOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	const rounds = 12
	for _, write := range []string{"choose", "go back", "fill", "fill with a system"} {
		for i := range rounds {
			name := "racing-" + strings.ReplaceAll(write, " ", "-") + "-" + string('a'+rune(i))
			f.system(name)
			f.fill(f.owner, name, "pdu", "pdu-1")
			if write == "choose" || write == "go back" {
				f.fill(f.owner, name, "codec", "codec-1")
				f.fill(f.owner, name, "display", "display-1")
			}
			if write == "fill with a system" {
				f.c.do(f.owner, http.MethodPatch, "/systems/"+name+"/slots/inside", map[string]any{"label": "Inside", "holds": "systems"}, http.StatusOK)
				f.system(name + "-child")
			}
			if write == "go back" {
				f.choose(f.owner, name, display, notWired)
			}
			var wg sync.WaitGroup
			var wrote, deleted int
			var raw []byte
			wg.Go(func() {
				switch write {
				case "choose":
					wrote, raw = f.c.send(f.owner, http.MethodPatch, choice(name, display), notWired)
				case "go back":
					wrote, raw = f.c.send(f.owner, http.MethodDelete, choice(name, display), nil)
				case "fill with a system":
					wrote, raw = f.c.send(f.owner, http.MethodPut, "/systems/"+name+"/slots/inside/system-assignments/"+name+"-child", nil)
				default:
					wrote, raw = f.c.send(f.owner, http.MethodPut, assignPath(name, "codec", "codec-1"), nil)
				}
			})
			wg.Go(func() { deleted, _ = f.c.send(f.owner, http.MethodDelete, "/systems/"+name, nil) })
			wg.Wait()
			if wrote >= http.StatusInternalServerError || deleted != http.StatusNoContent {
				t.Fatalf("%s, round %d: write = %d %s, delete = %d", write, i, wrote, raw, deleted)
			}
		}
	}
	// The same fill with no delete beside it lands, so the race above ran the
	// whole write.
	f.system("calm")
	f.c.do(f.owner, http.MethodPatch, "/systems/calm/slots/inside", map[string]any{"label": "Inside", "holds": "systems"}, http.StatusOK)
	f.system("calm-child")
	f.c.do(f.owner, http.MethodPut, "/systems/calm/slots/inside/system-assignments/calm-child", nil, http.StatusNoContent)
	if n := f.count(`select count(*) from system_connection_choice`); n != 0 {
		t.Errorf("choices left behind = %d", n)
	}
}
