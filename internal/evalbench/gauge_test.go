package evalbench

import "testing"

func TestGaugeKeepsPeakAndMean(t *testing.T) {
	var g gauge
	if _, _, ok := g.read(); ok {
		t.Fatal("an empty gauge read as measured")
	}
	for _, v := range []float64{10, 30, 20} {
		g.add(v)
	}
	peak, mean, ok := g.read()
	if !ok || peak != 30 || mean != 20 {
		t.Fatalf("peak %v mean %v ok %v", peak, mean, ok)
	}
}

func TestParseNetDevSumsEveryInterfaceButLoopback(t *testing.T) {
	in := `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo:     500       5    0    0    0     0          0         0      500       5    0    0    0     0       0          0
  eth0:    1951      21    0    0    0     0          0         0      126       3    0    0    0     0       0          0
  eth1:      49       1    0    0    0     0          0         0       10       1    0    0    0     0       0          0
`
	rx, tx, ok := parseNetDev(in)
	if !ok || rx != 2000 || tx != 136 {
		t.Fatalf("rx %d tx %d ok %v", rx, tx, ok)
	}
	if _, _, ok := parseNetDev("garbage"); ok {
		t.Fatal("garbage parsed")
	}
}

func TestParseMemStatIsAnonPlusShmem(t *testing.T) {
	in := "anon 5480448\nfile 55746560\nkernel 100\nshmem 14983168\nother 1\n"
	v, ok := parseMemStat(in)
	if !ok || v != 5480448+14983168 {
		t.Fatalf("got %v %v", v, ok)
	}
	if _, ok := parseMemStat("file 1\n"); ok {
		t.Fatal("a stat with neither key parsed")
	}
}

func TestNetDeltaNeedsBothReadings(t *testing.T) {
	if s, g := netDelta(netReading{}, netReading{rx: 100, tx: 50, ok: true}); s != nil || g != nil {
		t.Fatal("a missing start reading gave bytes since the container began")
	}
	if s, g := netDelta(netReading{rx: 1, tx: 1, ok: true}, netReading{}); s != nil || g != nil {
		t.Fatal("a missing end reading gave bytes")
	}
	s, g := netDelta(netReading{rx: 10, tx: 4, ok: true}, netReading{rx: 110, tx: 54, ok: true})
	if s == nil || g == nil || *s != 100 || *g != 50 {
		t.Fatalf("%v %v", s, g)
	}
}
