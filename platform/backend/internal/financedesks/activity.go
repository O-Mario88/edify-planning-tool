package financedesks

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activitypages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// One activity as the Accountant reads it: its money
// (/accounts/activities/{id}: activity_finance_detail_view) and its files
// (/accounts/activity-evidence/{id}: activity_evidence_view). Both are held
// to the country the reader works in.

var (
	financePath  = regexp.MustCompile(`^/accounts/activities/([a-z0-9][a-z0-9_-]*)$`)
	evidencePath = regexp.MustCompile(`^/accounts/activity-evidence/([a-z0-9][a-z0-9_-]*)$`)
)

type buildActivity func(context.Context, auth.Principal, string, url.Values) (*screensv1.GetPageResponse, error)

// activityPage is the activity a path names and the page it opens.
func (s *Service) activityPage(path string) (string, buildActivity) {
	if m := financePath.FindStringSubmatch(path); m != nil {
		return m[1], s.activityFinance
	}
	if m := evidencePath.FindStringSubmatch(path); m != nil {
		return m[1], s.activityEvidence
	}
	return "", nil
}

// moneyWork is the activity a page is about.
type moneyWork struct {
	id, kind, status, delivery, payment, salesforce, recordType, schoolID, schoolName string
	evidence, lines, deleted                                                          bool
	planned                                                                           *time.Time
}

func (s *Service) readWork(ctx context.Context, p auth.Principal, id string) (w moneyWork, err error) {
	if !pageaccess.CanOpen(p.ActiveRole, false, "/disbursements") {
		return w, pagegate.ErrNotAvailable
	}
	var countries []string
	if p.Country != nil {
		countries = []string{p.Country.ID}
	}
	err = s.db.QueryRow(ctx, `
SELECT a.id, a.activity_type, a.status, COALESCE(a.delivery_type, ''), COALESCE(a.payment_status, ''), COALESCE(a.salesforce_activity_id, ''),
  UPPER(COALESCE(a.salesforce_record_type_snapshot, '')), COALESCE(sc.id, ''), COALESCE(sc.name, ''),
  EXISTS (SELECT 1 FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined),
  EXISTS (SELECT 1 FROM activity_schedule_cost_line l WHERE l.activity_id = a.id), a.deleted_at IS NOT NULL, a.planned_date
FROM activity a LEFT JOIN school sc ON sc.id = a.school_id
WHERE a.id = $1 AND ($2::text[] IS NULL OR `+country.ActivityRowIn("a.id", "$2")+`)`, id, countries).
		Scan(&w.id, &w.kind, &w.status, &w.delivery, &w.payment, &w.salesforce, &w.recordType, &w.schoolID, &w.schoolName, &w.evidence, &w.lines, &w.deleted, &w.planned)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, pagegate.ErrNotAvailable
	}
	if err != nil {
		return w, fmt.Errorf("financedesks: reading the activity: %w", err)
	}
	return w, nil
}

func fact(label, value string) *screensv1.PageFact {
	return &screensv1.PageFact{Label: label, Value: value}
}

func factPanel(title string, facts ...*screensv1.PageFact) *screensv1.PageBlock {
	return linesPanel(title, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: facts}}})
}

func linesPanel(title string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Badges: []*screensv1.PageBadge{}, Items: items}}}
}

func textItem(t string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: t}}
}

func or(v, none string) string {
	if v == "" {
		return none
	}
	return v
}

func titled(v string) string {
	if v == "" {
		return "—"
	}
	return strings.ToUpper(v[:1]) + v[1:]
}

func (s *Service) activityFinance(ctx context.Context, p auth.Principal, id string, query url.Values) (*screensv1.GetPageResponse, error) {
	w, err := s.readWork(ctx, p, id)
	if err != nil {
		return nil, err
	}
	what := "Activity #" + id + " — " + typeLabel(w.kind)
	place := fact("School / Cluster", "Cluster-wide")
	if w.schoolID != "" {
		what += " at " + w.schoolName
		place.Value = w.schoolName
		if link := "/schools/" + w.schoolID; pageaccess.CanOpen(p.ActiveRole, false, link) {
			place.Href = link
		}
	}
	h := header("Finance", "Activity Finance Detail", what+". Costs, disbursement and accountability for this one activity.")
	h.BackLabel, h.BackHref = "Finance Command Center", "/accounts/"
	h.Actions = []*screensv1.PageAction{{Key: "button", Label: "Discuss", Enabled: true,
		Href: "/messages?" + url.Values{"context_type": {"accountant_disbursement"}, "context_id": {id}}.Encode()}}
	reasons := blockedReasons(w.status, w.delivery, w.recordType, w.salesforce, w.evidence, w.lines)
	if len(reasons) > 0 {
		h.Badges = append(h.Badges, &screensv1.PageBadge{Text: "Blocked", Tone: "danger"})
	}
	h.Badges = append(h.Badges, &screensv1.PageBadge{Text: coreschools.WorkStatusLabel(w.delivery, w.status), Tone: "primary"})

	blocks := []*screensv1.PageBlock{factPanel("Activity Summary", fact("Activity ID", "#"+id), place,
		fact("Salesforce Activity ID", or(w.salesforce, "Unlinked")), fact("Delivery Type", titled(w.delivery)),
		fact("Payment Status", strings.ToUpper(or(strings.ReplaceAll(w.payment, "_", " "), "none")))), blockers(reasons)}
	costs, err := s.costLines(ctx, id, query)
	if err != nil {
		return nil, err
	}
	paid, err := s.paymentHistory(ctx, id)
	if err != nil {
		return nil, err
	}
	accounted, err := s.accounted(ctx, id)
	if err != nil {
		return nil, err
	}
	audit, err := s.financeLedger(ctx, id)
	if err != nil {
		return nil, err
	}
	// The existing page's "Enter NetSuite Expense ID" form was retired: its
	// address changes nothing and sends the Accountant to the disbursements.
	netsuite := linesPanel("NetSuite Expense ID",
		textItem("The responsible employee submits accountability with their NetSuite Expense ID, and the Accountant reviews it from the Disbursement Dashboard."),
		&screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{
			{Text: "Open the Disbursement Dashboard", Href: "/disbursements"}}}}})
	blocks = append(blocks, costs...)
	return page(h, append(blocks, paid, accounted, netsuite, audit)...), nil
}

func blockers(reasons []string) *screensv1.PageBlock {
	if len(reasons) == 0 {
		return linesPanel("No Compliance Blockers",
			textItem("This activity is fully verified by IA, has evidence files and Salesforce entries, and is ready for final finance clearance."))
	}
	var items []*screensv1.PagePanelItem
	for _, r := range reasons {
		item := textItem(r)
		item.Tone = "danger"
		items = append(items, item)
	}
	return linesPanel("Compliance Blockers", items...)
}

func (s *Service) costLines(ctx context.Context, id string, query url.Values) ([]*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT COALESCE(label, ''), COALESCE(line_item_type, ''), COALESCE(unit_cost, 0), COALESCE(quantity, 0), COALESCE(amount, 0)
FROM activity_schedule_cost_line WHERE activity_id = $1 ORDER BY created_at, id`, id)
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the activity's cost lines: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*screensv1.PageRow, error) {
		var label, kind string
		var unit, amount int64
		var quantity int
		if err := row.Scan(&label, &kind, &unit, &quantity, &amount); err != nil {
			return nil, err
		}
		return &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: label, Strong: true}, cell(titled(strings.ReplaceAll(kind, "_", " "))),
			cell(whole(float64(unit))), cell(strconv.Itoa(quantity)), cell(whole(float64(amount)) + " " + homecountry.Currency)}}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the activity's cost lines: %w", err)
	}
	blocks := table(columns([]string{"Label", "Type", "Unit Cost", "Quantity", "Total Amount"}, "Unit Cost", "Quantity", "Total Amount"), list,
		"No cost lines registered.", "costs_page", query)
	blocks[0].GetTable().Title = "Budget Breakdown (Activity Budget Lines)"
	return blocks, nil
}

// paymentHistory is every payment made for the activity: the advances, and
// the payments to a partner and reimbursements the existing page reads but
// never prints.
func (s *Service) paymentHistory(ctx context.Context, id string) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `
SELECT 'Advance', amount_disbursed, payment_method, payment_reference, disbursed_at AS paid_at FROM disbursement WHERE activity_id = $1
UNION ALL SELECT 'Payment to ' || partner_name, amount_paid, payment_method, payment_reference, payment_date FROM partner_payment WHERE activity_id = $1
UNION ALL SELECT 'Reimbursement', reimbursement_amount, COALESCE(payment_method, ''), COALESCE(payment_reference, ''), payment_date
  FROM reimbursement_claim WHERE activity_id = $1 AND payment_date IS NOT NULL
ORDER BY paid_at, 1`, id)
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the activity's payments: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*screensv1.PageListItem, error) {
		var kind, method, reference string
		var amount int64
		var at time.Time
		if err := row.Scan(&kind, &amount, &method, &reference, &at); err != nil {
			return nil, err
		}
		return &screensv1.PageListItem{Title: whole(float64(amount)) + " " + homecountry.Currency, Lines: []string{kind,
			"Method: " + or(method, "—") + " • Ref: " + or(reference, "—"), local(at).Format("Jan 02, 2006")}}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the activity's payments: %w", err)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: &screensv1.PageList{Title: "Disbursement & Payment History",
		Items: items, Empty: "No advance disbursements recorded."}}}, nil
}

func (s *Service) accounted(ctx context.Context, id string) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT actual_spend, variance, COALESCE(variance_reason, ''), COALESCE(netsuite_expense_id, '') FROM accountability_record
WHERE activity_id = $1 ORDER BY created_at, id`, id)
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the activity's accountability: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*screensv1.PageListItem, error) {
		var spend, variance int64
		var reason, netsuite string
		if err := row.Scan(&spend, &variance, &reason, &netsuite); err != nil {
			return nil, err
		}
		item := &screensv1.PageListItem{Title: "Actual spend " + whole(float64(spend)) + " " + homecountry.Currency, Lines: []string{"Variance " + whole(float64(variance)) + " " + homecountry.Currency}}
		if netsuite != "" {
			item.Lines = append(item.Lines, "NetSuite Expense ID "+netsuite)
		}
		if reason != "" {
			item.Lines = append(item.Lines, "Staff Explanation: "+reason)
		}
		return item, nil
	})
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the activity's accountability: %w", err)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: &screensv1.PageList{Title: "Accountability & Receipts",
		Items: items, Empty: "No accountability records submitted."}}}, nil
}

func (s *Service) financeLedger(ctx context.Context, id string) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT l.event_type, COALESCE(l.new_value, ''), l.timestamp, COALESCE(u.name, l.actor_id), l.actor_role
FROM finance_audit_log l LEFT JOIN "user" u ON u.id = l.actor_id WHERE l.activity_id = $1 ORDER BY l.timestamp DESC, l.id`, id)
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the activity's finance log: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*screensv1.PageListItem, error) {
		var event, value, actor, role string
		var at time.Time
		if err := row.Scan(&event, &value, &at, &actor, &role); err != nil {
			return nil, err
		}
		item := &screensv1.PageListItem{Title: titled(strings.ReplaceAll(event, "_", " "))}
		if value != "" {
			item.Lines = append(item.Lines, value)
		}
		item.Lines = append(item.Lines, local(at).Format("Jan 02, 2006 15:04"), actor+" • "+role)
		return item, nil
	})
	if err != nil {
		return nil, fmt.Errorf("financedesks: reading the activity's finance log: %w", err)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: &screensv1.PageList{Title: "Finance Audit Ledger", Items: items, Empty: "No audit logs registered."}}}, nil
}

func (s *Service) activityEvidence(ctx context.Context, p auth.Principal, id string, _ url.Values) (*screensv1.GetPageResponse, error) {
	w, err := s.readWork(ctx, p, id)
	if err != nil {
		return nil, err
	}
	reached, err := myplan.EvidenceReached(ctx, s.db, p, id)
	if err != nil {
		return nil, err
	}
	if w.deleted || !reached {
		return nil, pagegate.ErrNotAvailable
	}
	files, err := activitypages.Files(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	h := header("Finance", "Accountant Evidence Packet View", "The files behind this activity, to check before its money is cleared.")
	h.BackLabel, h.BackHref = "Disbursements", "/disbursements"
	h.Badges = []*screensv1.PageBadge{{Text: coreschools.WorkStatusLabel(w.delivery, w.status), Tone: "primary"}}
	h.Actions = []*screensv1.PageAction{{Key: "button", Label: "Open Finance Detail", Enabled: true, Href: detail(id)}}
	planned := "—"
	if w.planned != nil {
		planned = w.planned.Format("Jan 02, 2006")
	}
	return page(h, factPanel("Activity", fact("Activity Type", typeLabel(w.kind)), fact("School / Cluster", or(w.schoolName, "Cluster-wide")),
		fact("Planned Date", planned), fact("Salesforce Activity ID", or(w.salesforce, "Not Linked"))),
		activitypages.List("Attached Verification Files", "No evidence files have been attached yet.", "View Inline", "Download File", files)), nil
}
