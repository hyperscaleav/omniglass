package api_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// A write on a system that loses to the system's delete answers as it does for
// a system already gone, never with a server error (#4557). The delete is held
// open until the write is waiting on it, so the two overlap on every run.
func TestAWriteRacingASystemDeleteIsNotFoundOverHTTP(t *testing.T) {
	t.Parallel()
	f := newWiringE2E(t)
	_, display := f.filled()
	for _, write := range []string{"choose", "go-back", "fill", "fill-with-a-system"} {
		name := "racing-" + write
		f.system(name)
		f.fill(f.owner, name, "pdu", "pdu-1")
		method, path, body := http.MethodPut, assignPath(name, "codec", "codec-1"), map[string]any(nil)
		switch write {
		case "choose":
			f.fill(f.owner, name, "codec", "codec-1")
			f.fill(f.owner, name, "display", "display-1")
			method, path, body = http.MethodPatch, choice(name, display), notWired
		case "go-back":
			f.fill(f.owner, name, "codec", "codec-1")
			f.fill(f.owner, name, "display", "display-1")
			f.choose(f.owner, name, display, notWired)
			method, path = http.MethodDelete, choice(name, display)
		case "fill-with-a-system":
			f.c.do(f.owner, http.MethodPatch, "/systems/"+name+"/slots/inside", map[string]any{"label": "Inside", "holds": "systems"}, http.StatusOK)
			f.system(name + "-child")
			path = "/systems/" + name + "/slots/inside/system-assignments/" + name + "-child"
		}

		conn, err := pgx.Connect(f.ctx, f.dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer conn.Close(f.ctx)
		tx, err := conn.Begin(f.ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		if _, err := tx.Exec(f.ctx, `delete from system where name = $1`, name); err != nil {
			t.Fatalf("%s: delete the system: %v", write, err)
		}
		var status int
		var raw []byte
		done := make(chan struct{})
		go func() {
			defer close(done)
			status, raw = f.c.send(f.owner, method, path, body)
		}()
		for tries := 0; f.count(`select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`) == 0; tries++ {
			if tries > 500 {
				t.Fatalf("%s: the write never waited on the delete", write)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := tx.Commit(f.ctx); err != nil {
			t.Fatalf("%s: commit the delete: %v", write, err)
		}
		<-done
		if status != http.StatusNotFound {
			t.Errorf("%s racing the delete = %d %s, want 404", write, status, raw)
		}
	}
	if n := f.count(`select count(*) from system_connection_choice`); n != 0 {
		t.Errorf("choices left behind = %d", n)
	}
}
