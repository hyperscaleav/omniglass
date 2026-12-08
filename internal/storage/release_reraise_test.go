package storage_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A rule's firing that ends outside an evaluation (its instance expired or
// an operator ended it) leaves nothing that stops the same value from raising
// again when the row comes back (#3249): the reference, which evaluates every
// sample, raises on the returning sample, and the pipeline must too, though
// the value is the one its series last stored.
func TestAnEndedInstanceThatReturnsAtTheSameValueRaisesAgain(t *testing.T) {
	t.Parallel()
	ends := map[string]func(t *testing.T, r *tableRig){
		"expired": func(t *testing.T, r *tableRig) {
			if n := r.ends(t, time.Now().Add(8*24*time.Hour)); n.Released != 1 {
				t.Fatalf("eight days on: want f2's rule released, got %+v", n)
			}
		},
		"operator": func(t *testing.T, r *tableRig) {
			all := scope.Set{All: true}
			if _, err := r.gw.EndInstance(r.ctx, "", "rack-t", "f2", nil, all, all); err != nil {
				t.Fatalf("end f2: %v", err)
			}
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			open := map[string]int{}
			for _, evName := range []string{"per-mark-serial", "production"} {
				r := newTableRig(t)
				ev, err := r.gw.Evaluator(evName)
				if err != nil {
					t.Fatal(err)
				}
				r.hot(t)
				read := func(rows map[string]float64, order ...string) {
					t.Helper()
					r.seq++
					ts := r.base.Add(time.Duration(r.seq) * time.Minute)
					w := storage.OutpostWriter(r.comp, "http")
					w.Outpost = r.outpost
					g := storage.IngestGroup{TaskID: r.task, Writer: w, TableRead: &storage.TableReadWrite{Instances: order}}
					for _, in := range order {
						g.Metrics = append(g.Metrics, storage.MetricSampleWrite{OwnerKind: "component", OwnerID: r.comp, Key: "fan-speed",
							Instance: in, Source: "http", Value: rows[in], TS: ts})
					}
					res, err := ev.Land(r.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("rr-%s-%d", evName, r.seq), Groups: []storage.IngestGroup{g}})
					if err != nil || !res.Landed || len(res.Refused) != 0 {
						t.Fatalf("%s: land read %d: %+v %v", evName, r.seq, res, err)
					}
					if _, err := ev.CalcTick(r.ctx); err != nil {
						t.Fatal(err)
					}
				}
				openOn := func() int {
					return r.count(t, `select count(*) from alarm a join component_event_rule x on x.id = a.raised_by_rule_id
						where x.name = 'fan-hot' and a.component_id = $1::uuid and a.cleared_at is null and a.dedup_key like '%:f2'`)
				}
				read(map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
				if n := openOn(); n != 1 {
					t.Fatalf("%s: f2 at 1400: %d open alarms, want 1", evName, n)
				}
				read(map[string]float64{"f1": 1200}, "f1")
				end(t, r)
				if n := openOn(); n != 0 || r.firing(t, "f2") {
					t.Fatalf("%s: f2 ended: %d open alarms, firing %v; want none", evName, n, r.firing(t, "f2"))
				}
				read(map[string]float64{"f1": 1200, "f2": 1400}, "f1", "f2")
				open[evName] = openOn()
			}
			if open["per-mark-serial"] != 1 {
				t.Fatalf("the reference holds %d open alarms on the returning f2, want 1", open["per-mark-serial"])
			}
			if open["production"] != open["per-mark-serial"] {
				t.Fatalf("f2 back at 1400 after its end: the reference holds %d open alarm(s), the pipeline %d", open["per-mark-serial"], open["production"])
			}
		})
	}
}
