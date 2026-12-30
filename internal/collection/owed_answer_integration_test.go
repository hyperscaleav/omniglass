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
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/driver"
)

// A component handles one line at a time and may be slow to answer. An answer
// that does not name its line, arriving after that line's exchange gave up,
// must never be charged to the next one (#4253).

// A late answer is one the component sends only when a later line reaches it.
// The one case that needs an answer to land between an exchange's two timeouts
// is timed, with half a timeout to spare on each side.
const owedTimeout = 2 * time.Second

// owedExpired outlasts a debt, which lasts two timeouts (owedWindow).
const owedExpired = 3 * owedTimeout

// turn is one line the outpost sends: what the component answers, how late, and what the exchange must read.
type turn struct {
	shape  *driver.Reply
	answer string        // empty: the component says nothing
	late   int           // send the answer when the line this many turns on arrives
	wait   time.Duration // a pause before sending
	after  time.Duration // send the answer this long after the line arrives
	want   string        // the answer; "lost"; "refused: <line>"; "" for any
}

var (
	ack   = &driver.Reply{Prefix: "OK", Error: &driver.Match{Prefix: "-ERR"}}
	power = &driver.Reply{Prefix: "PWR=", Error: &driver.Match{Prefix: "-ERR"}}
)

var owedCases = map[string][]turn{
	"a late refusal, then a command that ran": {
		{shape: ack, answer: "-ERR busy", late: 1, want: "lost"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a late success, then a refused command": {
		{shape: ack, answer: "OK", late: 1, want: "lost"},
		{shape: ack, answer: "-ERR no", want: "refused: -ERR no"},
	},
	"two timeouts in a row": {
		{shape: ack, answer: "-ERR one", late: 2, want: "lost"},
		{shape: ack, answer: "-ERR two", late: 1, want: "lost"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a poll in between": {
		{shape: ack, answer: "-ERR busy", late: 1, want: "lost"},
		{shape: power, answer: "PWR=on", want: "PWR=on"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a late reading is not the next poll's": {
		{shape: power, answer: "PWR=old", late: 1, want: "lost"},
		{shape: power, answer: "PWR=new", want: "PWR=new"},
	},
	"only the late refusal arrives": {
		{shape: ack, answer: "-ERR busy", late: 1, want: "lost"},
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
		{shape: ack, answer: "-ERR no", wait: owedExpired, want: "refused: -ERR no"},
	},
	// A line with no reply shape takes the first answer, late or its own,
	// and what it may still be owed is not charged to the next.
	"a line with no shape after a late answer": {
		{shape: ack, answer: "OK", late: 1, want: "lost"},
		{answer: "OK", want: "OK"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a late answer to a line with no shape's neighbour": {
		{shape: ack, answer: "-ERR busy", late: 1, want: "lost"},
		{answer: "-ERR mine", want: "-ERR busy"},
		{shape: ack, answer: "OK", want: "OK"},
	},
	"a line with no shape after a lost answer": {
		{shape: ack, want: "lost"},
		{answer: "OK", want: "OK"},
	},
	"a refusal long after a silent command": {
		{shape: ack, want: "lost"},
		{shape: ack, answer: "-ERR no", wait: owedExpired, want: "refused: -ERR no"},
	},
}

// component answers the lines one connection sends it.
type component func(lines <-chan string, send func(string))

// The chain of a component that is always a little late: each answer lands
// after the outpost gave up, while the next line waits. No line reads
// another's answer.
func init() {
	late := owedTimeout * 3 / 2
	turns := []turn{}
	for i, answer := range []string{"OK 0", "-ERR 1", "-ERR 2", "OK 3", "OK 4", "-ERR 5", "OK 6", "OK 7"} {
		want := answer
		if i%2 == 0 {
			want = "lost" // nothing is owed before it, so it waits one timeout
		} else if strings.HasPrefix(answer, "-ERR") {
			want = "refused: " + answer
		}
		turns = append(turns, turn{shape: ack, answer: answer, after: late, want: want})
	}
	owedCases["a component that is always a little late"] = turns
}

type exchange func(ctx context.Context, line string, shape *driver.Reply) (string, error)

// serve answers lines one at a time and in order from the script, keyed by
// the line: what it still owes goes out before the line just read is answered.
func serve(turns []turn, lines <-chan string, send func(string)) {
	var mu sync.Mutex
	write := send
	send = func(s string) { mu.Lock(); defer mu.Unlock(); write(s) }
	var owed []int
	for line := range lines {
		i := int(line[len(line)-1] - '0')
		for len(owed) > 0 && owed[0]+turns[owed[0]].late <= i {
			send(turns[owed[0]].answer)
			owed = owed[1:]
		}
		switch {
		case turns[i].after > 0:
			answer := turns[i].answer
			time.AfterFunc(turns[i].after, func() { send(answer) })
		case turns[i].late > 0:
			owed = append(owed, i)
		case turns[i].answer != "":
			send(turns[i].answer)
		}
	}
}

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

func TestALateAnswerIsNotChargedToTheNextLine(t *testing.T) {
	t.Parallel()
	for transport, open := range owedTransports {
		for name, turns := range owedCases {
			t.Run(transport+"/"+name, func(t *testing.T) {
				t.Parallel()
				send := open(t, func(lines <-chan string, write func(string)) { serve(turns, lines, write) })
				for i, step := range turns {
					time.Sleep(step.wait)
					got, err := send(t.Context(), "LINE "+string(rune('0'+i)), step.shape)
					if got = outcome(got, err); got != step.want {
						t.Fatalf("line %d read %q (%v), want %q", i, got, err, step.want)
					}
				}
			})
		}
	}
}

// TestALostUDPExchangeWithRetriesStopsCosting (#4253): each send of a lost
// exchange is owed, but holding their like must not owe them again, or every
// later exchange waits its whole timeout for as long as they keep coming.
func TestALostUDPExchangeWithRetriesStopsCosting(t *testing.T) {
	t.Parallel()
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
			if !strings.HasPrefix(string(buf[:n]), "LOST") {
				_, _ = pc.WriteTo([]byte("OK"), from)
			}
		}
	}()
	c, err := collection.ListenDatagram(collection.DatagramConfig{Target: pc.LocalAddr().String()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	const timeout = 600 * time.Millisecond
	if _, err := c.Exchange(t.Context(), "LOST", ack, timeout, 2); !collection.AnswerLost(err) {
		t.Fatalf("the lost exchange = %v", err)
	}
	var ans collection.DatagramAnswer
	for range 5 {
		if ans, err = c.Exchange(t.Context(), "GET", ack, timeout, 2); err != nil || ans.Line != "OK" {
			t.Fatalf("a prompt answer = %q, %v", ans.Line, err)
		}
	}
	// An exchange still paying debts sends every retry before it takes what
	// it held.
	if ans.Attempts == 3 {
		t.Fatal("the fifth exchange after the loss still waited its whole timeout")
	}
}

func outcome(got string, err error) string {
	var refused *collection.RefusedError
	switch {
	case errors.As(err, &refused):
		return "refused: " + refused.Line
	case collection.AnswerLost(err):
		return "lost"
	case err != nil:
		return err.Error()
	}
	return got
}

// byWord answers each line by what it says: POLL and LOST get nothing, SET is
// refused at once, anything else succeeds.
func byWord(lines <-chan string, send func(string)) {
	for line := range lines {
		switch {
		case strings.HasPrefix(line, "SET"):
			send("-ERR busy")
		case !strings.HasPrefix(line, "POLL") && !strings.HasPrefix(line, "LOST"):
			send("OK")
		}
	}
}

// unsure fails unless the exchange was left open with the component's words.
func unsure(t *testing.T, got string, err error) {
	t.Helper()
	if outcome(got, err) != "lost" || !strings.Contains(err.Error(), "-ERR busy") || strings.Contains(err.Error(), "got no answer") {
		t.Fatalf("a refusal that may be an earlier line's = %q, %v; want it unanswered, saying -ERR busy", got, err)
	}
}

// A poll the component never answers costs one command its certainty, not
// every one after it (#4253).
func TestASilentPollDoesNotHideRefusals(t *testing.T) {
	t.Parallel()
	for transport, open := range owedTransports {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			send := open(t, byWord)
			poll := func() {
				if got, err := send(t.Context(), "POLL", ack); outcome(got, err) != "lost" {
					t.Fatalf("the silent poll = %q, %v", got, err)
				}
			}
			refused := func() {
				if got, err := send(t.Context(), "SET", ack); outcome(got, err) != "refused: -ERR busy" {
					t.Fatalf("a refused command beside a silent poll = %q, %v", got, err)
				}
			}
			poll()
			got, err := send(t.Context(), "SET", ack)
			unsure(t, got, err)
			poll()
			refused()
			poll()
			refused()
			refused()
		})
	}
}

// One lost answer slows the next exchange, and none after it (#4253).
func TestALostAnswerCostsOneExchange(t *testing.T) {
	t.Parallel()
	for transport, open := range owedTransports {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			send := open(t, byWord)
			if got, err := send(t.Context(), "LOST", ack); outcome(got, err) != "lost" {
				t.Fatalf("the lost exchange = %q, %v", got, err)
			}
			for i := range 5 {
				sent := time.Now()
				if got, err := send(t.Context(), "GET", ack); outcome(got, err) != "OK" {
					t.Fatalf("poll %d = %q, %v", i, got, err)
				}
				// An exchange still holding a line waits out its timeout.
				if took := time.Since(sent); i > 0 && took >= owedTimeout {
					t.Fatalf("poll %d after a lost answer took %s", i, took)
				}
			}
		})
	}
}

// A refusal just after a lost answer may be either line's; the next is certain.
func TestARefusalAfterALostAnswer(t *testing.T) {
	t.Parallel()
	for transport, open := range owedTransports {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			send := open(t, byWord)
			if got, err := send(t.Context(), "LOST", ack); outcome(got, err) != "lost" {
				t.Fatalf("the lost exchange = %q, %v", got, err)
			}
			got, err := send(t.Context(), "SET", ack)
			unsure(t, got, err)
			if got, err := send(t.Context(), "SET", ack); outcome(got, err) != "refused: -ERR busy" {
				t.Fatalf("the next refusal = %q, %v", got, err)
			}
		})
	}
}

// A re-sent command draws one refusal per send, which proves nothing about the
// silent poll whose debt the first paid off.
func TestASilentPollIsStillLearnedBesideResends(t *testing.T) {
	t.Parallel()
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
			if strings.HasPrefix(string(buf[:n]), "SET") {
				_, _ = pc.WriteTo([]byte("-ERR busy"), from)
			}
		}
	}()
	c, err := collection.ListenDatagram(collection.DatagramConfig{Target: pc.LocalAddr().String()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	send := func(line string) (string, error) {
		ans, err := c.Exchange(t.Context(), line, ack, owedTimeout, 2)
		return ans.Line, err
	}
	refused := func() {
		if got, err := send("SET"); outcome(got, err) != "refused: -ERR busy" {
			t.Fatalf("a refused command beside a silent poll = %q, %v", got, err)
		}
	}
	poll := func() {
		if got, err := send("POLL"); outcome(got, err) != "lost" {
			t.Fatalf("the silent poll = %q, %v", got, err)
		}
	}
	poll()
	got, err := send("SET")
	unsure(t, got, err)
	for range 2 {
		poll()
		refused()
	}
}

// scripted answers the nth line it reads with says[n].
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

// A line that answers again after one silence is owed again the next time it
// is late, so its late refusal is not charged to the line behind it (#4253).
func TestALineThatAnswersAgainIsOwedAgain(t *testing.T) {
	t.Parallel()
	anyLine := driver.AnyLine()
	type step struct {
		line  string
		shape *driver.Reply
		want  string
	}
	for name, c := range map[string]struct {
		says  [][]string
		steps []step
	}{
		"any line shape": {
			says:  [][]string{nil, {"OK"}, nil, {"-ERR late", "OK"}},
			steps: []step{{"POLL", anyLine, "lost"}, {"POLL", anyLine, "OK"}, {"POLL", anyLine, "lost"}, {"SET", ack, "OK"}},
		},
		// Its late answer does not fit the waiting line, so it is its own.
		"a late answer of another shape": {
			says:  [][]string{nil, {"PWR=1", "OK"}, nil, {"-ERR late", "OK"}},
			steps: []step{{"POLL", power, "lost"}, {"SET", ack, "OK"}, {"POLL", power, "lost"}, {"SET", ack, "OK"}},
		},
		// A held refusal shows the component does answer this line.
		"a held refusal": {
			says:  [][]string{nil, nil, {"-ERR either"}, nil, {"-ERR late", "OK"}},
			steps: []step{{"SET", ack, "lost"}, {"POLL", ack, "lost"}, {"SET", ack, "lost"}, {"SET", ack, "lost"}, {"GO", ack, "OK"}},
		},
	} {
		for transport, open := range owedTransports {
			t.Run(name+"/"+transport, func(t *testing.T) {
				t.Parallel()
				send := open(t, scripted(c.says...))
				for i, st := range c.steps {
					if got, err := send(t.Context(), st.line, st.shape); outcome(got, err) != st.want {
						t.Fatalf("line %d %s read %q (%v), want %q", i, st.line, outcome(got, err), err, st.want)
					}
				}
			})
		}
	}
}

// A held answer is timed to when it arrived, not to the end of the wait for
// another.
func TestAHeldUDPAnswerIsTimedToItsArrival(t *testing.T) {
	t.Parallel()
	send := udpComponent(t, byWord, nil)
	_, _ = send("LOST")
	ans, err := send("GET")
	if err != nil || ans.Line != "OK" {
		t.Fatalf("a prompt answer = %q, %v", ans.Line, err)
	}
	if ans.RTT >= owedTimeout {
		t.Fatalf("RTT = %s, want the time the answer took", ans.RTT)
	}
}

// An answer carrying its request's id is that request's, whatever is owed
// (#4253).
func TestACorrelatedAnswerPaysNoDebt(t *testing.T) {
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
				_ = c.WriteMessage(websocket.TextMessage, []byte(`{"id":"`+ask.ID+`","ok":true}`))
			}
		}
	}))
	t.Cleanup(srv.Close)
	conn := openWS(t, wsTarget(srv), nil, nil)
	t.Cleanup(func() { _ = conn.Close() })
	// An any-line ask that hears nothing: any frame could answer it late.
	_, _ = conn.Exchange(t.Context(), "subscribe", driver.AnyLine(), owedTimeout)
	req := driver.Request{Body: json.RawMessage(`{"type":"get"}`), Reply: &driver.Reply{Correlate: "id"}}
	frame, shape, err := req.Bind()
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	got, err := conn.Exchange(t.Context(), frame, shape, owedTimeout)
	if err != nil || !strings.Contains(got, `"ok":true`) {
		t.Fatalf("answer = %q, %v", got, err)
	}
	if took := time.Since(began); took >= owedTimeout {
		t.Fatalf("its own answer was held for %s", took)
	}
}
