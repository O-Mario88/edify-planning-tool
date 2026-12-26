// Package evidencestats is the few statistical tests the evidence pages
// report: the Mann-Whitney rank test between two groups of schools, Holm's
// correction over a table of them, and Pearson's correlation. They answer
// what the existing pages' SciPy answers (testdata/golden.py).
package evidencestats

import (
	"math"
	"math/big"
	"slices"
	"strconv"
)

// exactUpTo is the group size up to which, with no ties, the rank test
// counts every arrangement instead of using the normal curve.
const exactUpTo = 8

// Round rounds to places decimals as Python's round does: from the exact
// value, a tie to the even digit.
func Round(x float64, places int) float64 {
	r, err := strconv.ParseFloat(strconv.FormatFloat(x, 'f', places, 64), 64)
	if err != nil {
		return x
	}
	return r
}

// Mean is the mean of the exact sum, rounded once.
func Mean(values []float64) float64 {
	sum := new(big.Rat)
	for _, v := range values {
		sum.Add(sum, new(big.Rat).SetFloat64(v))
	}
	mean, _ := sum.Quo(sum, big.NewRat(int64(len(values)), 1)).Float64()
	return mean
}

// Median is the middle value, or the middle two's mean. It answers false for
// no values.
func Median(values []float64) (float64, bool) {
	n := len(values)
	if n == 0 {
		return 0, false
	}
	v := slices.Sorted(slices.Values(values))
	if n%2 == 1 {
		return v[n/2], true
	}
	return (v[n/2-1] + v[n/2]) / 2, true
}

// MannWhitney is the two-sided p-value that two groups' values come from the
// same distribution; not a number when every value is the same.
func MannWhitney(x, y []float64) float64 {
	n1, n2 := len(x), len(y)
	if n1 == 0 || n2 == 0 {
		return math.NaN()
	}
	type value struct {
		v     float64
		first bool
	}
	all := make([]value, 0, n1+n2)
	for _, v := range x {
		all = append(all, value{v, true})
	}
	for _, v := range y {
		all = append(all, value{v, false})
	}
	slices.SortFunc(all, func(a, b value) int {
		switch {
		case a.v < b.v:
			return -1
		case a.v > b.v:
			return 1
		}
		return 0
	})
	ranks, ties := 0.0, 0.0
	for i := 0; i < len(all); {
		j, mine := i, 0
		for ; j < len(all) && all[j].v == all[i].v; j++ {
			if all[j].first {
				mine++
			}
		}
		ranks += float64(mine) * float64(i+1+j) / 2
		t := float64(j - i)
		ties += t*t*t - t
		i = j
	}
	a, b := float64(n1), float64(n2)
	u := ranks - a*(a+1)/2
	u = max(u, a*b-u)
	if ties == 0 && min(n1, n2) <= exactUpTo {
		return min(1, 2*exactTail(n1, n2, int(math.Round(u))))
	}
	n := a + b
	spread := math.Sqrt(a * b / 12 * (n + 1 - ties/(n*(n-1))))
	if spread == 0 {
		return math.NaN()
	}
	z := (u - a*b/2 - 0.5) / spread
	return min(1, math.Erfc(z/math.Sqrt2))
}

// exactTail is the share of the arrangements of two groups whose U is at
// least u: the coefficients of the Gaussian binomial, counted exactly.
func exactTail(n1, n2, u int) float64 {
	small, large := min(n1, n2), max(n1, n2)
	counts := make([]*big.Int, small*large+1)
	for i := range counts {
		counts[i] = new(big.Int)
	}
	counts[0].SetInt64(1)
	for i := 1; i <= small; i++ {
		for k := len(counts) - 1; k >= large+i; k-- {
			counts[k].Sub(counts[k], counts[k-large-i])
		}
		for k := i; k < len(counts); k++ {
			counts[k].Add(counts[k], counts[k-i])
		}
	}
	tail, all := new(big.Int), new(big.Int)
	for k, c := range counts {
		all.Add(all, c)
		if k >= u {
			tail.Add(tail, c)
		}
	}
	p, _ := new(big.Rat).SetFrac(tail, all).Float64()
	return p
}

// Holm is each p-value corrected for the tests run beside it, in the order
// given: a nil was not a test, and does not count as one.
func Holm(p []*float64) []*float64 {
	order := []int{}
	for i, v := range p {
		if v != nil {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int {
		switch {
		case *p[a] < *p[b]:
			return -1
		case *p[a] > *p[b]:
			return 1
		}
		return 0
	})
	out := make([]*float64, len(p))
	running := 0.0
	for rank, i := range order {
		running = max(running, min(1, float64(len(order)-rank)**p[i]))
		v := Round(running, 4)
		out[i] = &v
	}
	return out
}

// Pearson is the correlation of two equally long samples and its two-sided
// p-value; ok is false when one of them does not vary.
func Pearson(x, y []float64) (r, p float64, ok bool) {
	n := len(x)
	if n < 3 || n != len(y) {
		return 0, 0, false
	}
	mx, my := Mean(x), Mean(y)
	var xy, xx, yy float64
	for i := range x {
		dx, dy := x[i]-mx, y[i]-my
		xy, xx, yy = xy+dx*dy, xx+dx*dx, yy+dy*dy
	}
	if xx == 0 || yy == 0 {
		return 0, 0, false
	}
	r = max(-1, min(1, xy/math.Sqrt(xx*yy)))
	half := float64(n)/2 - 1
	return r, min(1, 2*betaShare(half, half, (1-math.Abs(r))/2)), true
}

// betaShare is the regularized incomplete beta function, by its continued
// fraction.
func betaShare(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	ga, _ := math.Lgamma(a)
	gb, _ := math.Lgamma(b)
	gab, _ := math.Lgamma(a + b)
	front := math.Exp(gab - ga - gb + a*math.Log(x) + b*math.Log1p(-x))
	if x < (a+1)/(a+b+2) {
		return front * betaFraction(a, b, x) / a
	}
	return 1 - front*betaFraction(b, a, 1-x)/b
}

func betaFraction(a, b, x float64) float64 {
	const tiny, close = 1e-300, 1e-15
	keep := func(v float64) float64 {
		if math.Abs(v) < tiny {
			return tiny
		}
		return v
	}
	c, d := 1.0, 1/keep(1-(a+b)*x/(a+1))
	h := d
	for m := 1.0; m <= 1000; m++ {
		even := m * (b - m) * x / ((a + 2*m - 1) * (a + 2*m))
		d, c = 1/keep(1+even*d), keep(1+even/c)
		h *= d * c
		odd := -(a + m) * (a + b + m) * x / ((a + 2*m) * (a + 2*m + 1))
		d, c = 1/keep(1+odd*d), keep(1+odd/c)
		h *= d * c
		if math.Abs(d*c-1) < close {
			break
		}
	}
	return h
}
