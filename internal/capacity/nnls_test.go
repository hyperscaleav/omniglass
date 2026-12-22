package capacity

import (
	"math"
	"testing"
)

func closeTo(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestNonNegativeLeastSquaresFindsAnExactPositiveSolution(t *testing.T) {
	// y = 2*a + 3*b exactly: the plain least-squares answer is already
	// non-negative, so NNLS returns it.
	x := [][]float64{{1, 0}, {0, 1}, {1, 1}, {2, 1}}
	y := []float64{2, 3, 5, 7}
	got := nonNegativeLeastSquares(x, y)
	if len(got) != 2 || !closeTo(got[0], 2, 1e-9) || !closeTo(got[1], 3, 1e-9) {
		t.Fatalf("got %v, want [2 3]", got)
	}
}

func TestNonNegativeLeastSquaresClampsANegativeCoefficientToZero(t *testing.T) {
	// The unconstrained fit is y = 1*a - 1*b (exact). With b held at 0 or
	// above, the best answer is b = 0 and a the least-squares slope on a
	// alone: sum(a*y)/sum(a*a) = (1*0 + 2*1 + 3*2)/(1+4+9) = 8/14.
	x := [][]float64{{1, 1}, {2, 1}, {3, 1}}
	y := []float64{0, 1, 2}
	got := nonNegativeLeastSquares(x, y)
	if !closeTo(got[0], 8.0/14, 1e-9) || got[1] != 0 {
		t.Fatalf("got %v, want [%v 0]", got, 8.0/14)
	}
}

func TestNonNegativeLeastSquaresReturnsZerosWhenEveryCoefficientWouldBeNegative(t *testing.T) {
	x := [][]float64{{1, 2}, {2, 1}}
	y := []float64{-1, -1}
	got := nonNegativeLeastSquares(x, y)
	if got[0] != 0 || got[1] != 0 {
		t.Fatalf("got %v, want [0 0]", got)
	}
}

func TestNonNegativeLeastSquaresDropsTheMiddleOfThreeAndRefitsTheRest(t *testing.T) {
	// y = c0 - c1 + c2 exactly, so the plain fit has c1 = -1. Held at 0
	// or above, c1 = 0 and the other two refit on columns 0 and 2:
	// 3*c0 + 2*c2 = 3 and 2*c0 + 3*c2 = 3, so c0 = c2 = 3/5. At that
	// answer column 1's gradient is -1.4, so c1 stays at 0.
	x := [][]float64{{1, 0, 1}, {1, 1, 0}, {0, 1, 1}, {1, 1, 1}}
	y := []float64{2, 0, 0, 1}
	got := nonNegativeLeastSquares(x, y)
	if !closeTo(got[0], 0.6, 1e-9) || got[1] != 0 || !closeTo(got[2], 0.6, 1e-9) {
		t.Fatalf("got %v, want [0.6 0 0.6]", got)
	}
}

func TestNonNegativeLeastSquaresOfNoRowsIsNoCoefficients(t *testing.T) {
	if got := nonNegativeLeastSquares(nil, nil); len(got) != 0 {
		t.Fatalf("got %v, want none", got)
	}
}
