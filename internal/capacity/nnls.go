package capacity

import "math"

// nnlsIterations bounds the outer loop of nonNegativeLeastSquares. The cost
// fits have three columns, so a handful of steps settles them; the bound only
// stops a degenerate problem from cycling.
const nnlsIterations = 200

// nonNegativeLeastSquares finds the coefficients c >= 0 that make x*c closest
// to y in least squares (Lawson and Hanson's active-set method). The capacity
// model fits costs with it because a cost below zero means nothing: a term the
// data cannot price stays at 0 instead of going negative to offset another.
//
// It returns one coefficient per column of x, or none when x has no rows.
func nonNegativeLeastSquares(x [][]float64, y []float64) []float64 {
	if len(x) == 0 {
		return nil
	}
	n := len(x[0])
	c := make([]float64, n)
	free := make([]bool, n)
	for range nnlsIterations {
		g := gradient(x, y, c)
		next, best := -1, 1e-10
		for j := range n {
			if !free[j] && g[j] > best {
				next, best = j, g[j]
			}
		}
		if next < 0 {
			break
		}
		free[next] = true
		c = refitFree(x, y, c, free)
	}
	return c
}

// refitFree solves the plain least-squares problem on the free columns and
// moves c toward that answer, freezing at 0 any column that would go
// negative, until the answer on the free columns is all positive. It updates
// free in place and returns the new c.
func refitFree(x [][]float64, y []float64, c []float64, free []bool) []float64 {
	for {
		cols := freeColumns(free)
		s := make([]float64, len(c))
		for i, v := range leastSquares(x, y, cols) {
			s[cols[i]] = v
		}
		alpha, clamp := 1.0, false
		for _, j := range cols {
			if s[j] <= 0 {
				clamp = true
				step := 0.0
				if c[j] > s[j] {
					step = c[j] / (c[j] - s[j])
				}
				alpha = math.Min(alpha, step)
			}
		}
		if !clamp {
			return s
		}
		for j := range c {
			c[j] += alpha * (s[j] - c[j])
		}
		for _, j := range cols {
			if c[j] <= 1e-12 {
				free[j], c[j] = false, 0
			}
		}
	}
}

// freeColumns lists the indexes set in free, in order.
func freeColumns(free []bool) []int {
	var cols []int
	for j, f := range free {
		if f {
			cols = append(cols, j)
		}
	}
	return cols
}

// gradient is x' * (y - x*c): how far the fit would improve per unit of each
// coefficient. A positive entry says raising that coefficient helps.
func gradient(x [][]float64, y, c []float64) []float64 {
	g := make([]float64, len(c))
	for i, row := range x {
		r := y[i]
		for j, v := range row {
			r -= v * c[j]
		}
		for j, v := range row {
			g[j] += v * r
		}
	}
	return g
}

// leastSquares solves the plain least-squares problem on the given columns of
// x through the normal equations, with a ridge of 1e-12 of each diagonal so a
// column of zeros does not make the system singular. It returns one value per
// listed column.
func leastSquares(x [][]float64, y []float64, cols []int) []float64 {
	k := len(cols)
	m := make([][]float64, k)
	for a, ca := range cols {
		m[a] = make([]float64, k+1)
		for b, cb := range cols {
			for _, row := range x {
				m[a][b] += row[ca] * row[cb]
			}
		}
		for i, row := range x {
			m[a][k] += row[ca] * y[i]
		}
		m[a][a] += 1e-12 * (1 + m[a][a])
	}
	return solveAugmented(m)
}

// solveAugmented solves the square system held as an augmented matrix
// [A | b] by Gauss-Jordan elimination with partial pivoting, in place. A
// column with no usable pivot gets 0.
func solveAugmented(m [][]float64) []float64 {
	k := len(m)
	for c := range k {
		p := c
		for r := c + 1; r < k; r++ {
			if math.Abs(m[r][c]) > math.Abs(m[p][c]) {
				p = r
			}
		}
		m[c], m[p] = m[p], m[c]
		if math.Abs(m[c][c]) < 1e-300 {
			continue
		}
		for r := range k {
			if r == c {
				continue
			}
			f := m[r][c] / m[c][c]
			for cc := c; cc <= k; cc++ {
				m[r][cc] -= f * m[c][cc]
			}
		}
	}
	out := make([]float64, k)
	for i := range k {
		if math.Abs(m[i][i]) > 1e-300 {
			out[i] = m[i][k] / m[i][i]
		}
	}
	return out
}
