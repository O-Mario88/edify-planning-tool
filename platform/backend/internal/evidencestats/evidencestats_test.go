package evidencestats

import (
	_ "embed"
	"encoding/json"
	"math"
	"testing"
)

//go:embed testdata/golden.json
var golden []byte

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9*max(1e-3, math.Abs(b)) }

func TestTheTestsAnswerWhatSciPyAnswers(t *testing.T) {
	var want struct {
		Ranks []struct {
			X, Y []float64
			P    float64
		}
		Linear []struct {
			X, Y []float64
			R, P float64
		}
	}
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	if len(want.Ranks) == 0 || len(want.Linear) == 0 {
		t.Fatal("the golden samples are missing")
	}
	for i, c := range want.Ranks {
		if p := MannWhitney(c.X, c.Y); !near(p, c.P) {
			t.Errorf("rank test %d (%d and %d schools): p %v, want %v", i, len(c.X), len(c.Y), p, c.P)
		}
	}
	for i, c := range want.Linear {
		r, p, ok := Pearson(c.X, c.Y)
		if !ok || !near(r, c.R) || !near(p, c.P) {
			t.Errorf("correlation %d: %v, %v, want %v, %v", i, r, p, c.R, c.P)
		}
	}
}

func TestValuesAllTheSameGiveNoAnswer(t *testing.T) {
	same := []float64{1, 1, 1, 1, 1, 1, 1, 1, 1}
	if p := MannWhitney(same, same); !math.IsNaN(p) {
		t.Errorf("p %v, want none", p)
	}
}

func TestHolmCorrectsOnlyTheTestsRun(t *testing.T) {
	v := func(x float64) *float64 { return &x }
	got := Holm([]*float64{v(0.01), nil, v(0.04), v(0.03), v(0.9)})
	for i, want := range []*float64{v(0.04), nil, v(0.09), v(0.09), v(0.9)} {
		if (got[i] == nil) != (want == nil) || (want != nil && *got[i] != *want) {
			t.Errorf("value %d: %v, want %v", i, got[i], want)
		}
	}
}

func TestRoundIsPythons(t *testing.T) {
	for _, c := range [][3]float64{{2.675, 2, 2.67}, {0.125, 2, 0.12}, {-0.375, 2, -0.38}, {1.005, 2, 1}} {
		if got := Round(c[0], int(c[1])); got != c[2] {
			t.Errorf("Round(%v, %v) = %v, want %v", c[0], c[1], got, c[2])
		}
	}
}
