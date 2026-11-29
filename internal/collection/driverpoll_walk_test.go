package collection_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// A walk poll's collection (#2853): the walk and a get beside it are two
// reads in one task, each landing or faulting on its own, and two walks of
// one endpoint never run side by side.

const (
	portNameCol  = "1.3.6.1.2.1.31.1.1.1.1"
	portOperCol  = "1.3.6.1.2.1.2.2.1.8"
	portUptimeID = "1.3.6.1.2.1.1.3.0"
)

func walkPollTask() collection.DriverPollTask {
	t := snmpPollTask()
	t.Endpoint = "ep-switch"
	t.Fn = &driver.BakedFunction{
		Driver: "switch-snmp", Function: "ports",
		Request:  &driver.Request{Get: []string{portUptimeID}, Walk: &driver.Walk{Columns: []string{portNameCol, portOperCol}, MaxRepetitions: 10}},
		Instance: &driver.Extract{OID: portNameCol},
		Emits: []driver.BakedEmit{
			{Name: "uptime", Lane: "metric", Extract: driver.Extract{OID: portUptimeID}},
			{Name: "link-state", Lane: "property", Extract: driver.Extract{OID: portOperCol}, Transform: &driver.Transform{Map: map[string]string{"1": "up", "2": "down"}}},
		},
	}
	return t
}

func twoPorts() *driver.Walked {
	return &driver.Walked{Columns: map[string]map[string]string{
		portNameCol: {"1": "Gi1/0/1", "2": "Gi1/0/2"},
		portOperCol: {"1": "1", "2": "2"},
	}}
}

// split reads a walk poll's samples: the uptime scalars, the rows by
// instance, and the rows the table read names.
func split(dps []collection.Sample) (uptime int, rows map[string]string, read []string, tables int) {
	rows = map[string]string{}
	for _, d := range dps {
		switch {
		case d.Lane == driver.LaneTable:
			tables++
			read = d.Rows
		case d.Name == "uptime":
			uptime++
		default:
			rows[d.Instance] = d.Text
		}
	}
	return uptime, rows, read, tables
}

func TestAWalkPollLandsItsRowsAndATableReadBesideItsGet(t *testing.T) {
	getter := &fakeSNMPGetter{res: map[string]string{portUptimeID: "500"}, walked: twoPorts()}
	dps, faults := (&collection.Runner{SNMP: getter, SNMPWalk: getter}).CollectDriverPoll(context.Background(), walkPollTask())
	if len(faults) != 0 {
		t.Fatalf("faults %v", faults)
	}
	uptime, rows, read, tables := split(dps)
	if uptime != 1 || rows["Gi1/0/1"] != "up" || rows["Gi1/0/2"] != "down" || tables != 1 || strings.Join(read, ",") != "Gi1/0/1,Gi1/0/2" {
		t.Fatalf("uptime %d rows %v read %v (%d)", uptime, rows, read, tables)
	}
	if getter.walk == nil || getter.walk.MaxRepetitions != 10 || len(getter.walk.Columns) != 2 || len(getter.oids) != 1 || getter.community != "lab-public" {
		t.Fatalf("asked walk %+v get %v community %q, want the task's", getter.walk, getter.oids, getter.community)
	}
}

func TestAWalkAndAGetFaultApart(t *testing.T) {
	getter := &fakeSNMPGetter{err: errors.New("get silent"), walked: twoPorts()}
	dps, faults := (&collection.Runner{SNMP: getter, SNMPWalk: getter}).CollectDriverPoll(context.Background(), walkPollTask())
	uptime, rows, _, tables := split(dps)
	if uptime != 0 || len(rows) != 2 || tables != 1 {
		t.Fatalf("the get failed: uptime %d rows %v tables %d, want the walk's rows and table read", uptime, rows, tables)
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), "get silent") {
		t.Fatalf("faults %v, want the get's alone", faults)
	}

	getter = &fakeSNMPGetter{res: map[string]string{portUptimeID: "500"}, walkErr: errors.New("snmp walk of 1.3.6.1.2.1.31.1.1.1.1 timed out after 5s")}
	dps, faults = (&collection.Runner{SNMP: getter, SNMPWalk: getter}).CollectDriverPoll(context.Background(), walkPollTask())
	uptime, rows, _, tables = split(dps)
	if uptime != 1 || len(rows) != 0 || tables != 0 {
		t.Fatalf("the walk failed: uptime %d rows %v tables %d, want the get alone and no table read", uptime, rows, tables)
	}
	if len(faults) != 1 || !strings.Contains(faults[0].Error(), "timed out") || !strings.Contains(faults[0].Error(), "switch-snmp/ports") {
		t.Fatalf("faults %v, want the walk's timeout named on its poll", faults)
	}

	getter = &fakeSNMPGetter{err: errors.New("get silent"), walkErr: errors.New("walk silent")}
	dps, faults = (&collection.Runner{SNMP: getter, SNMPWalk: getter}).CollectDriverPoll(context.Background(), walkPollTask())
	if len(dps) != 0 || len(faults) != 2 {
		t.Fatalf("both failed: dps %v faults %v, want nothing and two faults", dps, faults)
	}
}

// A walk alone (no get) asks no get.
func TestAWalkWithNoGetAsksNone(t *testing.T) {
	task := walkPollTask()
	task.Fn.Request.Get = nil
	task.Fn.Emits = task.Fn.Emits[1:]
	getter := &fakeSNMPGetter{walked: twoPorts()}
	dps, faults := (&collection.Runner{SNMP: getter, SNMPWalk: getter}).CollectDriverPoll(context.Background(), task)
	if _, rows, _, tables := split(dps); len(faults) != 0 || len(rows) != 2 || tables != 1 || getter.oids != nil {
		t.Fatalf("rows %v tables %d faults %v get %v", rows, tables, faults, getter.oids)
	}
}

// blockingWalker holds each walk until released, counting how many run at
// once.
type blockingWalker struct {
	fakeSNMPGetter
	running, most atomic.Int32
	release       chan struct{}
}

func (b *blockingWalker) Walk(ctx context.Context, _, _ string, _ driver.Walk, _ time.Duration) (*driver.Walked, error) {
	n := b.running.Add(1)
	for {
		m := b.most.Load()
		if n <= m || b.most.CompareAndSwap(m, n) {
			break
		}
	}
	defer b.running.Add(-1)
	select {
	case <-b.release:
	case <-time.After(150 * time.Millisecond):
	}
	return twoPorts(), nil
}

func TestTwoWalksOfOneEndpointNeverRunSideBySide(t *testing.T) {
	run := func(endpoints ...string) int32 {
		b := &blockingWalker{release: make(chan struct{})}
		r := &collection.Runner{SNMP: b, SNMPWalk: b}
		var wg sync.WaitGroup
		for _, ep := range endpoints {
			task := walkPollTask()
			task.Endpoint = ep
			task.Fn.Request.Get = nil
			task.Fn.Emits = task.Fn.Emits[1:]
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, faults := r.CollectDriverPoll(context.Background(), task); len(faults) != 0 {
					t.Errorf("faults %v", faults)
				}
			}()
		}
		wg.Wait()
		return b.most.Load()
	}
	if most := run("ep-1", "ep-1", "ep-1"); most != 1 {
		t.Fatalf("three walks of one endpoint ran %d at once, want one at a time", most)
	}
	if most := run("ep-1", "ep-2"); most != 2 {
		t.Fatalf("walks of two endpoints ran %d at once, want both", most)
	}
}

// A walk waiting on another of its endpoint gives up when its poll's context
// ends, naming why, rather than queueing past its poll.
func TestAWalkWaitingOnItsEndpointEndsWithItsContext(t *testing.T) {
	b := &blockingWalker{release: make(chan struct{})}
	r := &collection.Runner{SNMP: b, SNMPWalk: b}
	first := walkPollTask()
	first.Fn.Request.Get, first.Fn.Emits = nil, first.Fn.Emits[1:]
	go r.CollectDriverPoll(context.Background(), first)
	for b.running.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	second := walkPollTask()
	second.Fn.Request.Get, second.Fn.Emits = nil, second.Fn.Emits[1:]
	dps, faults := r.CollectDriverPoll(ctx, second)
	if len(dps) != 0 || len(faults) != 1 || !strings.Contains(faults[0].Error(), "still running") {
		t.Fatalf("dps %v faults %v, want one fault saying a walk of the endpoint is still running", dps, faults)
	}
	close(b.release)
}
