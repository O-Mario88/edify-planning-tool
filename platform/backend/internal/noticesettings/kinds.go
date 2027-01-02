// Package noticesettings is what each person chose about their notifications
// and the one place those choices, and what a lock screen may show, are
// decided (docs/migration/202-phone-notifications.md): the kind a notice is,
// the channels that kind reaches, quiet hours, sound, and which words stay
// inside the app. The notices are the existing application's; every copy of
// one that leaves the app asks here first.
package noticesettings

import (
	"regexp"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// Channel is where a copy of a notice goes. The notification centre itself
// is not one: it always holds every notice.
type Channel string

// The channels a person can turn a kind on or off for.
const (
	Phone   Channel = "phone"
	Desktop Channel = "desktop"
	Email   Channel = "email"
)

// Channels in the order the settings table shows them.
var Channels = []Channel{Phone, Desktop, Email}

// The kinds of notification, as the settings table names them.
const (
	Messages          = "messages"
	ApprovalRequests  = "approval_requests"
	ApprovalResponses = "approval_responses"
	FollowUps         = "follow_ups"
	Activity          = "activity"
	Finance           = "finance"
	HR                = "hr"
	Partner           = "partner"
	Project           = "project"
	Reports           = "reports"
	General           = "general"
)

// Kind is one row of the settings table.
type Kind struct {
	Key, Label string
	// plural names several at once: "12 new approval requests".
	plural string
	// Which channels it reaches unless the person chose otherwise.
	phone, desktop, email bool
}

// Default is whether the kind reaches c when the person has not chosen.
func (k Kind) Default(c Channel) bool {
	switch c {
	case Phone:
		return k.phone
	case Desktop:
		return k.desktop
	}
	return k.email
}

// Kinds are the settings table (owner, 2026-12-26), in its order.
var Kinds = []Kind{
	{Messages, "Messages", "messages", true, true, false},
	{ApprovalRequests, "Approval requests", "approval requests", true, true, true},
	{ApprovalResponses, "Approval responses", "approval responses", true, true, false},
	{FollowUps, "Supervisor follow-ups", "follow-ups", true, true, true},
	{Activity, "Activity reminders", "activity updates", true, false, false},
	{Finance, "Financial updates", "financial updates", true, true, false},
	{HR, "HR updates", "HR updates", true, true, true},
	{Partner, "Partner updates", "partner updates", true, false, false},
	{Project, "Project updates", "project updates", true, false, false},
	{Reports, "Reports", "report updates", false, true, true},
	{General, "General announcements", "announcements", true, false, false},
}

var kindByKey = func() map[string]Kind {
	m := map[string]Kind{}
	for _, k := range Kinds {
		m[k.Key] = k
	}
	return m
}()

// Known is whether key is a row of the table.
func Known(key string) bool { _, ok := kindByKey[key]; return ok }

// The words an event's name carries when somebody asks for a decision, and
// when one has been made.
var (
	asks    = []string{"submitted", "requested", "awaiting", "proposed", "recommended", "review_asked", "setup_required"}
	answers = []string{"approved", "returned", "rejected", "declined", "decided", "confirmed", "answered", "resolved", "acknowledged", "reviewed"}
	chases  = []string{"follow_up", "followup", "reminder", "nudge", "escalat", "overdue", "guidance", "coaching", "team_action", "action_required"}
)

func anyIn(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// byEvent are the events whose name or category would put them elsewhere.
var byEvent = map[string]string{
	"message": Messages, "message_mention": Messages,
	"activity_reminder": Activity, "daily_plan_today": Activity, "pl_team_daily_monitor": Activity,
	"activity_on_day_off": Activity, "activity_overdue": Activity, "activity_rescheduled": Activity, "school_visit_requested": ApprovalRequests,
	"activity_submitted_for_review": ApprovalRequests, "activity_submitted_for_verification": ApprovalRequests,
	"completions_awaiting_verification": ApprovalRequests, "partner_invoice_submitted": ApprovalRequests,
	"daily_digest": Reports, "ia_verification_digest": Reports, "bt.loan_report.monthly": Reports,
	"push_enabled": General, TestEvent: General,
	"weekly_fund_request_disbursed": Finance, "fund_request_disbursed": Finance, "bt.loan.disbursed": Finance,
	"partner_clearance_ready": Finance, "partner_clearance_eligible": Finance,
}

// TestEvent is the notice the settings page sends to try a device.
const TestEvent = "notification_delivery_test"

// KindOf is the row of the settings table a notice belongs to, by the event
// that raised it and the category it was given.
func KindOf(category, event string) string {
	c := strings.ToLower(strings.TrimSpace(category))
	e := strings.ToLower(strings.TrimSpace(event))
	if k, ok := byEvent[e]; ok {
		return k
	}
	if c == Messages {
		return Messages
	}
	if private(c, e) && !isMoney(c, e) {
		return HR
	}
	switch {
	case anyIn(e, chases):
		return FollowUps
	case anyIn(e, answers):
		return ApprovalResponses
	case anyIn(e, asks):
		return ApprovalRequests
	}
	switch {
	case isMoney(c, e):
		return Finance
	case strings.Contains(c, "partner"):
		return Partner
	case strings.Contains(c, "project") || strings.Contains(c, "edtech") || c == "programme implementation":
		return Project
	case strings.Contains(c, "report"):
		return Reports
	case c == "hr" || c == "leave" || c == "policy" || c == "training" || c == "professional_development" ||
		c == "professional development" || c == "acting" || c == "acting_leadership" || c == "staffing" || c == "capacity" ||
		c == "coaching":
		return HR
	case strings.Contains(c, "approval"):
		return ApprovalRequests
	case c == "activity" || c == "planning" || c == "my_plan" || c == "my work" || c == "schedule" || c == "execution" ||
		c == "extra_work" || c == "extra work" || c == "assignments" || c == "cluster" || c == "core schools" || c == "core" ||
		c == "team" || c == "portfolio" || c == "targets" || c == "team_targets" || c == "verification" || c == "ia" ||
		c == "evidence" || c == "ssa" || c == "ssa verification" || c == "ssa_assessment" || strings.Contains(c, "debrief"):
		return Activity
	case c == "leadership" || c == "support" || c == "cluster_support" || c == "decision" || c == "regional":
		return FollowUps
	}
	return General
}

func isMoney(category, event string) bool {
	return strings.Contains(category, "financ") || strings.Contains(category, "budget") || category == "fund_requests" ||
		strings.Contains(category, "business") || strings.HasPrefix(event, "bt.") || strings.Contains(event, "loan") ||
		strings.Contains(event, "fund_request") || strings.Contains(event, "advance_") || strings.Contains(event, "invoice")
}

// private is a notice whose title alone would tell a bystander something
// about a person: performance, conduct, health and pay.
func private(category, event string) bool {
	switch category {
	case "performance", "safeguarding", "compliance":
		return true
	}
	return (category == "hr" && !openHR(event)) || strings.Contains(event, "performance") || strings.Contains(event, "salary") ||
		strings.Contains(event, "payslip") || strings.Contains(event, "pip_") || strings.Contains(event, "_pip") ||
		strings.Contains(event, "relations_case") || strings.Contains(event, "improvement_plan") || strings.Contains(event, "recovery_")
}

// openHR are HR events that say nothing of one person: a policy to read, a
// staff survey, the performance window opening for everyone.
func openHR(event string) bool {
	return strings.HasPrefix(event, "documents.") || strings.HasPrefix(event, "hr.pulse_survey") || strings.Contains(event, "holiday")
}

// amount is a sum of money in words a notice uses.
var amount = amountIn(homecountry.Currency)

// amountIn finds a sum in the currencies Edify's countries use, and in this
// copy's own.
func amountIn(own string) *regexp.Regexp {
	codes := `ugx|usd|kes|rwf|tzs|bif|etb|ssp|sos|cdf|djf|ern|eur|gbp|` + regexp.QuoteMeta(own)
	return regexp.MustCompile(`(?i)(\b(` + codes + `|shs?|ush)\.?\s*[\d,.]*\d)|([$€£]\s*\d)|(\b\d[\d,.]*\s*(` + codes + `|shillings|dollars|francs|birr|/=))`)
}
