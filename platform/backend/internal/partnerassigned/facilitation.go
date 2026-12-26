package partnerassigned

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// The part of the partner's My Plan that carries money, drawn for whoever
// leads the organisation: the clusters it facilitates
// (apps.clusters.facilitation.facilitated_clusters), the trainings and
// meetings it is paid to facilitate, and where its invoices stand
// (partner_invoices.partner_payment_tracker).

// Facilitation is one training or meeting the organisation facilitates.
type Facilitation struct {
	ActivityID, Training, Place, District, Facilitator, Officer, Status string
	Day                                                                 *time.Time
	// Editable is work whose facilitator can still be renamed.
	Editable bool
	Fee      int64
	// Invoice says where the fee's invoice stands; Instalment is the one
	// that may be raised now ("" for none).
	Invoice, Instalment string
}

// Facilitated reads what the organisations facilitate.
type Facilitated func(ctx context.Context, db schooldirectory.Querier, partners []string) ([]Facilitation, error)

type facilitatedCluster struct {
	name, district, officer string
	schools, sessions       int
	assigned, next          *time.Time
}

type raisedInvoice struct {
	id, kind, period, status, note string
	start, end, created            time.Time
	amount                         int64
}

type partnerMoney struct {
	clusters  []facilitatedCluster
	trainings []Facilitation
	invoices  []raisedInvoice
}

// invoicesShown is partner_payment_tracker's own cap.
const invoicesShown = 12

func (s *Service) readMoney(ctx context.Context, partners []string) (partnerMoney, error) {
	var m partnerMoney
	rows, err := s.db.Query(ctx, `SELECT c.name, COALESCE(d.name, ''), c.facilitator_assigned_at,
  (SELECT count(*) FROM school s WHERE s.cluster_id = c.id AND s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened')),
  COALESCE((SELECT u.name FROM staff_profile p JOIN "user" u ON u.id = p.user_id
    WHERE c.responsible_staff_id IN (p.id, p.user_id) AND u.name <> '' ORDER BY p.id LIMIT 1),
   (SELECT u.name FROM staff_profile p JOIN "user" u ON u.id = p.user_id
    WHERE c.facilitator_assigned_by IN (p.id, p.user_id) AND u.name <> '' ORDER BY p.id LIMIT 1), ''),
  COALESCE(w.n, 0), w.first
FROM cluster c LEFT JOIN district d ON d.id = c.district_id
LEFT JOIN (SELECT cluster_id, count(*) AS n, min(planned_date) AS first FROM activity
  WHERE school_id IS NULL AND deleted_at IS NULL AND facilitating_partner_id = ANY($1)
    AND status IN ('planned', 'scheduled', 'rescheduled') GROUP BY cluster_id) w ON w.cluster_id = c.id
WHERE c.deleted_at IS NULL AND c.facilitating_partner_id = ANY($1) ORDER BY c.name`, partners)
	if err != nil {
		return m, fmt.Errorf("partnerassigned: reading the clusters facilitated: %w", err)
	}
	if m.clusters, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (facilitatedCluster, error) {
		var c facilitatedCluster
		return c, r.Scan(&c.name, &c.district, &c.assigned, &c.schools, &c.officer, &c.sessions, &c.next)
	}); err != nil {
		return m, fmt.Errorf("partnerassigned: reading the clusters facilitated: %w", err)
	}
	if s.facilitated != nil {
		if m.trainings, err = s.facilitated(ctx, s.db, partners); err != nil {
			return m, err
		}
	}
	rows, err = s.db.Query(ctx, `SELECT id, invoice_type, period_kind, period_start, period_end, status, COALESCE(pl_note, ''), created_at, payable_amount
FROM partner_invoice WHERE partner_id = ANY($1) ORDER BY created_at DESC LIMIT $2`, partners, invoicesShown)
	if err != nil {
		return m, fmt.Errorf("partnerassigned: reading the invoices: %w", err)
	}
	if m.invoices, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (raisedInvoice, error) {
		var i raisedInvoice
		return i, r.Scan(&i.id, &i.kind, &i.period, &i.start, &i.end, &i.status, &i.note, &i.created, &i.amount)
	}); err != nil {
		return m, fmt.Errorf("partnerassigned: reading the invoices: %w", err)
	}
	return m, nil
}

func dayOr(day *time.Time, otherwise string) string {
	if day == nil {
		return otherwise
	}
	return day.Format("2 Jan 2006")
}

func (m partnerMoney) clusterBlocks(query url.Values) []*screensv1.PageBlock {
	if len(m.clusters) == 0 {
		return nil
	}
	const param = "facilitated_clusters_page"
	pg := tablepager.Paginate(len(m.clusters), rules.PageSize, query, param)
	out := []*screensv1.PageRow{}
	for _, c := range m.clusters[pg.Start:pg.End] {
		assigned := "—"
		if c.assigned != nil {
			assigned = c.assigned.In(zone).Format("2 Jan 2006")
		}
		out = append(out, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: collapse(c.name)}, {Text: or(c.district, "—")},
			{Text: strconv.Itoa(c.schools)}, {Text: or(c.officer, "—")}, {Text: assigned}, {Text: strconv.Itoa(c.sessions)},
			{Text: dayOr(c.next, "Not planned yet")}}})
	}
	columns := []string{"Cluster", "District", "Schools", "Edify Officer", "Assigned", "Sessions Planned", "Next Session"}
	head := plainPanel("Clusters You Facilitate (" + strconv.Itoa(len(m.clusters)) + ")")
	head.GetPanel().Subtitle = "Edify staff plan each training and meeting and carry its logistics. You facilitate, and are paid the facilitation fee for each."
	return paged([]*screensv1.PageBlock{head, table(columns, len(columns), out)}, len(m.clusters), query, param)
}

func paged(blocks []*screensv1.PageBlock, total int, query url.Values, param string) []*screensv1.PageBlock {
	if p := tablepager.Panel(total, rules.PageSize, query, param); p != nil {
		blocks = append(blocks, p)
	}
	return blocks
}

func (m partnerMoney) trainingBlocks(query url.Values) []*screensv1.PageBlock {
	if len(m.trainings) == 0 {
		return nil
	}
	const param = "training_facilitations_page"
	pg := tablepager.Paginate(len(m.trainings), rules.PageSize, query, param)
	out := []*screensv1.PageRow{}
	for _, t := range m.trainings[pg.Start:pg.End] {
		who := &screensv1.PageCell{Text: or(t.Facilitator, nobodyNamed)}
		if t.Editable {
			who.Actions = []*screensv1.PageAction{{Key: "button", Label: who.Text, Enabled: true, Drawer: true,
				Href: "/partner/activities/" + t.ActivityID + "/delivered-by"}}
			who.Text = ""
		}
		act := &screensv1.PageCell{Text: "—"}
		if t.Instalment != "" && t.Day != nil {
			label := "Invoice 50%"
			switch {
			case strings.Contains(t.Invoice, "in full"):
				label = "Invoice in full"
			case t.Instalment == "clearance":
				label = "Invoice balance"
			}
			act = &screensv1.PageCell{Actions: []*screensv1.PageAction{{Key: "button", Label: label, Enabled: true, Drawer: true,
				Href: invoiceDrawer + "?period_kind=month&instalment=" + t.Instalment + "&anchor=" + t.Day.Format(time.DateOnly)}}}
		}
		out = append(out, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: or(collapse(t.Training), "Training")}, {Text: or(collapse(t.Place), "—")},
			{Text: or(t.District, "—")}, {Text: dayOr(t.Day, "Not dated")}, who, {Text: or(t.Officer, "—")}, {Text: t.Status},
			{Text: homecountry.Currency + " " + ugx(t.Fee)}, {Text: t.Invoice}, act}})
	}
	columns := []string{"Training", "Cluster / School", "District", "Training Date", "Facilitator", "Edify Officer", "Status",
		"Facilitation Fee", "Invoice", "Actions"}
	return paged([]*screensv1.PageBlock{plainPanel("Training and Meeting Facilitation (" + strconv.Itoa(len(m.trainings)) + ")"),
		table(columns, len(columns)-1, out)}, len(m.trainings), query, param)
}

// words are the invoice as the organisation reads it: what it is, and where
// it stands.
func (i raisedInvoice) words() (what, stage, tone string) {
	kind := "Completed Work Invoice"
	if i.kind == "advance" {
		kind = "50% Advance Invoice"
	}
	period := i.start.Format("02 Jan") + " – " + i.end.Format("02 Jan 2006")
	switch i.period {
	case "week":
		period = "Week of " + period
	case "month":
		period = i.start.Format("January 2006")
	}
	switch i.status {
	case "submitted_to_pl":
		stage, tone = "With your Program Lead", "info"
	case "confirmed_by_pl":
		stage, tone = "PL-confirmed — with the accountant", "info"
	case "returned_by_pl":
		stage, tone = "Returned — correct and resubmit", "danger"
		if i.note != "" {
			stage = "Returned — " + i.note
		}
	case "voided":
		stage, tone = "Voided — its work was cancelled", "danger"
		if i.note != "" {
			stage = "Voided — " + i.note
		}
	case "paid":
		stage, tone = "Paid", "success"
	default:
		stage, tone = i.status, "info"
	}
	return kind + " · " + period, stage, tone
}

// reference is invoice_reference: the month it was raised and the end of its
// id.
func (i raisedInvoice) reference() string {
	return "INV-" + i.created.UTC().Format("200601") + "-" + strings.ToUpper(i.id[max(0, len(i.id)-6):])
}

func (m partnerMoney) invoiceBlocks() []*screensv1.PageBlock {
	if len(m.invoices) == 0 {
		return nil
	}
	head := plainPanel("Invoices & Payments")
	head.GetPanel().Subtitle = "50% advance on scheduled work · paid in full once the work is completed with its evidence and IA verifies it. Open an invoice to read or print it."
	out := []*screensv1.PageRow{}
	for _, i := range m.invoices {
		what, stage, tone := i.words()
		out = append(out, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: i.reference(), Href: "/partner-invoices/" + i.id},
			{Text: what}, {Text: stage, Tone: tone}, {Text: ugx(i.amount)}}})
	}
	return []*screensv1.PageBlock{head, table([]string{"Invoice", "For", "Stage", "Amount (" + homecountry.Currency + ")"}, 3, out)}
}
