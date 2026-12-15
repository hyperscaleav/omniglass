package perfab

import "math"

// tQuantile is the t value that a Student t variable with df degrees of
// freedom stays below with probability p (0.5 < p < 1), found by bisection on
// the distribution's own function. df may be fractional (Welch's).
func tQuantile(p, df float64) float64 {
	lo, hi := 0.0, 1.0
	for tCDF(hi, df) < p && hi < 1e12 {
		hi *= 2
	}
	for i := 0; i < 200; i++ {
		mid := (lo + hi) / 2
		if tCDF(mid, df) < p {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// tCDF is P(T <= t) for t >= 0.
func tCDF(t, df float64) float64 {
	x := df / (df + t*t)
	return 1 - 0.5*incBeta(df/2, 0.5, x)
}

// incBeta is the regularized incomplete beta function I_x(a, b), by the
// continued fraction in Numerical Recipes (betacf).
func incBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	front := math.Exp(lab - la - lb + a*math.Log(x) + b*math.Log(1-x))
	if x < (a+1)/(a+b+2) {
		return front * betaCF(a, b, x) / a
	}
	return 1 - front*betaCF(b, a, 1-x)/b
}

func betaCF(a, b, x float64) float64 {
	const tiny = 1e-300
	qab, qap, qam := a+b, a+1, a-1
	c, d := 1.0, 1-qab*x/qap
	if math.Abs(d) < tiny {
		d = tiny
	}
	d = 1 / d
	h := d
	for m := 1; m <= 300; m++ {
		fm := float64(m)
		m2 := 2 * fm
		aa := fm * (b - fm) * x / ((qam + m2) * (a + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		h *= d * c
		aa = -(a + fm) * (qab + fm) * x / ((a + m2) * (qap + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < 3e-16 {
			break
		}
	}
	return h
}

// Confidence is the level of the interval on each difference; ChanceShare
// is the share of figures it flags by chance alone when nothing changed.
const (
	Confidence  = 0.99
	ChanceShare = 1 - Confidence
)

// welchHalfWidth is the half-width of the Confidence interval on the
// difference of two means (Welch's t): the smallest difference this run
// could tell from no change. ok is false with fewer than two repeats on a
// side. Both variances zero gives a half-width of 0.
func welchHalfWidth(s1, s2 Stat) (hw float64, ok bool) {
	if s1.N < 2 || s2.N < 2 {
		return 0, false
	}
	a, b := s1.Var/float64(s1.N), s2.Var/float64(s2.N)
	if a+b == 0 {
		return 0, true
	}
	df := (a + b) * (a + b) / (a*a/float64(s1.N-1) + b*b/float64(s2.N-1))
	return tQuantile(1-(1-Confidence)/2, df) * math.Sqrt(a+b), true
}
