package partneroversight

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Instalments of a facilitation fee and the statuses its balance waits for
// (partner_oversight_service._CLEARED_FOR_BALANCE).
const (
	advance   = "advance"
	clearance = "clearance"
)

var clearedForBalance = []string{"ia_verified", "closed", "accountant_confirmed"}

var invoiceStatus = map[string]string{
	"submitted_to_pl": "With Program Lead", "confirmed_by_pl": "PL-confirmed — awaiting payment",
	"returned_by_pl": "Returned by Program Lead", "paid": "Paid", "voided": "Voided — work cancelled",
}

// PartnerFacilitations is partner_facilitations: the trainings and meetings
// the organisation facilitates, each with its fee, where the fee's invoice
// stands, and the instalment to raise next.
func PartnerFacilitations(ctx context.Context, db schooldirectory.Querier, partners []string) ([]partnerassigned.Facilitation, error) {
	acts, err := readActivities(ctx, db, `a.deleted_at IS NULL AND a.facilitating_partner_id = ANY($1)
  AND a.delivery_type = 'staff' AND a.status <> ALL($2)
ORDER BY a.created_at DESC, a.id`, partners, []string{"cancelled", "rejected", "deferred"})
	if err != nil {
		return nil, err
	}
	list, err := describeTrainings(ctx, db, acts)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	money, err := readFeeMoney(ctx, db, list)
	if err != nil {
		return nil, err
	}
	facilitators := map[string]string{}
	rows, err := db.Query(ctx, `SELECT id, COALESCE(delivery_contact_name, '') FROM activity WHERE id = ANY($1)`, money.ids)
	if err != nil {
		return nil, fmt.Errorf("partneroversight: reading who facilitates: %w", err)
	}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, fmt.Errorf("partneroversight: reading who facilitates: %w", err)
		}
		facilitators[id] = name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]partnerassigned.Facilitation, 0, len(list))
	now := time.Now()
	today := localDay(&now)
	for _, t := range list {
		label, next := money.standing(t)
		out = append(out, partnerassigned.Facilitation{
			ActivityID: t.activityID, Training: t.name, Place: t.place, District: t.district, Day: t.day,
			Facilitator: facilitators[t.activityID], Editable: !in(rules.Work.Completion.CompletedWork, t.status),
			Officer: t.cceoName, Status: t.statusLabel(*today), Fee: t.fee, Invoice: label, Instalment: next,
		})
	}
	return out, nil
}

// feeMoney is what has been invoiced and paid of the fees, and which of the
// verified trainings have their evidence on file.
type feeMoney struct {
	ids      []string
	invoiced map[[2]string]string
	paid     map[[2]string]bool
	evidence map[string]bool
}

func readFeeMoney(ctx context.Context, db schooldirectory.Querier, list []*training) (*feeMoney, error) {
	m := &feeMoney{invoiced: map[[2]string]string{}, paid: map[[2]string]bool{}, evidence: map[string]bool{}}
	verified := []string{}
	for _, t := range list {
		m.ids = append(m.ids, t.activityID)
		if slices.Contains(clearedForBalance, t.status) {
			verified = append(verified, t.activityID)
		}
	}
	each := func(what, sql string, ids []string, scan func(id, kind, status string)) error {
		rows, err := db.Query(ctx, sql, ids)
		if err != nil {
			return fmt.Errorf("partneroversight: reading the fees' %s: %w", what, err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, kind, status string
			if err := rows.Scan(&id, &kind, &status); err != nil {
				return fmt.Errorf("partneroversight: reading the fees' %s: %w", what, err)
			}
			scan(id, kind, status)
		}
		return rows.Err()
	}
	if err := each("invoices", `SELECT i.activity_id, i.instalment, v.status FROM partner_invoice_item i
  JOIN partner_invoice v ON v.id = i.invoice_id WHERE i.activity_id = ANY($1) ORDER BY i.id`, m.ids,
		func(id, kind, status string) { m.invoiced[[2]string{id, kind}] = status }); err != nil {
		return nil, err
	}
	if err := each("payments", `SELECT activity_id, payment_type, '' FROM partner_payment WHERE activity_id = ANY($1)`, m.ids,
		func(id, kind, _ string) { m.paid[[2]string{id, kind}] = true }); err != nil {
		return nil, err
	}
	if err := each("evidence", `SELECT activity_id, kind, '' FROM gateway_read.activity_evidence_kind WHERE activity_id = ANY($1)`, verified,
		func(id, _, _ string) { m.evidence[id] = true }); err != nil {
		return nil, err
	}
	return m, nil
}

// standing is _annotate_invoices for one training: its label, and the
// instalment that may be invoiced now.
func (m *feeMoney) standing(t *training) (label, next string) {
	if t.fee <= 0 {
		return "No fee", ""
	}
	raised := func(instalment string) (string, bool) {
		key := [2]string{t.activityID, instalment}
		status, invoiced := m.invoiced[key]
		if !invoiced && !m.paid[key] {
			return "", false
		}
		if !invoiced {
			status = "paid"
		}
		if words := invoiceStatus[status]; words != "" {
			status = words
		}
		return status, true
	}
	if status, ok := raised(clearance); ok {
		return "Balance: " + status, ""
	}
	if status, ok := raised(advance); ok {
		if m.paid[[2]string{t.activityID, advance}] && slices.Contains(clearedForBalance, t.status) {
			return "Advance paid · balance ready to invoice", clearance
		}
		return "50% advance: " + status, ""
	}
	switch {
	case m.evidence[t.activityID]:
		return "Ready to invoice in full", clearance
	case t.day != nil:
		return "Ready to invoice (50% advance)", advance
	}
	return "Not dated yet", ""
}
