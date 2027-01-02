package noticesettings

import (
	"strings"
	"testing"
	"time"
)

func TestKindOf(t *testing.T) {
	for _, tc := range []struct{ category, event, want string }{
		{"messages", "message", Messages},
		{"finance", "weekly_fund_request_submitted", ApprovalRequests},
		{"finance", "weekly_fund_request_approved", ApprovalResponses},
		{"finance", "weekly_fund_request_returned", ApprovalResponses},
		{"finance", "weekly_fund_request_disbursed", Finance},
		{"leave", "leave_submitted", ApprovalRequests},
		{"leave", "leave_approved", ApprovalResponses},
		{"activity", "activity_reminder", Activity},
		{"activity", "daily_plan_today", Activity},
		{"planning", "school_visit_scheduled", Activity},
		{"planning", "planning_followup_assigned", FollowUps},
		{"cluster", "cluster_action_overdue", FollowUps},
		{"performance", "target_allocation.approved", HR},
		{"hr", "performance_window_opened", HR},
		{"policy", "documents.resource_published", HR},
		{"partner", "partner_scheduled_activity", Partner},
		{"Projects", "project_school_added", Project},
		{"general", "daily_digest", Reports},
		{"business_transformation", "bt.loan.submitted", ApprovalRequests},
		{"business_transformation", "bt.loan.disbursed", Finance},
		{"Somewhere new", "", General},
	} {
		if got := KindOf(tc.category, tc.event); got != tc.want {
			t.Errorf("KindOf(%q, %q) = %s, want %s", tc.category, tc.event, got, tc.want)
		}
	}
}

func TestWhatALockScreenShows(t *testing.T) {
	for _, tc := range []struct {
		name        string
		n           Notice
		previews    bool
		title, body string
	}{
		{"a message says who, not what", Notice{Title: "New message from Andrew", Body: "Lunch?", Category: "messages", Event: "message",
			Sender: "Andrew", SenderRole: "Country Director"}, false, "New message", "Andrew | Country Director\nYou have received a new message."},
		{"a message with previews on", Notice{Title: "New message from Andrew", Body: "Lunch?", Category: "messages", Event: "message"},
			true, "New message from Andrew", "Lunch?"},
		{"a sum in a message stays inside", Notice{Title: "New message from Andrew", Body: "Send UGX 40,000", Category: "messages",
			Event: "message", Sender: "Andrew"}, true, "New message", "Andrew\nYou have received a new message."},
		{"an approval in its own words", Notice{Title: "Approval Required", Body: "Denis has submitted a weekly advance request for your approval.",
			Category: "finance", Event: "weekly_fund_request_submitted"}, false, "Approval Required",
			"Denis has submitted a weekly advance request for your approval."},
		{"a sum is hidden even with previews on", Notice{Title: "Funds disbursed", Body: "UGX 450,000 for your week was disbursed.",
			Category: "finance", Event: "weekly_fund_request_disbursed"}, true, "Funds disbursed", openToRead},
		{"a sum in the title", Notice{Title: "450,000 UGX paid", Body: "Paid.", Category: "finance", Event: "x_disbursed"}, false,
			"Financial updates", "Paid."},
		{"performance", Notice{Title: "Improvement plan opened", Body: "For Jane", Category: "performance", Event: "pip_opened"}, true,
			"HR update", "You have a private update. " + openToRead},
		{"a loan", Notice{Title: "Loan returned", Body: "Hope Primary owes three months", Category: "business_transformation",
			Event: "bt.loan.ia_returned"}, true, "Loan returned", openToRead},
		{"why someone is on leave", Notice{Title: "Leave request", Body: "Sick: malaria", Category: "leave", Event: "leave_submitted"}, true,
			"Leave request", openToRead},
	} {
		if title, body := Shown(tc.n, tc.previews); title != tc.title || body != tc.body {
			t.Errorf("%s: %q / %q, want %q / %q", tc.name, title, body, tc.title, tc.body)
		}
	}
}

func TestAmounts(t *testing.T) {
	for text, want := range map[string]bool{"UGX 1,000": true, "ugx1000": true, "$40": true, "40,000 UGX": true, "Shs. 5000": true,
		"5 schools": false, "Usha has 3": false, "12 May 2026": false, "push 3": false} {
		if amount.MatchString(text) != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}

func TestQuietHours(t *testing.T) {
	kampala, err := time.LoadLocation("Africa/Kampala")
	if err != nil {
		t.Fatal(err)
	}
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, kampala) }
	s := Defaults()
	if _, quiet := s.QuietUntil(at(1, 23, 0)); quiet {
		t.Fatal("quiet hours are off until chosen")
	}
	s.QuietOn = true // 21:00 to 06:00
	for _, tc := range []struct{ now, until time.Time }{
		{at(1, 21, 0), at(2, 6, 0)}, {at(1, 23, 59), at(2, 6, 0)}, {at(2, 5, 59), at(2, 6, 0)},
		{at(2, 6, 0), time.Time{}}, {at(1, 20, 59), time.Time{}},
	} {
		until, quiet := s.QuietUntil(tc.now.UTC())
		if quiet == tc.until.IsZero() || (quiet && !until.Equal(tc.until)) {
			t.Errorf("%v: %v %v, want %v", tc.now, until, quiet, tc.until)
		}
	}
	s.QuietFrom, s.QuietTo = 12*60, 13*60
	if until, quiet := s.QuietUntil(at(1, 12, 30)); !quiet || !until.Equal(at(1, 13, 0)) {
		t.Errorf("the same day: %v %v", until, quiet)
	}
}

func TestChoicesOverDefaults(t *testing.T) {
	s := Defaults()
	if !s.Wants(Messages, Phone) || s.Wants(Messages, Email) || s.Wants(Reports, Phone) || !s.Wants(Reports, Desktop) || !s.Wants(HR, Email) {
		t.Fatal("the defaults are not the owner's table")
	}
	s.muted[HR] = true
	if s.Wants(HR, Email) {
		t.Fatal("an older mute counts")
	}
	s.Choose(HR, Email, true)
	if !s.Wants(HR, Email) {
		t.Fatal("a choice wins over an older mute")
	}
}

func TestSeveralTogether(t *testing.T) {
	title, body := Together(Notice{Category: "planning", Event: "core_school_assigned"}, 100)
	if title != "100 new schools assigned" || !strings.Contains(body, "schedule") {
		t.Fatalf("%q %q", title, body)
	}
	if title, _ := Together(Notice{Category: "finance", Event: "monthly_fund_request_submitted"}, 6); title != "6 new approval requests" {
		t.Fatal(title)
	}
}

func TestASumInAnyCountrysMoneyIsPrivate(t *testing.T) {
	for _, text := range []string{"UGX 450,000 was sent", "RWF 5,000", "BIF 90,000", "ETB 1,200.50", "1,200 birr", "XOF 700", "sent 700 xof"} {
		if !amountIn("XOF").MatchString(text) {
			t.Errorf("%q is a sum", text)
		}
	}
	if amountIn("XOF").MatchString("Visit 3 schools on 4 May") {
		t.Error("a count is no sum")
	}
}
