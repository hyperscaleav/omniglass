package storage

import "testing"

// A batch's receipt keeps its publisher apart (#3513): the push lane's carries
// no outpost, an outpost's its name, and the server's own collection engine the
// server token, so the delivery read never merges the engine's boot with the
// push lane's.
func TestReceiptOutpostKeepsTheServerApartFromThePushLane(t *testing.T) {
	t.Parallel()
	if got := receiptOutpost(""); got != nil {
		t.Errorf("a push batch's receipt outpost = %q, want none", *got)
	}
	if got := receiptOutpost(ServerToken); got == nil || *got != ServerToken {
		t.Errorf("the server's receipt outpost = %v, want %q", got, ServerToken)
	}
	if got := receiptOutpost("edge-a"); got == nil || *got != "edge-a" {
		t.Errorf("an outpost's receipt outpost = %v, want its name", got)
	}
}
