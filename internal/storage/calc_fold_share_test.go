package storage

import (
	"math/rand"
	"strconv"
	"testing"
	"time"
)

// TestShareOfFullyHeldIsExactlyOne proves a state held over the whole
// covered span reads exactly 1, whatever the instants (#3296). The held
// seconds come from the database as a float of whole microseconds, the
// covered span from the Go clock; dividing the two floats used to land
// just under 1.
func TestShareOfFullyHeldIsExactlyOne(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(3296))
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 20000; i++ {
		from := base.Add(time.Duration(rng.Int63n(int64(30*24*time.Hour))/1000) * time.Microsecond)
		span := time.Duration(rng.Int63n(int64(48*time.Hour))/1000+1) * time.Microsecond
		end := from.Add(span)
		// The database hands back seconds as text of a decimal, read as a float.
		held, err := strconv.ParseFloat(strconv.FormatFloat(float64(span.Microseconds())/1e6, 'f', 6, 64), 64)
		if err != nil {
			t.Fatal(err)
		}
		// A fold sums a leading part, rolled up hours and a tail, each a float.
		var sum float64
		left := span.Microseconds()
		for left > 0 {
			part := rng.Int63n(left) + 1
			if rng.Intn(3) == 0 {
				part = left
			}
			sum += float64(part) / 1e6
			left -= part
		}
		if i%2 == 0 {
			held = sum
		}
		r := shareOf(&from, held, end, 1)
		if !r.ok || r.value != 1 {
			t.Fatalf("held %v over %v..%v reads %v (ok %v), want exactly 1", held, from, end, r.value, r.ok)
		}
	}
}

// TestShareOfNeverHeldIsExactlyZero proves a state never held reads 0.
func TestShareOfNeverHeldIsExactlyZero(t *testing.T) {
	t.Parallel()
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	r := shareOf(&from, 0, from.Add(37*time.Minute+123456*time.Microsecond), 1)
	if !r.ok || r.value != 0 {
		t.Fatalf("never held reads %v (ok %v), want exactly 0", r.value, r.ok)
	}
}
