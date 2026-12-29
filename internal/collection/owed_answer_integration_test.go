package collection_test

import (
	"bufio"
	"context"
	"errors"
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

// A component handles one line at a time and may be slow to answer. An answer
// that does not name its line, arriving after that line's exchange gave up,
// must never be charged to the next one (#4253).

const owedTimeout = 400 * time.Millisecond

// turn is one line the outpost sends: what the component answers, how long it
// takes, and what the exchange must read.
type turn struct {
	shape  *driver.Reply
	answer string // empty: the component says nothing
	after  time.Duration
	wait   time.Duration // a pause before sending
	want   string        // the answer; "lost"; "refused: <line>"; "" for any
}

var (
	ack   = &driver.Reply{Prefix: "OK", Error: &driver.Match{Prefix: "-ERR"}}
	power = &driver.Reply{Prefix: "PWR=", Error: &driver.Match{Prefix: "-ERR"}}
)

var owedCases = map[string][]turn{
	"a late refusal, then a command that ran": {
		{shape: ack, answer: "-ERR busy", after: 550 * time.Millisecond, want: "lost"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a late success, then a refused command": {
		{shape: ack, answer: "OK", after: 550 * time.Millisecond, want: "lost"},
		{shape: ack, answer: "-ERR no", want: "refused: -ERR no"},
	},
	"two timeouts in a row": {
		{shape: ack, answer: "-ERR one", after: 900 * time.Millisecond, want: "lost"},
		{shape: ack, answer: "-ERR two", after: 50 * time.Millisecond, want: "lost"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a poll in between": {
		{shape: ack, answer: "-ERR busy", after: 550 * time.Millisecond, want: "lost"},
		{shape: power, answer: "PWR=on", want: "PWR=on"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a late reading is not the next poll's": {
		{shape: power, answer: "PWR=old", after: 550 * time.Millisecond, want: "lost"},
		{shape: power, answer: "PWR=new", want: "PWR=new"},
	},
	"only the late refusal arrives": {
		{shape: ack, answer: "-ERR busy", after: 550 * time.Millisecond, want: "lost"},
		{shape: ack, want: "lost"},
	},
	"an unshaped ask keeps its own answer": {
		{shape: ack, want: "lost"},
		{shape: nil, answer: "OK", want: "OK"},
	},
	// The first answer never comes (a lost datagram): the next exchange
	// still reads its own, and the one after is clean.
	"a lost answer does not cost the next": {
		{shape: ack, want: "lost"},
		{shape: ack, answer: "OK", want: "OK"},
		{shape: ack, answer: "-ERR no", wait: time.Second, want: "refused: -ERR no"},
	},
	// A line with no reply shape takes the first answer, late or its own,
	// and what it may still be owed is not charged to the next.
	"a line with no shape after a late answer": {
		{shape: ack, answer: "OK", after: 550 * time.Millisecond, want: "lost"},
		{answer: "OK", want: "OK"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a late answer to a line with no shape's neighbour": {
		{shape: ack, answer: "-ERR busy", after: 550 * time.Millisecond, want: "lost"},
		{answer: "-ERR mine", after: 100 * time.Millisecond, want: "-ERR busy"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a line with no shape after a lost answer": {
		{shape: ack, want: "lost"},
		{answer: "OK", want: "OK"},
	},
	"a refusal long after a silent command": {
		{shape: ack, want: "lost"},
		{shape: ack, answer: "-ERR no", wait: time.Second, want: "refused: -ERR no"},
	},
}

type exchange func(ctx context.Context, line string, shape *driver.Reply) (string, error)

// serve answers lines one at a time from the script, keyed by the line.
func serve(turns []turn, lines <-chan string, send func(string)) {
	for line := range lines {
		i := int(line[len(line)-1] - '0')
		time.Sleep(turns[i].after)
		if turns[i].answer != "" {
			send(turns[i].answer)
		}
	}
}

func lineComponent(t *testing.T, turns []turn) string {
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
		go serve(turns, lines, func(s string) { _, _ = c.Write([]byte(s + "\r\n")) })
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

var owedTransports = map[string]func(t *testing.T, turns []turn) exchange{
	"tcp": func(t *testing.T, turns []turn) exchange {
		return held(t, collection.NewLineSessionDialer(), lineComponent(t, turns))
	},
	"telnet": func(t *testing.T, turns []turn) exchange {
		return held(t, collection.NewTelnetSessionDialer(), lineComponent(t, turns))
	},
	"udp": func(t *testing.T, turns []turn) exchange {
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
					go serve(turns, lines, func(s string) { _, _ = pc.WriteTo([]byte(s), from) })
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
	"websocket": func(t *testing.T, turns []turn) exchange {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			lines := make(chan string, 16)
			go serve(turns, lines, func(s string) { _ = c.WriteMessage(websocket.TextMessage, []byte(s)) })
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

func TestALateAnswerIsNotChargedToTheNextLine(t *testing.T) {
	t.Parallel()
	for transport, open := range owedTransports {
		for name, turns := range owedCases {
			t.Run(transport+"/"+name, func(t *testing.T) {
				t.Parallel()
				send := open(t, turns)
				for i, step := range turns {
					time.Sleep(step.wait)
					got, err := send(t.Context(), "LINE "+string(rune('0'+i)), step.shape)
					var refused *collection.RefusedError
					switch {
					case errors.As(err, &refused):
						got = "refused: " + refused.Line
					case collection.AnswerLost(err):
						got = "lost"
					case err != nil:
						got = err.Error()
					}
					if got != step.want {
						t.Fatalf("line %d read %q (%v), want %q", i, got, err, step.want)
					}
				}
			})
		}
	}
}
