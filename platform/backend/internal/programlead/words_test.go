package programlead

import "testing"

func TestAFigureSaysHowFarItMoved(t *testing.T) {
	for _, c := range [][3]string{{"0 of 12", "0 of 12", "No change"}, {"190 of 974", "250 of 974", "+60"}, {"1,204", "1,200", "-4"}, {"+0.4", "-0.1", "-0.5"}, {"19.5%", "30%", "+10.5"}, {"—", "5.2", "—"}, {"5.2", "", "—"}} {
		if got := moved(c[0], c[1]); got != c[2] {
			t.Errorf("from %q to %q: %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestAFollowUpStartsWithTheFigureItIsAbout(t *testing.T) {
	x := subject{Figures: [][2]string{{"Visits planned of those due", "190 of 974"}, {"SSA change", "—"}, {"Done of what fell due", "5 of 9"}}}
	if got := gapWords("planning", x); got != "Visits planned of those due: 190 of 974." {
		t.Errorf("planning: %q", got)
	}
	if got := gapWords("ssa", x); got != "" {
		t.Errorf("a missing figure is said: %q", got)
	}
}
