package collection_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

const owedTimeout = 2 * time.Second

// owedExpired outlasts what is owed, which lasts two timeouts.
const owedExpired = 3 * owedTimeout

var ack = &driver.Reply{Prefix: "OK", Error: &driver.Match{Prefix: "-ERR"}}

// component answers the lines one connection sends it.
type component func(lines <-chan string, send func(string))

type exchange func(ctx context.Context, line string, shape *driver.Reply) (string, error)

func lineComponent(t *testing.T, script component) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		lines := make(chan string, 16)
		go script(lines, func(s string) { _, _ = c.Write([]byte(s + "\r\n")) })
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			lines <- strings.TrimSpace(sc.Text())
		}
		close(lines)
		_ = c.Close()
	}()
	return l.Addr().String()
}

func held(t *testing.T, d collection.StagedDialer, target string) exchange {
	t.Helper()
	c, err := d.Dial(t.Context(), target, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return func(ctx context.Context, line string, shape *driver.Reply) (string, error) {
		return c.Exchange(ctx, line, shape, owedTimeout)
	}
}

var owedTransports = map[string]func(t *testing.T, script component) exchange{
	"tcp": func(t *testing.T, script component) exchange {
		return held(t, collection.NewLineSessionDialer(), lineComponent(t, script))
	},
	"telnet": func(t *testing.T, script component) exchange {
		return held(t, collection.NewTelnetSessionDialer(), lineComponent(t, script))
	},
	"udp": func(t *testing.T, script component) exchange {
		pc, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pc.Close() })
		go func() {
			lines := make(chan string, 16)
			var from net.Addr
			started := false
			buf := make([]byte, 1024)
			for {
				n, a, err := pc.ReadFrom(buf)
				if err != nil {
					close(lines)
					return
				}
				if !started {
					from, started = a, true
					go script(lines, func(s string) { _, _ = pc.WriteTo([]byte(s), from) })
				}
				lines <- strings.TrimSpace(string(buf[:n]))
			}
		}()
		c, err := collection.ListenDatagram(collection.DatagramConfig{Target: pc.LocalAddr().String()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return func(ctx context.Context, line string, shape *driver.Reply) (string, error) {
			ans, err := c.Exchange(ctx, line, shape, owedTimeout, 0)
			return ans.Line, err
		}
	},
	"websocket": func(t *testing.T, script component) exchange {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			lines := make(chan string, 16)
			go script(lines, func(s string) { _ = c.WriteMessage(websocket.TextMessage, []byte(s)) })
			for {
				_, b, err := c.ReadMessage()
				if err != nil {
					close(lines)
					return
				}
				lines <- string(b)
			}
		}))
		t.Cleanup(srv.Close)
		c := openWS(t, wsTarget(srv), nil, nil)
		t.Cleanup(func() { _ = c.Close() })
		return func(ctx context.Context, line string, shape *driver.Reply) (string, error) {
			return c.Exchange(ctx, line, shape, owedTimeout)
		}
	},
}

func scripted(says ...[]string) component {
	return func(lines <-chan string, send func(string)) {
		n := 0
		for range lines {
			if n < len(says) {
				for _, answer := range says[n] {
					send(answer)
				}
			}
			n++
		}
	}
}

// outcome is what a command makes of an exchange: the answer, "refused:
// <line>", "lost" when nobody knows whether it ran, or "terminal".
func outcome(got string, err error) string {
	var refused *collection.RefusedError
	_, terminal := collection.AsTerminal(err)
	switch {
	case err == nil:
		return got
	case terminal && collection.AnswerLost(err):
		return "lost terminal"
	case terminal:
		return "terminal"
	case collection.AnswerLost(err):
		return "lost"
	case errors.As(err, &refused):
		return "refused: " + refused.Line
	}
	return err.Error()
}

// The rule at the top of owed.go, one test per cell.
type cell struct {
	name  string
	owed  bool     // an earlier line heard nothing
	says  []string // what the component sends back
	end   string   // "": the lines or quiet; "hangup"; "cancel"
	want  string
	after string // what a refusal just after reads
}

const (
	sure   = "refused: -ERR next"
	unsure = "lost"
)

var cells = []cell{
	{name: "success, nothing owed", says: []string{"OK"}, want: "OK", after: sure},
	{name: "success, owed", owed: true, says: []string{"OK"}, want: "OK", after: unsure},
	{name: "refusal, nothing owed", says: []string{"-ERR no"}, want: "refused: -ERR no", after: sure},
	{name: "refusal, owed", owed: true, says: []string{"-ERR no"}, want: "lost", after: unsure},
	{name: "terminal refusal, nothing owed", says: []string{"-ERR LOCKED"}, want: "terminal"},
	{name: "terminal refusal, owed", owed: true, says: []string{"-ERR LOCKED"}, want: "lost terminal"},
	{name: "quiet, nothing owed", want: "lost", after: unsure},
	{name: "quiet, owed", owed: true, want: "lost", after: unsure},
	{name: "hang-up, nothing owed", end: "hangup", want: "lost"},
	{name: "hang-up, owed", owed: true, end: "hangup", want: "lost"},
	{name: "cancel, nothing owed", end: "cancel", want: "lost", after: unsure},
	{name: "cancel, owed", owed: true, end: "cancel", want: "lost", after: unsure},
}

// cellComponent ignores LOST, refuses PROBE and answers SAY with the cell's
// lines, after which the connection may end.
func cellComponent(c cell) func(line string, send func(string)) (hangUp bool) {
	return func(line string, send func(string)) bool {
		switch line {
		case "PROBE":
			send("-ERR next")
		case "SAY":
			for _, s := range c.says {
				send(s)
			}
			return c.end == "hangup"
		}
		return false
	}
}

type cellCarrier func(t *testing.T, c cell) (exchange, func())

func sessionCarrier(t *testing.T, target string, dialer collection.StagedDialer, auth *collection.SessionAuth) (exchange, func()) {
	t.Helper()
	states := make(chan collection.SessionTransition, 16)
	s := collection.StartSession(collection.SessionConfig{
		Target: target, Timeout: owedTimeout, Dialer: dialer, Auth: auth, Terminal: lockedOut,
		OnTransition: func(tr collection.SessionTransition) {
			select {
			case states <- tr:
			default:
			}
		},
	})
	t.Cleanup(s.Close)
	awaitTransition(t, states, collection.SessionUp)
	return func(ctx context.Context, line string, shape *driver.Reply) (string, error) {
		return s.Exchange(ctx, line, shape, owedTimeout)
	}, func() {}
}

func tcpCell(dialer func() collection.StagedDialer) cellCarrier {
	return func(t *testing.T, c cell) (exchange, func()) {
		answer := cellComponent(c)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			sc := bufio.NewScanner(conn)
			for sc.Scan() {
				if answer(strings.TrimSpace(sc.Text()), func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }) {
					return
				}
			}
		}()
		return sessionCarrier(t, l.Addr().String(), dialer(), nil)
	}
}

var cellCarriers = map[string]cellCarrier{
	"tcp":    tcpCell(func() collection.StagedDialer { return collection.NewLineSessionDialer() }),
	"telnet": tcpCell(func() collection.StagedDialer { return collection.NewTelnetSessionDialer() }),
	"websocket": func(t *testing.T, c cell) (exchange, func()) {
		answer := cellComponent(c)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			for {
				_, b, err := conn.ReadMessage()
				if err != nil || answer(string(b), func(s string) { _ = conn.WriteMessage(websocket.TextMessage, []byte(s)) }) {
					return
				}
			}
		}))
		t.Cleanup(srv.Close)
		return sessionCarrier(t, wsTarget(srv), collection.WebSocketDialer{Ping: 200 * time.Millisecond},
			&collection.SessionAuth{HTTP: &collection.HTTPStreamAuth{Request: driver.Request{Path: "/ws"}}})
	},
	// udp has no connection to hang up: its socket closes under the exchange.
	"udp": func(t *testing.T, c cell) (exchange, func()) {
		conn := udpAt(t, cellComponent(c))
		return func(ctx context.Context, line string, shape *driver.Reply) (string, error) {
			ans, err := conn.Exchange(ctx, line, shape, owedTimeout, 0)
			return ans.Line, err
		}, func() { _ = conn.Close() }
	},
}

// udpAt is a udp endpoint of a component that answers with answer.
func udpAt(t *testing.T, answer func(line string, send func(string)) bool) *collection.DatagramConn {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 64)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			answer(strings.TrimSpace(string(buf[:n])), func(s string) { _, _ = pc.WriteTo([]byte(s), from) })
		}
	}()
	conn, err := collection.ListenDatagram(collection.DatagramConfig{Target: pc.LocalAddr().String(), Terminal: lockedOut})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestEveryCellOfTheOwedAnswerRule(t *testing.T) {
	t.Parallel()
	for transport, open := range cellCarriers {
		for _, c := range cells {
			t.Run(transport+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				send, hangUp := open(t, c)
				if c.owed {
					if got, err := send(t.Context(), "LOST", ack); outcome(got, err) != "lost" {
						t.Fatalf("the lost line = %q, %v", got, err)
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				switch c.end {
				case "cancel":
					time.AfterFunc(owedTimeout/4, cancel)
				case "hangup":
					time.AfterFunc(owedTimeout/4, hangUp)
				}
				began := time.Now()
				got, err := send(ctx, "SAY", ack)
				if outcome(got, err) != c.want {
					t.Fatalf("SAY read %q (%v), want %q", outcome(got, err), err, c.want)
				}
				// Doubt never adds a wait.
				if len(c.says) > 0 && time.Since(began) >= owedTimeout {
					t.Fatalf("an answered line waited %s", time.Since(began))
				}
				if c.owed && c.want == "lost" && len(c.says) > 0 && !strings.Contains(err.Error(), c.says[0]) {
					t.Fatalf("a doubted refusal does not quote %q: %v", c.says[0], err)
				}
				if c.after != "" {
					if got, err := send(t.Context(), "PROBE", ack); outcome(got, err) != c.after {
						t.Fatalf("PROBE read %q (%v), want %q", outcome(got, err), err, c.after)
					}
				}
			})
		}
	}
}

// What is owed ends with time.
func TestWhatIsOwedEndsWithTime(t *testing.T) {
	t.Parallel()
	for transport, open := range cellCarriers {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			send, _ := open(t, cell{})
			_, _ = send(t.Context(), "LOST", ack)
			time.Sleep(owedExpired)
			if got, err := send(t.Context(), "PROBE", ack); outcome(got, err) != sure {
				t.Fatalf("PROBE read %q (%v), want %q", outcome(got, err), err, sure)
			}
		})
	}
}

// A line ignored twice still owes: its late refusal is not the next
// command's (#4253).
func TestALineIgnoredTwiceStillOwes(t *testing.T) {
	t.Parallel()
	for transport, open := range owedTransports {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			send := open(t, scripted(nil, nil, []string{"-ERR late", "OK"}))
			_, _ = send(t.Context(), "set a", ack)
			_, _ = send(t.Context(), "set a", ack)
			if got, err := send(t.Context(), "set c", ack); outcome(got, err) != "lost" {
				t.Fatalf("set c was charged the earlier refusal: %v", err)
			}
		})
	}
}

// A lost answer adds no wait to what follows, so a read still lands inside a
// command's window (#4253).
func TestALostAnswerAddsNoWait(t *testing.T) {
	t.Parallel()
	for transport, open := range owedTransports {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			send := open(t, scripted(nil, []string{"OK"}, []string{"-ERR no"}))
			_, _ = send(t.Context(), "set a", ack)
			for _, want := range []string{"OK", "lost"} {
				began := time.Now()
				got, err := send(t.Context(), "get", ack)
				if outcome(got, err) != want || time.Since(began) >= owedTimeout/2 {
					t.Fatalf("read %q (%v) after %s, want %q at once", outcome(got, err), err, time.Since(began), want)
				}
			}
		})
	}
}

// An OK in time stays an OK whatever follows it, and is not sent again
// (#4253).
func TestAnOKInTimeIsNeverRefusedLater(t *testing.T) {
	t.Parallel()
	var sent atomic.Int32
	conn := udpAt(t, func(line string, send func(string)) bool {
		if line == "set a" {
			time.AfterFunc(owedTimeout*11/10, func() { send("-ERR a") })
			return false
		}
		sent.Add(1)
		send("OK")
		return false
	})
	_, _ = conn.Exchange(t.Context(), "set a", ack, owedTimeout, 2)
	got, err := conn.Exchange(t.Context(), "set c", ack, owedTimeout, 2)
	if err != nil || got.Line != "OK" || sent.Load() != 1 {
		t.Fatalf("set c = %q, %v after %d sends, want one OK", got.Line, err, sent.Load())
	}
}

// A refusal carrying its request's id is that request's, whatever is owed
// (#4253).
func TestACorrelatedRefusalIsNeverDoubted(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		for {
			_, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			var ask struct{ ID string }
			if json.Unmarshal(b, &ask) == nil && ask.ID != "" {
				_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":"`+ask.ID+`","type":"error"}`))
			}
		}
	}))
	t.Cleanup(srv.Close)
	conn := openWS(t, wsTarget(srv), nil, nil)
	t.Cleanup(func() { _ = conn.Close() })
	// An any-line ask that hears nothing: any frame could answer it late.
	_, _ = conn.Exchange(t.Context(), "subscribe", driver.AnyLine(), owedTimeout)
	req := driver.Request{Body: json.RawMessage(`{"type":"get"}`), Reply: &driver.Reply{Correlate: "id", Error: &driver.Match{Regex: `"type":"error"`}}}
	frame, shape, err := req.Bind()
	if err != nil {
		t.Fatal(err)
	}
	got, err := conn.Exchange(t.Context(), frame, shape, owedTimeout)
	var refused *collection.RefusedError
	if !errors.As(err, &refused) || collection.AnswerLost(err) {
		t.Fatalf("answer = %q, %v, want a certain refusal", got, err)
	}
}

// A slow udp component is sent a poll again and answers both, inside the
// timeout. The second answer is not the next command's (#4253).
func TestASecondUDPAnswerDecidesNoCommand(t *testing.T) {
	t.Parallel()
	// 1.8, 2.5 and 3.2 s of a 5 s timeout.
	for _, percent := range []time.Duration{36, 50, 64} {
		delay := owedTimeout * percent / 100
		t.Run(delay.String(), func(t *testing.T) {
			t.Parallel()
			conn := udpAt(t, func(line string, send func(string)) bool {
				answer := "OK"
				if line == "GET" {
					answer = "-ERR no such thing"
				}
				time.AfterFunc(delay, func() { send(answer) })
				return false
			})
			_, _ = conn.Exchange(t.Context(), "GET", ack, owedTimeout, 2)
			for range 2 {
				// A command is sent once.
				got, err := conn.Exchange(t.Context(), "SET", ack, owedTimeout, 0)
				if out := outcome(got.Line, err); out != "lost" && out != "OK" {
					t.Fatalf("SET read %q (%v), want it left to the reading", out, err)
				}
			}
		})
	}
}

// The udp row of the rule: a line sent more than once may be answered more
// than once, so one is owed whatever came back.
func TestEveryCellOfAResentUDPLine(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ says, want string }{
		"success":       {"OK", "OK"},
		"refusal":       {"-ERR no", "lost"}, // an earlier send may have run
		"terminal line": {"-ERR LOCKED", "lost terminal"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var says atomic.Int32
			conn := udpAt(t, func(line string, send func(string)) bool {
				switch {
				case line == "PROBE":
					send("-ERR next")
				case says.Add(1) > 1: // the first datagram is lost
					send(c.says)
				}
				return false
			})
			got, err := conn.Exchange(t.Context(), "SAY", ack, owedTimeout, 1)
			if out := outcome(got.Line, err); out != c.want {
				t.Fatalf("SAY read %q (%v), want %q", out, err, c.want)
			}
			var refused *collection.RefusedError
			if errors.As(err, &refused) && refused.Earlier {
				t.Fatalf("nothing was owed before SAY, yet its refusal is doubted: %v", err)
			}
			probe, err := conn.Exchange(t.Context(), "PROBE", ack, owedTimeout, 0)
			if out := outcome(probe.Line, err); out != unsure {
				t.Fatalf("PROBE read %q (%v), want %q", out, err, unsure)
			}
		})
	}
}
