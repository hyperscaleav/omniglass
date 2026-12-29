package outpost

import (
	"net"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/nettest"
)

// TestADeliverySaysWhetherItsAnswerWasLost (#4253): the report tells the
// server a refused connection from a command that went out and drew nothing.
func TestADeliverySaysWhetherItsAnswerWasLost(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		// Take the line, then hang up with no answer.
		_, _ = c.Read(make([]byte, 64))
		_ = c.Close()
	}()
	runner := &collection.Runner{Line: collection.NewLineExchanger()}
	d := collection.CommandDelivery{ID: 1, CommandType: "set-input", Transport: "tcp", Target: l.Addr().String(), Line: "SET INPUT hdmi2"}
	if _, out, lost := executeDelivery(t.Context(), runner, d, nil); out == "" || !lost {
		t.Fatalf("hung up: outcome %q, unanswered %v, want a failure whose answer was lost", out, lost)
	}
	d.Target = nettest.RefusedAddr(t)
	if _, out, lost := executeDelivery(t.Context(), runner, d, nil); out == "" || lost {
		t.Fatalf("refused: outcome %q, unanswered %v, want a failure that never reached the component", out, lost)
	}
}
