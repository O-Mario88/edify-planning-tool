package partneroversight

import (
	"errors"
	"strings"
	"testing"
)

func TestAWithdrawalIsRefusedInTheServicesOrderAndWords(t *testing.T) {
	ok := "The partner has not been able to reach the school this term."
	for _, c := range []struct {
		form WithdrawForm
		want string
	}{
		{WithdrawForm{ReasonCategory: "", Explanation: ok, Disposition: "return_to_planning"}, "Choose a reason category."},
		{WithdrawForm{ReasonCategory: "made_up", Explanation: ok, Disposition: "return_to_planning"}, "Choose a reason category."},
		{WithdrawForm{ReasonCategory: "capacity", Explanation: "  Too short  ", Disposition: "return_to_planning"},
			"Explain briefly why this work is being withdrawn and what should happen next (at least 20 characters)."},
		{WithdrawForm{ReasonCategory: "capacity", Explanation: strings.Repeat("é", 601), Disposition: "return_to_planning"},
			"Keep the explanation under 600 characters."},
		{WithdrawForm{ReasonCategory: "capacity", Explanation: ok, Disposition: ""}, "Choose what happens to this support next."},
	} {
		_, _, _, _, err := validateWithdrawal(c.form)
		var refusal *SendError
		if !errors.As(err, &refusal) || refusal.Message != c.want {
			t.Errorf("%+v: %v, want %q", c.form, err, c.want)
		}
	}
	reason, explanation, disposition, note, err := validateWithdrawal(WithdrawForm{ReasonCategory: " capacity ",
		Explanation: strings.Repeat("é", 600), Disposition: "escalate", InternalNote: " seen "})
	if err != nil || reason != "capacity" || len([]rune(explanation)) != 600 || disposition != "escalate" || note != "seen" {
		t.Fatalf("a valid withdrawal: %q %d %q %q %v", reason, len([]rune(explanation)), disposition, note, err)
	}
}

func TestAWithdrawalsStateFollowsItsDisposition(t *testing.T) {
	for disposition, want := range map[string]string{
		"return_to_planning": "returned_to_planning", "reassign_partner": "reassigned", "escalate": "escalated",
		"schedule_as_staff": "effective", "cancel_support": "effective", "hold_for_review": "effective",
	} {
		if got := stateFor(disposition); got != want {
			t.Errorf("%s: %s, want %s", disposition, got, want)
		}
	}
	sv := rules.Work.Withdrawal.Save
	if sv.ReasonAttribution["partner_requested_release"] != "external" || len(sv.RestrictedReasons) != 2 ||
		sv.Decisions["return_to_planning"] != "staff_delivery" || sv.Decisions["escalate"] != "" {
		t.Fatalf("the save's rules: %+v", sv)
	}
}

func TestARequestHidesARestrictedReasonFromThePartner(t *testing.T) {
	sv := rules.Work.Withdrawal.Save
	told := "The partner was seen behaving badly at the school."
	if got := partnerFacingText(sv.RestrictedReasons[0], told); got != sv.RestrictedMessage {
		t.Errorf("a restricted reason is told: %q", got)
	}
	if got := partnerFacingText("capacity", told); got != told {
		t.Errorf("an ordinary reason is told: %q", got)
	}
}

func TestAReviewAnswersInTheViewsWordsAndNamesItsForm(t *testing.T) {
	for state, want := range map[string]string{
		"rejected": "Request rejected.", "returned_to_planning": "Request returned to planning.", "effective": "Request effective.",
	} {
		if got := decidedMessage(state); got != want {
			t.Errorf("%s: %q, want %q", state, got, want)
		}
	}
	form := reviewFormBlock("wd1").GetForm()
	if form.GetKey() != "withdrawal-review-wd1" || !form.GetCanSave() || len(form.GetItems()) != 2 ||
		form.GetItems()[0].GetField().GetName() != "decision" || form.GetItems()[1].GetField().GetName() != "note" {
		t.Fatalf("the review form: %+v", form)
	}
}

func TestAHoldOpensSuspendedAndAWithdrawalTakesEffect(t *testing.T) {
	for kind, want := range map[string]string{
		"suspend_in_progress": "suspended", "quality_review": "suspended", "payment_hold": "suspended",
		"withdraw_unscheduled": "approved", "recall_scheduled": "approved",
	} {
		if got := initialState(kind); got != want {
			t.Errorf("%s: %s, want %s", kind, got, want)
		}
	}
}
