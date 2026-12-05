package bus

import "testing"

// The calc drain's workers (#3202): the asked number, else the default,
// held under the database pool less one connection like the worklist's, and
// never under one.
func TestCalcWorkers(t *testing.T) {
	for _, c := range []struct{ want, db, got int }{
		{0, 0, DefaultCalcWorkers},
		{0, 50, DefaultCalcWorkers},
		{6, 50, 6},
		{6, 4, 3},
		{0, 2, 1},
		{0, 1, 1},
		{-3, 0, DefaultCalcWorkers},
	} {
		if got := calcWorkers(c.want, c.db); got != c.got {
			t.Errorf("calcWorkers(%d, %d) = %d, want %d", c.want, c.db, got, c.got)
		}
	}
}
