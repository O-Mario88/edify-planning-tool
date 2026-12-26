package partnerpayments

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// One partner invoice as it is read and printed (/partner-invoices/{id}:
// partner_views.partner_invoice_document_view over
// partner_invoices.invoice_document). The organisation it belongs to, the
// Programme Lead it is addressed to and Finance open the same page; the
// money desk adds the buttons its reader may press.

// InvoicePath is the page's address, its id the first group.
const InvoicePath = `/partner-invoices/([a-z0-9][a-z0-9_-]*)`

var invoicePath = regexp.MustCompile(`^` + InvoicePath + `/?$`)

// invoiceStages is partner_invoices._STAGES: what an invoice's status says.
var invoiceStages = map[string][2]string{
	"submitted_to_pl": {"With the Programme Lead", "info"},
	"confirmed_by_pl": {"Confirmed · with the accountant", "info"},
	"returned_by_pl":  {"Returned", "danger"},
	"paid":            {"Paid", "success"},
	"voided":          {"Voided · work cancelled", "danger"},
}

// workStage is profile_lists.stage_of: where one piece of work has got to.
func workStage(status string) *screensv1.PageCell {
	text, tone := "Scheduled", "info"
	switch status {
	case "ia_verified", "closed", "accountant_confirmed", "completed":
		text, tone = "Completed", "success"
	case "in_progress", "completion_started":
		text = "In progress"
	case "evidence_uploaded", "evidence_accepted", "salesforce_id_required", "submitted_to_pl", "submitted_to_ia", "awaiting_ia_verification":
		text = "Evidence in review"
	case "returned", "returned_by_ia", "returned_by_pl":
		text, tone = "Returned for correction", "warning"
	}
	return &screensv1.PageCell{Text: text, Tone: tone, Badge: true}
}

// invoicePaper is an invoice and who it is from.
type invoicePaper struct {
	id, partnerID, kind, periodKind, status, note, lead, leadUser string
	partner, contact, phone, email                                string
	start, end, created                                           time.Time
	total, payable                                                int64
	stored                                                        bool
}

func (v *invoicePaper) period() string {
	switch v.periodKind {
	case "week":
		return "Week of " + v.start.Format("02 Jan") + " – " + v.end.Format("02 Jan 2006")
	case "month":
		return v.start.Format("January 2006")
	}
	return v.start.Format("02 Jan") + " – " + v.end.Format("02 Jan 2006")
}

func (v *invoicePaper) reference() string {
	return "INV-" + v.created.In(zone).Format("200601") + "-" + strings.ToUpper(v.id[max(len(v.id)-6, 0):])
}

func (v *invoicePaper) typeName() string {
	if l, ok := rules.InvoiceTypes[v.kind]; ok {
		return l
	}
	return v.kind
}

func (s *Service) readInvoice(ctx context.Context, id string) (*invoicePaper, error) {
	v := &invoicePaper{}
	err := s.db.QueryRow(ctx, `
SELECT i.id, i.partner_id, i.invoice_type, i.period_kind, i.status, COALESCE(i.pl_note, ''), COALESCE(i.program_lead_staff_id, ''), COALESCE(sp.user_id, ''),
  COALESCE(NULLIF(p.name, ''), i.partner_id), COALESCE(p.contact_person, ''), COALESCE(p.phone, ''), COALESCE(p.email, ''),
  i.period_start, i.period_end, i.created_at, i.system_total, i.payable_amount, COALESCE(i.stored_name, '') <> ''
FROM partner_invoice i LEFT JOIN partner p ON p.id = i.partner_id LEFT JOIN staff_profile sp ON sp.id = i.program_lead_staff_id
WHERE i.id = $1`, id).Scan(&v.id, &v.partnerID, &v.kind, &v.periodKind, &v.status, &v.note, &v.lead, &v.leadUser, &v.partner, &v.contact, &v.phone, &v.email,
		&v.start, &v.end, &v.created, &v.total, &v.payable, &v.stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, pagegate.ErrNotAvailable
	}
	if err != nil {
		return nil, fmt.Errorf("partnerpayments: reading the invoice: %w", err)
	}
	return v, nil
}

// leadsOf are the Leads an invoice is with, by account and by name: the one
// it names, else every Lead of its schools.
func leadsOf(ctx context.Context, db schooldirectory.Querier, id, staffID, userID string) (users, names []string, err error) {
	if staffID != "" {
		var name string
		err := db.QueryRow(ctx, `SELECT COALESCE(name, '') FROM "user" WHERE id = $1`, userID).Scan(&name)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, fmt.Errorf("partnerpayments: reading the invoice's Lead: %w", err)
		}
		if name != "" {
			names = []string{name}
		}
		return []string{userID}, names, nil
	}
	leads, err := activities.LeadsOfInvoice(ctx, db, id)
	if err != nil {
		return nil, nil, err
	}
	for _, l := range leads {
		users = append(users, l.UserID)
		if l.Name != "" && !slices.Contains(names, l.Name) {
			names = append(names, l.Name)
		}
	}
	sort.Strings(names)
	return users, names, nil
}

// inCountry is whether the invoice's partner works in the country the
// reader works in.
func (s *Service) inCountry(ctx context.Context, p auth.Principal, partnerID string) (ok bool, err error) {
	if p.Country == nil {
		return true, nil
	}
	err = s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM partner ip WHERE ip.id = $1 AND `+registry.PartnerIn("ip", "$2")+`)`,
		partnerID, []string{p.Country.ID}).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("partnerpayments: reading the partner's country: %w", err)
	}
	return ok, nil
}

func (s *Service) invoicePage(ctx context.Context, p auth.Principal, path, id string) (*screensv1.GetPageResponse, error) {
	v, err := s.readInvoice(ctx, id)
	if err != nil {
		return nil, err
	}
	partners, err := partnerassigned.PartnerIDs(ctx, s.db, p)
	if err != nil {
		return nil, err
	}
	leads, names, err := leadsOf(ctx, s.db, v.id, v.lead, v.leadUser)
	if err != nil {
		return nil, err
	}
	own := in(partners, v.partnerID)
	if !own {
		addressed := p.ActiveRole == rules.Document.LeadRole && in(leads, p.UserID)
		if !addressed && !in(rules.Document.FinanceRoles, p.ActiveRole) {
			return nil, pagegate.ErrNotAvailable
		}
		ok, err := s.inCountry(ctx, p, v.partnerID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, pagegate.ErrNotAvailable
		}
	}
	lines, n, err := s.invoiceLines(ctx, v, budgetpage.CurrencyCode(p.Country))
	if err != nil {
		return nil, err
	}

	h := &screensv1.PageHeader{Eyebrow: "Partner invoice", Title: "Invoice " + v.reference(),
		Description: v.partner + " to Edify · " + v.typeName() + " · " + v.period()}
	document := ""
	switch {
	case own:
		h.BackLabel, h.BackHref = "My Plan", "/my-plan"
	case p.ActiveRole == rules.Document.LeadRole:
		h.BackLabel, h.BackHref = "Fund Approvals", "/fund-approvals"
		document = "/fund-approvals/invoices/" + v.id + "/download"
	default:
		h.BackLabel, h.BackHref = "Partner Payments", PagePath
		document = "/accounts/partner-invoices/" + v.id + "/download"
	}
	stage, ok := invoiceStages[v.status]
	if !ok {
		stage = [2]string{v.status, "info"}
	}
	h.Badges = []*screensv1.PageBadge{{Text: stage[0], Tone: stage[1]}}
	if v.stored && document != "" {
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "document", Label: "Attached Document", Enabled: true, Download: true, Href: document})
	}
	h.Actions = append(h.Actions, &screensv1.PageAction{Key: "print", Label: "Print", Enabled: true})

	blocks := []*screensv1.PageBlock{}
	if v.status == "returned_by_pl" && v.note != "" {
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Items: []*screensv1.PagePanelItem{
			{Kind: &screensv1.PagePanelItem_Text{Text: "Returned by the Programme Lead: " + v.note}, Tone: "danger"}}}}})
	}
	if v.status == "voided" && v.note != "" {
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Items: []*screensv1.PagePanelItem{
			{Kind: &screensv1.PagePanelItem_Text{Text: "Voided by the Accountant: " + v.note}, Tone: "danger"}}}}})
	}
	from := &screensv1.PageFact{Label: "From", Value: v.partner}
	if role := rules.Roles[p.ActiveRole]; role.PartnerLinks {
		from.Href = "/partners/" + url.PathEscape(v.partnerID)
	}
	to := "Edify"
	if len(names) > 0 {
		to += " · Programme Lead: " + strings.Join(names, ", ")
	} else {
		to += " · No Programme Lead holds these schools yet"
	}
	facts := []*screensv1.PageFact{from}
	for _, f := range [][2]string{{"Contact", v.contact}, {"Phone", v.phone}, {"Email", v.email}} {
		if f[1] != "" {
			facts = append(facts, &screensv1.PageFact{Label: f[0], Value: f[1]})
		}
	}
	payable := "Payable (less advances paid)"
	switch {
	case v.kind == "advance":
		payable = "Payable now (50%)"
	case v.payable == v.total:
		payable = "Payable in full"
	}
	for _, f := range [][2]string{{"To", to}, {"Raised", v.created.In(zone).Format("2 Jan 2006")}, {"Period", v.period()}, {"Instalment", v.typeName()},
		{"Activities", strconv.Itoa(n)}, {"Total cost", budgetpage.UGX(v.total)}, {payable, budgetpage.UGX(v.payable)}} {
		facts = append(facts, &screensv1.PageFact{Label: f[0], Value: f[1]})
	}
	blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Facts{Facts: &screensv1.PageFacts{Facts: facts}}}, lines)
	return &screensv1.GetPageResponse{Header: h, Blocks: blocks, WebPath: strings.TrimSuffix(path, "/")}, nil
}

// invoiceLines is each activity on the invoice, and the invoice's totals.
func (s *Service) invoiceLines(ctx context.Context, v *invoicePaper, currency string) (*screensv1.PageBlock, int, error) {
	rows, err := s.db.Query(ctx, `
SELECT a.scheduled_date, COALESCE(sc.id, ''), COALESCE(sc.school_id, ''), COALESCE(sc.name, cl.name, ''), COALESCE(sd.name, cd.name, ''),
  COALESCE(NULLIF(a.activity_name_snapshot, ''), ''), a.activity_type, COALESCE(a.delivery_contact_name, ''), a.status,
  (SELECT COUNT(*) FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined), i.planned_amount, i.payable_amount
FROM partner_invoice_item i JOIN activity a ON a.id = i.activity_id
LEFT JOIN school sc ON sc.id = a.school_id LEFT JOIN district sd ON sd.id = sc.district_id
LEFT JOIN cluster cl ON cl.id = a.cluster_id LEFT JOIN district cd ON cd.id = cl.district_id AND sc.id IS NULL
WHERE i.invoice_id = $1 ORDER BY a.scheduled_date, i.id`, v.id)
	if err != nil {
		return nil, 0, fmt.Errorf("partnerpayments: reading the invoice's work: %w", err)
	}
	dash := func(t string) *screensv1.PageCell {
		if t == "" {
			t = "—"
		}
		return cell(t)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*screensv1.PageRow, error) {
		var at *time.Time
		var school, code, place, district, name, kind, by, status string
		var files int
		var planned, payable int64
		if err := row.Scan(&at, &school, &code, &place, &district, &name, &kind, &by, &status, &files, &planned, &payable); err != nil {
			return nil, err
		}
		day, evidence := "", "None yet"
		if at != nil {
			day = at.In(zone).Format("2 Jan 2006")
		}
		if files > 0 {
			evidence = strconv.Itoa(files) + " file"
			if files > 1 {
				evidence += "s"
			}
		}
		if school != "" {
			code = closedschools.SchoolCode(code)
		}
		if name == "" {
			name = kind
			if l, ok := rules.ActivityTypes[kind]; ok {
				name = l
			}
		}
		where := dash(place)
		where.Strong = true
		return &screensv1.PageRow{Cells: []*screensv1.PageCell{dash(day), dash(code), where, dash(district), cell(name), dash(by), workStage(status),
			cell(evidence), cell(amount(planned)), cell(amount(payable))}}, nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("partnerpayments: reading the invoice's work: %w", err)
	}
	t := &screensv1.PageTable{Title: "Work on this invoice", Count: fmt.Sprintf("%d activit%s", len(list), plural(len(list))), Rows: list,
		Columns: []*screensv1.PageColumn{{Label: "Date"}, {Label: "School ID"}, {Label: "School / cluster"}, {Label: "District"}, {Label: "Work"}, {Label: "Delivered by"},
			{Label: "Status"}, {Label: "Evidence"}, {Label: "Cost (" + currency + ")", Numeric: true}, {Label: "Payable (" + currency + ")", Numeric: true}}}
	if len(list) == 0 {
		t.EmptyMessage = "No activities on this invoice. A returned invoice gives its activities back to be invoiced again."
	} else {
		total := make([]*screensv1.PageCell, len(t.Columns))
		for i := range total {
			total[i] = cell("")
		}
		total[2] = &screensv1.PageCell{Text: "Total", Strong: true}
		total[8] = &screensv1.PageCell{Text: amount(v.total), Strong: true}
		total[9] = &screensv1.PageCell{Text: amount(v.payable), Strong: true}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: total})
	}
	t.Footnote = "Work completed with its evidence and verified by Impact Assessment is paid in full, less any 50% advance already paid, once the Programme Lead confirms this invoice."
	if v.kind == "advance" {
		t.Footnote = "The 50% advance is paid on scheduled work once the Programme Lead confirms this invoice. The rest is invoiced after each activity is completed with its evidence and verified by Impact Assessment."
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}, len(list), nil
}
