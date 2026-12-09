package bus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/platformmetric"
)

// deadlineLagStore records the deadline each evaluation-lag read was given and
// then fails the read, as a database that went silent would once its bound ran out.
type deadlineLagStore struct {
	ages, lags *time.Time
}

func (s *deadlineLagStore) OldestDueMarkAges(ctx context.Context) (map[string]time.Duration, error) {
	if d, ok := ctx.Deadline(); ok {
		s.ages = &d
	}
	return nil, errors.New("silent database")
}

func (s *deadlineLagStore) PartitionPassLags(ctx context.Context) (map[int]time.Duration, error) {
	if d, ok := ctx.Deadline(); ok {
		s.lags = &d
	}
	return nil, errors.New("silent database")
}

// TestEvalLagSampleBoundsEachRead proves the evaluation-lag sampler gives each
// of its two reads a deadline of its own, even on a reporter context with none,
// so a database that stops answering costs only those gauges for the window
// and never stalls the reporter (#3249).
func TestEvalLagSampleBoundsEachRead(t *testing.T) {
	st := &deadlineLagStore{}
	start := time.Now()
	evalLagSample(context.Background(), st, pipelineMetrics{platformmetric.NewRecorder(time.Now)})
	for name, d := range map[string]*time.Time{"OldestDueMarkAges": st.ages, "PartitionPassLags": st.lags} {
		if d == nil {
			t.Fatalf("%s ran with no deadline", name)
		}
		if d.Sub(start) > evalLagReadTimeout+time.Second {
			t.Fatalf("%s deadline %v past the %v bound", name, d.Sub(start), evalLagReadTimeout)
		}
	}
}
