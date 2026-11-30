package repricing

import "testing"

func TestALineKeyLosesItsMonthSuffix(t *testing.T) {
	for key, want := range map[string]string{
		"secondary_accommodation_per_night#m202701": "secondary_accommodation_per_night",
		"lunch_per_day": "lunch_per_day", "": "",
	} {
		if got := baseKey(key); got != want {
			t.Errorf("%q: %q, want %q", key, got, want)
		}
	}
}

func TestTheSummaryIsTheExistingSentence(t *testing.T) {
	for _, c := range []struct {
		r    Result
		want string
	}{
		{Result{}, "No planned activity was priced with it."},
		{Result{Repriced: []string{"a"}}, "1 planned activity re-priced at the new cost."},
		{Result{Repriced: []string{"a", "b"}, Left: []string{"c"}, Kept: []string{"d"}},
			"2 planned activities re-priced at the new cost; 1 more will be re-priced in the next few minutes; " +
				"1 kept at the cost already approved (their week has been submitted or money has moved)."},
		{Result{Kept: []string{"d"}}, "1 kept at the cost already approved (their week has been submitted or money has moved)."},
	} {
		if got := Summary(c.r); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.r, got, c.want)
		}
	}
}
