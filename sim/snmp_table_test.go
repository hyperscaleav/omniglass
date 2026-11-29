package sim

import (
	"net"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/hyperscaleav/omniglass/sim/surface"
	"github.com/hyperscaleav/omniglass/sim/surface/snmp"
)

// The SNMP face serves a table whose rows come and go (#2853): a subtree is
// read when each request arrives, so GETNEXT and GETBULK walk the rows the
// state holds at that moment, beside the scalars the face was built with.
func TestTheSNMPFaceWalksATableWhoseRowsComeAndGo(t *testing.T) {
	if testing.Short() {
		t.Skip("real-socket test")
	}
	dev := NewComponent("dev-1", "h", net.ParseIP("127.0.0.1"), "p", 1,
		map[string]any{"status": map[string]any{"device": map[string]any{"uptime": 12}}})
	dev.OIDMap = map[string]string{"1.3.6.1.2.1.1.3.0": "status.device.uptime"}
	var mu sync.Mutex
	rows := []string{"1", "2", "3"}
	const nameCol, statusCol = "1.3.6.1.2.1.31.1.1.1.1", "1.3.6.1.2.1.2.2.1.8"
	dev.AttachSubtrees(snmp.Table{
		Path: "status.ports",
		Rows: func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(rows) },
		Columns: []snmp.Column{
			{OID: nameCol, Kind: surface.KindOctetString, Get: func(i string) any { return "Gi1/0/" + i }},
			{OID: statusCol, Kind: surface.KindInteger, Get: func(string) any { return 1 }},
		},
	}.Subtree())
	bound, err := dev.startSNMP(0, "lab-ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dev.StopSNMP)
	host, port, _ := net.SplitHostPort(bound.String())
	p, _ := strconv.Atoi(port)
	client := &gosnmp.GoSNMP{Target: host, Port: uint16(p), Community: "lab-ro", Version: gosnmp.Version2c,
		Timeout: time.Second, MaxRepetitions: 2}
	if err := client.Connect(); err != nil {
		t.Fatal(err)
	}
	defer client.Conn.Close()
	walked := func(bulk bool, root string) map[string]string {
		t.Helper()
		var pdus []gosnmp.SnmpPDU
		if bulk {
			pdus, err = client.BulkWalkAll(root)
		} else {
			pdus, err = client.WalkAll(root)
		}
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
		out := map[string]string{}
		for _, v := range pdus {
			switch b := v.Value.(type) {
			case []byte:
				out[v.Name] = string(b)
			default:
				out[v.Name] = gosnmp.ToBigInt(v.Value).String()
			}
		}
		return out
	}
	for _, bulk := range []bool{true, false} {
		got := walked(bulk, nameCol)
		want := map[string]string{"." + nameCol + ".1": "Gi1/0/1", "." + nameCol + ".2": "Gi1/0/2", "." + nameCol + ".3": "Gi1/0/3"}
		if len(got) != 3 || got["."+nameCol+".2"] != want["."+nameCol+".2"] {
			t.Fatalf("walk (bulk %v) of the name column = %v, want %v", bulk, got, want)
		}
	}
	if got := walked(true, statusCol); len(got) != 3 || got["."+statusCol+".3"] != "1" {
		t.Fatalf("the status column = %v, want three rows up", got)
	}

	mu.Lock()
	rows = []string{"1", "3", "4"}
	mu.Unlock()
	for _, bulk := range []bool{true, false} {
		got := walked(bulk, nameCol)
		if _, gone := got["."+nameCol+".2"]; gone || got["."+nameCol+".4"] != "Gi1/0/4" || len(got) != 3 {
			t.Fatalf("after row 2 left and row 4 joined, the walk (bulk %v) = %v", bulk, got)
		}
	}
	res, err := client.Get([]string{"1.3.6.1.2.1.1.3.0", nameCol + ".4"})
	if err != nil || len(res.Variables) != 2 || res.Variables[1].Type != gosnmp.OctetString {
		t.Fatalf("a get of a scalar beside a row = %+v, %v", res, err)
	}
	if c := dev.Observed("snmp"); c.Error != 0 {
		t.Fatalf("the face errored answering a walk: %+v", c)
	}
}
