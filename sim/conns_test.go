package sim

import (
	"bytes"
	"io"
	"log"
	"log/slog"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// A tracked listener's Close ends the connections it accepted, not just the
// accept loop, so a stopped component stops answering clients mid-session.
func TestTrackedListenerCloseEndsLiveConns(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := trackConns(raw, nil)
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, c) }() // hold it open
		}
	}()
	client, err := net.Dial("tcp", raw.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	time.Sleep(50 * time.Millisecond) // let Accept register it

	if err := lis.Close(); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := client.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("read after close = %v, want EOF", err)
	}
}

// A component's SSH and telnet stops end established connections.
func TestStopEndsEstablishedStreamConns(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(d *Component) error
		stop  func(d *Component)
		addr  func(d *Component) net.Addr
	}{
		{"ssh", func(d *Component) error { return d.StartSSH(0, "admin", "admin", false) }, (*Component).StopSSH,
			func(d *Component) net.Addr { return d.sshListener.Addr() }},
		{"telnet", func(d *Component) error { return d.StartTelnet(0, "admin", "admin", false) }, (*Component).StopTelnet,
			func(d *Component) net.Addr { return d.telnetListener.Addr() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := NewComponent("d", "h", net.ParseIP("127.0.0.1"), "p", 1, map[string]any{})
			if err := tc.start(d); err != nil {
				t.Fatal(err)
			}
			c, err := net.Dial("tcp", tc.addr(d).String())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			time.Sleep(50 * time.Millisecond)
			tc.stop(d)
			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			buf := make([]byte, 4096)
			for {
				if _, err := c.Read(buf); err != nil {
					if ne, ok := err.(net.Error); ok && ne.Timeout() {
						t.Fatal("connection still open after stop")
					}
					return
				}
			}
		})
	}
}

// A collector's TCP port check on an HTTPS component connects and closes
// without a handshake; that is a hit, not an error worth a log line per
// probe.
func TestTLSPortCheckLogsNothing(t *testing.T) {
	var buf bytes.Buffer
	prior := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(prior)
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	d := NewComponent("d", "h", net.ParseIP("127.0.0.1"), "p", 1, map[string]any{})
	cert, err := generateSelfSignedCert()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.StartHTTP(0, cert); err != nil {
		t.Fatal(err)
	}
	defer d.StopHTTP()
	c, err := net.Dial("tcp", d.HTTPAddrs()[0].String())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(buf.String(), "handshake") {
		t.Fatalf("a port check logged: %s", buf.String())
	}
}
