package activities

import "testing"

func TestThePartnerReviewSwitchReadsAsTheSettingDoes(t *testing.T) {
	const name = "PARTNER_SUPPORTED_SCHOOL_PLANNING_VISIBILITY_ENABLED"
	for value, want := range map[string]bool{"1": true, " True ": true, "yes": true, "on": true, "0": false, "false": false, "": false} {
		t.Setenv(name, value)
		if got := partnerReviewEnabled(); got != want {
			t.Errorf("%q: %v, want %v", value, got, want)
		}
	}
}
