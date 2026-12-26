// Package moneynotice closes the notices about money that a later step has
// answered. A notice asks for something: once the request is decided, paid,
// received or sent again, the bell must stop asking. The existing platform
// had the way to close a notice but never used it for these records, so an
// approved week stayed "awaiting your approval" until somebody archived it.
package moneynotice

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Steps that send no notice of their own but answer one.
const (
	WeekReceived    = "weekly_fund_request_received"
	WeekSkipped     = "weekly_fund_request_skipped"
	PlanReceived    = "fund_request_received"
	PlanReleased    = "fund_request_released"
	AccountsCleared = "advance_accountability_cleared"
)

// answered are the notices about the same record each step makes stale.
var answered = map[string][]string{
	"weekly_fund_request_submitted":  {"weekly_fund_request_returned", "weekly_fund_request_taken_back"},
	"weekly_fund_request_approved":   {"weekly_fund_request_submitted", "weekly_fund_request_invalidated", "weekly_fund_request_returned"},
	"weekly_fund_request_returned":   {"weekly_fund_request_submitted", "weekly_fund_request_invalidated", "weekly_fund_request_approved", "weekly_fund_request_ready"},
	"weekly_fund_request_taken_back": {"weekly_fund_request_submitted", "weekly_fund_request_invalidated", "weekly_fund_request_approved", "weekly_fund_request_ready"},
	"weekly_fund_request_disbursed":  {"weekly_fund_request_ready", "weekly_fund_request_approved"},
	WeekReceived:                     {"weekly_fund_request_disbursed"},
	WeekSkipped:                      {"weekly_fund_request_returned", "weekly_fund_request_taken_back"},

	"fund_request_disbursed": {"fund_request_held", "fund_request_returned"},
	"fund_request_returned":  {"fund_request_held"},
	PlanReleased:             {"fund_request_held"},
	PlanReceived:             {"fund_request_disbursed"},

	"advance_accountability_submitted": {"accountability_pl_returned"},
	"accountability_pl_approved":       {"advance_accountability_submitted"},
	"accountability_pl_returned":       {"advance_accountability_submitted"},
	AccountsCleared:                    {"advance_accountability_submitted", "advance_accountability_ready", "accountability_pl_approved"},

	"partner_invoice_confirmed": {"partner_invoice_submitted"},
	"partner_invoice_returned":  {"partner_invoice_submitted"},
	"partner_invoice_voided":    {"partner_invoice_confirmed"},
	"partner_invoice_paid":      {"partner_invoice_submitted", "partner_invoice_confirmed"},

	"country_budget_submitted": {"country_budget_returned"},
	"country_budget_approved":  {"country_budget_submitted"},
	"country_budget_returned":  {"country_budget_submitted"},
}

// DB is a transaction that may write.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Close resolves the notices about a record that a step has answered.
func Close(ctx context.Context, db DB, step, kind, id string, now time.Time) error {
	if id == "" {
		return nil
	}
	for _, event := range answered[step] {
		if _, err := db.Exec(ctx, `SELECT gateway_notifications.resolve_condition($1, $2, $3, $4)`, event, kind, id, now); err != nil {
			return fmt.Errorf("moneynotice: closing %s: %w", event, err)
		}
	}
	return nil
}
