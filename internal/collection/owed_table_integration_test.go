package collection_test

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// One row per cell of the rule at the top of owed.go.
type owedCell struct {
	name  string
	owing bool     // a line that heard nothing is still owed an answer
	says  []string // what the component sends while the exchange waits
	end   string   // "": the lines or the quiet; "hangup"; "cancel"
	want  string   // the answer; "refused: <line>"; "lost"; "terminal"
	// next is what a refusal just after reads: certain when nothing is owed.
	next string
}

const (
	certain = "refused: -ERR next"
	unsureN = "lost"
)

var owedCells = []owedCell{
	{name: "clean, success", says: []string{"OK"}, want: "OK", next: certain},
	{name: "clean, refusal", says: []string{"-ERR no"}, want: "refused: -ERR no", next: certain},
	{name: "clean, quiet", want: "lost", next: unsureN},
	{name: "clean, hang-up", end: "hangup", want: "lost"},
	{name: "clean, cancel", end: "cancel", want: "lost", next: unsureN},

	{name: "owing, quiet", owing: true, want: "lost", next: unsureN},
	{name: "owing, hang-up", owing: true, end: "hangup", want: "lost"},
	{name: "owing, cancel", owing: true, end: "cancel", want: "lost", next: unsureN},

	{name: "held success, second line", owing: true, says: []string{"-ERR old", "OK"}, want: "OK", next: certain},
	{name: "held refusal, second line", owing: true, says: []string{"OK", "-ERR no"}, want: "refused: -ERR no", next: certain},
	{name: "held success, quiet", owing: true, says: []string{"OK"}, want: "OK", next: certain},
	{name: "held refusal, quiet", owing: true, says: []string{"-ERR no"}, want: "lost", next: certain},
	{name: "held success, hang-up", owing: true, says: []string{"OK"}, end: "hangup", want: "OK"},
	{name: "held refusal, hang-up", owing: true, says: []string{"-ERR no"}, end: "hangup", want: "lost"},
	{name: "held success, cancel", owing: true, says: []string{"OK"}, end: "cancel", want: "OK", next: unsureN},
	{name: "held refusal, cancel", owing: true, says: []string{"-ERR no"}, end: "cancel", want: "lost", next: unsureN},

	{name: "held terminal, second line", owing: true, says: []string{"-ERR LOCKED", "OK"}, want: "terminal"},
	{name: "held terminal, quiet", owing: true, says: []string{"-ERR LOCKED"}, want: "terminal"},
	{name: "held terminal, hang-up", owing: true, says: []string{"-ERR LOCKED"}, end: "hangup", want: "terminal"},
	{name: "held terminal, cancel", owing: true, says: []string{"-ERR LOCKED"}, end: "cancel", want: "terminal"},
}

// cellAnswer is the component's part: LOST is ignored, PROBE is refused and
// SAY draws the cell's lines, after which the connection may end.
func cellAnswer(cell owedCell, line string, send func(string)) (hangUp bool) {
	switch line {
	case "PROBE":
		send("-ERR next")
	case "SAY":
		for _, s := range cell.says {
			send(s)
		}
		return cell.end == "hangup"
	}
	return false
}

type cellCarrier func(t *testing.T, cell owedCell) (exchange, func())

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
	return func(t *testing.T, cell owedCell) (exchange, func()) {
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
			defer func() { _ = c.Close() }()
			sc := bufio.NewScanner(c)
			for sc.Scan() {
				if cellAnswer(cell, strings.TrimSpace(sc.Text()), func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }) {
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
	"websocket": func(t *testing.T, cell owedCell) (exchange, func()) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
			for {
				_, b, err := c.ReadMessage()
				if err != nil || cellAnswer(cell, string(b), func(s string) { _ = c.WriteMessage(websocket.TextMessage, []byte(s)) }) {
					return
				}
			}
		}))
		t.Cleanup(srv.Close)
		return sessionCarrier(t, wsTarget(srv), collection.WebSocketDialer{Ping: 200 * time.Millisecond},
			&collection.SessionAuth{HTTP: &collection.HTTPStreamAuth{Request: driver.Request{Path: "/ws"}}})
	},
	// udp has no connection to hang up: its socket closes under the exchange.
	"udp": func(t *testing.T, cell owedCell) (exchange, func()) {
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
				cellAnswer(cell, strings.TrimSpace(string(buf[:n])), func(s string) { _, _ = pc.WriteTo([]byte(s), from) })
			}
		}()
		c, err := collection.ListenDatagram(collection.DatagramConfig{Target: pc.LocalAddr().String(), Terminal: lockedOut})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return func(ctx context.Context, line string, shape *driver.Reply) (string, error) {
			ans, err := c.Exchange(ctx, line, shape, owedTimeout, 0)
			return ans.Line, err
		}, func() { _ = c.Close() }
	},
}

func TestEveryCellOfTheOwedAnswerRule(t *testing.T) {
	t.Parallel()
	read := func(got string, err error) string {
		if _, ok := collection.AsTerminal(err); ok && collection.AnswerLost(err) {
			return "terminal"
		}
		return outcome(got, err)
	}
	for transport, open := range cellCarriers {
		for _, cell := range owedCells {
			t.Run(transport+"/"+cell.name, func(t *testing.T) {
				t.Parallel()
				send, hangUp := open(t, cell)
				if cell.owing {
					if got, err := send(t.Context(), "LOST", ack); read(got, err) != "lost" {
						t.Fatalf("the lost line = %q, %v", got, err)
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				switch cell.end {
				case "cancel":
					time.AfterFunc(owedTimeout/4, cancel)
				case "hangup":
					time.AfterFunc(owedTimeout/4, hangUp)
				}
				got, err := send(ctx, "SAY", ack)
				if read(got, err) != cell.want {
					t.Fatalf("SAY read %q (%v), want %q", read(got, err), err, cell.want)
				}
				if cell.want == "lost" && len(cell.says) > 0 && !strings.Contains(err.Error(), cell.says[0]) {
					t.Fatalf("an unsure answer does not quote %q: %v", cell.says[0], err)
				}
				if cell.next != "" {
					if got, err := send(t.Context(), "PROBE", ack); read(got, err) != cell.next {
						t.Fatalf("PROBE read %q (%v), want %q", read(got, err), err, cell.next)
					}
				}
			})
		}
	}
}
