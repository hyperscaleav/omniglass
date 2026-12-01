//go:build linux

// The fleet serves on 127.x addresses beyond 127.0.0.1, which Linux treats
// as local without configuration.

package sim

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	simcomponent "github.com/hyperscaleav/omniglass/sim/component"
	"github.com/hyperscaleav/omniglass/sim/simtest"
)

// standardsFleet is one system of every standard the corporate scenario
// places (#914), resolved by the scale lab's own resolver: the components each
// takes, every one a shipped catalog product the simulator serves, on its own
// loopback address.
func standardsFleet(t *testing.T, e *Engine) []ComponentSnapshot {
	t.Helper()
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, 100)
	if err != nil {
		t.Fatalf("resolving the corporate scenario: %v", err)
	}
	var snaps []ComponentSnapshot
	placed := map[string]bool{}
	for _, site := range plan.Sites {
		for _, sys := range site.Systems {
			if placed[sys.Standard] {
				continue
			}
			placed[sys.Standard] = true
			for _, c := range sys.Components {
				r, ok := e.cat.ForProduct(c.Name)
				if _, passive := simcomponent.Accounted().Passive[c.Name]; !ok && passive {
					continue // a passive product is placed and simulated by nothing (#2932)
				}
				if !ok {
					t.Fatalf("system %s: no profile simulates the product %s", sys.Name, c.Name)
				}
				prof := r.Definition.ID()
				for i := 0; i < c.Count; i++ {
					id := fmt.Sprintf("%s-%s-%d", sys.Name, c.Name, i+1)
					snap := ComponentSnapshot{
						ComponentID: id, Hostname: id, LoopbackIP: simtest.ClaimLoopback(t),
						ProfileName: prof, Version: 1,
					}
					if prof != c.Name {
						snap.Product = c.Name
					}
					snaps = append(snaps, snap)
				}
			}
		}
	}
	return snaps
}

// startFleet serves a fleet built from the platform's standards, each face on
// an ephemeral port (unprivileged, and never colliding with another run
// serving the same fleet), read back from the component.
func startFleet(t *testing.T) *Engine {
	t.Helper()
	e := shippedEngine(t)
	e.SetPortMap(EphemeralPorts)
	if err := e.LoadComponents(standardsFleet(t, e)); err != nil {
		t.Fatalf("loading devices: %v", err)
	}
	if err := e.StartAll(); err != nil {
		e.StopAll()
		t.Fatalf("starting devices: %v", err)
	}
	t.Cleanup(e.StopAll)
	return e
}

func componentByProfile(t *testing.T, e *Engine, name string) *Component {
	t.Helper()
	for _, d := range e.Components() {
		if d.ProfileName == name {
			return d
		}
	}
	t.Fatalf("fleet has no %s device", name)
	return nil
}

// TestFleetServesSharedStateAcrossProtocols is the slice's acceptance
// behavior: one fleet built from standards served in-process, and a simulated component
// answering HTTP, SNMP, SSH and a line-protocol subscription from one live
// state, so a write over HTTP shows in the other protocols.
func TestFleetServesSharedStateAcrossProtocols(t *testing.T) {
	e := startFleet(t)
	if n := len(e.Components()); n < 2 {
		t.Fatalf("fleet served %d devices, want the whole fleet", n)
	}
	dsp := componentByProfile(t, e, "polaris-dsp")
	ip := dsp.LoopbackIP.String()

	var hitsMu sync.Mutex
	hits := map[string]bool{}
	var sessionPorts []int
	e.SetHitReporter(func(h Hit) {
		if h.ComponentID != dsp.ComponentID {
			return
		}
		hitsMu.Lock()
		hits[h.Protocol] = true
		hitsMu.Unlock()
	})
	e.SetSessionPublisher(func(ev SessionEvent) {
		if ev.ComponentID != dsp.ComponentID {
			return
		}
		hitsMu.Lock()
		sessionPorts = append(sessionPorts, ev.Port)
		hitsMu.Unlock()
	})

	// Line protocol: subscribe to channel 0 gain before the write.
	conn, err := net.DialTimeout("tcp", faceAddr(t, dsp, "qrc"), 2*time.Second)
	if err != nil {
		t.Fatalf("dialing line protocol: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	lines := bufio.NewReader(conn)
	readFrame := func() string {
		t.Helper()
		frame, err := lines.ReadString(0)
		if err != nil {
			t.Fatalf("reading line-protocol frame: %v", err)
		}
		return strings.TrimSuffix(frame, "\x00")
	}
	if welcome := readFrame(); !strings.Contains(welcome, "EngineStatus") {
		t.Fatalf("welcome = %q, want EngineStatus", welcome)
	}
	if _, err := io.WriteString(conn, `{"jsonrpc":"2.0","method":"ChangeGroup.AddControl","params":{"Id":"sub1","Controls":["Mixer1.gain"]},"id":3}`+"\x00"); err != nil {
		t.Fatalf("subscribing: %v", err)
	}
	if ack := readFrame(); !strings.Contains(ack, `"id":3`) {
		t.Fatalf("subscribe ack = %q", ack)
	}

	// HTTP: the write.
	req, _ := http.NewRequest(http.MethodPost, "http://"+faceAddr(t, dsp, "http-api")+"/api/channels/gain",
		bytes.NewBufferString(`{"index": 0, "gain": -17}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Polaris-Token", "polaris-lab-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP write: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP write status = %d", resp.StatusCode)
	}

	// Line protocol: the push carries the HTTP write.
	for {
		frame := readFrame()
		if strings.Contains(frame, "ChangeGroup.Poll") {
			if !strings.Contains(frame, `"Value":-17`) {
				t.Fatalf("push = %q, want Value -17", frame)
			}
			break
		}
	}

	// SSH: the CLI renders the same state.
	out, code, err := sshExec(faceAddr(t, dsp, "ssh-console"), "admin", "polaris", "show channels")
	if err != nil || code != 0 {
		t.Fatalf("SSH exec: code=%d err=%v out=%q", code, err, out)
	}
	if !strings.Contains(out, "-17 dB") {
		t.Errorf("show channels = %q, want channel 0 at -17 dB", out)
	}

	// SNMP and HTTP read one serial from the same state.
	resp, err = authedGet("http://"+faceAddr(t, dsp, "http-api")+"/api/status", "polaris-lab-token")
	if err != nil {
		t.Fatalf("HTTP status: %v", err)
	}
	var status struct {
		Component struct {
			Serial string `json:"serial"`
		} `json:"device"`
	}
	err = json.NewDecoder(resp.Body).Decode(&status)
	resp.Body.Close()
	if err != nil || status.Component.Serial == "" {
		t.Fatalf("decoding status serial: %v (%q)", err, status.Component.Serial)
	}
	g := &gosnmp.GoSNMP{
		Target: ip, Port: uint16(facePort(t, dsp, "snmp")), Community: "public",
		Version: gosnmp.Version2c, Timeout: 2 * time.Second, Retries: 1,
	}
	if err := g.Connect(); err != nil {
		t.Fatalf("SNMP connect: %v", err)
	}
	defer g.Conn.Close()
	pkt, err := g.Get([]string{"1.3.6.1.4.1.55540.5.2.0"})
	if err != nil {
		t.Fatalf("SNMP GET: %v", err)
	}
	if got := fmt.Sprint(pkt.Variables[0].Value); got != status.Component.Serial && string(asBytes(pkt.Variables[0].Value)) != status.Component.Serial {
		t.Errorf("SNMP serial = %v, HTTP serial = %q", pkt.Variables[0].Value, status.Component.Serial)
	}

	// SNMP reads live state too: a display powered off over HTTP reads off
	// over SNMP.
	display := componentByProfile(t, e, "boreal-edge")
	dip := display.LoopbackIP.String()
	// The display's web admin answers digest (#1114): the challenge, then
	// the answer to it.
	powerOff := func(auth string) *http.Response {
		preq, _ := http.NewRequest(http.MethodPost,
			"http://"+faceAddr(t, display, "web-admin")+"/api/display/power",
			bytes.NewBufferString(`{"power": "off"}`))
		preq.Header.Set("Content-Type", "application/json")
		if auth != "" {
			preq.Header.Set("Authorization", auth)
		}
		presp, err := http.DefaultClient.Do(preq)
		if err != nil {
			t.Fatalf("display power write: %v", err)
		}
		presp.Body.Close()
		return presp
	}
	var challenge string
	for _, v := range powerOff("").Header.Values("WWW-Authenticate") {
		if strings.HasPrefix(v, "Digest ") {
			challenge = v
		}
	}
	if challenge == "" {
		t.Fatal("the display's web admin sent no digest challenge")
	}
	if presp := powerOff(digestAnswer(challenge, http.MethodPost, "/api/display/power", "admin", "boreal", "00000001")); presp.StatusCode != http.StatusOK {
		t.Fatalf("display power write status = %d", presp.StatusCode)
	}
	dg := &gosnmp.GoSNMP{
		Target: dip, Port: uint16(facePort(t, display, "snmp")), Community: "public",
		Version: gosnmp.Version2c, Timeout: 2 * time.Second, Retries: 1,
	}
	if err := dg.Connect(); err != nil {
		t.Fatalf("display SNMP connect: %v", err)
	}
	defer dg.Conn.Close()
	ppkt, err := dg.Get([]string{"1.3.6.1.4.1.55520.1.1.1.0"})
	if err != nil {
		t.Fatalf("display SNMP GET: %v", err)
	}
	if got := string(asBytes(ppkt.Variables[0].Value)); got != "off" {
		t.Errorf("SNMP power = %v after an HTTP power-off, want off", ppkt.Variables[0].Value)
	}

	// Every request-response hit was reported for the component, and session
	// events carry the bound port, as the hits do.
	hitsMu.Lock()
	defer hitsMu.Unlock()
	if len(sessionPorts) == 0 {
		t.Error("no session event for the line-protocol session")
	}
	for _, p := range sessionPorts {
		if want := facePort(t, dsp, "qrc"); p != want {
			t.Errorf("session event port = %d, want the bound %d", p, want)
		}
	}
	for _, p := range []string{"http", "ssh", "snmp"} {
		if !hits[p] {
			t.Errorf("no %s hit reported for %s; saw %v", p, dsp.Hostname, hits)
		}
	}
}

func authedGet(url, token string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Polaris-Token", token)
	return http.DefaultClient.Do(req)
}

func asBytes(v any) []byte {
	b, _ := v.([]byte)
	return b
}
