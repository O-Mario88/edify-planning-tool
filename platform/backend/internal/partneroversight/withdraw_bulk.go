package partneroversight

// Withdrawing the ticked schools at once (oversight_views.
// partner_bulk_withdrawal_view over _bulk_withdrawal_plan and
// apps.partners.bulk_withdrawal): the drawer that previews each one and asks
// once for the reason, the explanation and what happens next, and its save,
// which runs the single withdrawal (or the CCEO's request) for each in its
// own transaction and says what happened to every school. One school the
// service refuses does not undo the others. Go makes the save only when it
// makes every school's withdrawal: a school it would hand on hands on the
// whole save, before anything is written.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
)

// BulkPath is the drawer's path.
const BulkPath = "/partner-oversight/withdraw/bulk"

const (
	maxBulkWithdrawals = 100
	bulkWithdraw       = "withdraw"
	bulkRequest        = "request"
	bulkPaid           = "It has been paid or closed and can no longer be withdrawn."
	withdrawNotInTeam  = "That assignment is not in your team."
)

// bulkRow is one ticked hand-over and what confirming does to it: withdraw,
// request, or a reason it is left.
type bulkRow struct {
	assignmentID, school, mode string
	it                         *item
	pv                         preview
}

func (r bulkRow) actionable() bool { return r.mode == bulkWithdraw || r.mode == bulkRequest }

// cleanIDs is clean_ids: the ticked ids, once each, in the order ticked.
func cleanIDs(raw []string) ([]string, error) {
	seen := map[string]bool{}
	ids := []string{}
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, refused("Tick the schools to withdraw first.")
	}
	if len(ids) > maxBulkWithdrawals {
		return nil, refused("Withdraw at most %d schools at a time.", maxBulkWithdrawals)
	}
	return ids, nil
}

// bulkIDs reads the ticked ids from the drawer's query, one comma list as
// the bar sends it.
func bulkIDs(raw string) []string { return strings.Split(raw, ",") }

// bulkGate is the view's door for the reader, as the single save's.
func (s *Service) bulkGate(p auth.Principal) (Role, bool) {
	if !pageaccess.CanOpen(p.ActiveRole, false, WithdrawPath) {
		return Role{}, false
	}
	role, ok := rules.Roles[p.ActiveRole]
	if !ok || p.Acting != nil || p.InActingAppointment || (p.Country != nil && p.Country.FromRegistry()) ||
		p.ActiveRole == "ProjectCoordinator" {
		return Role{}, false
	}
	return role, true
}

// bulkPlan is _bulk_withdrawal_plan.
func (s *Service) bulkPlan(ctx context.Context, p auth.Principal, role Role, ids []string) ([]bulkRow, error) {
	now := s.now()
	rows := make([]bulkRow, 0, len(ids))
	for _, id := range ids {
		it, err := s.itemInScope(ctx, p, role.Lens, id, now)
		if err != nil {
			return nil, err
		}
		if it == nil {
			rows = append(rows, bulkRow{assignmentID: id, mode: withdrawNotInTeam})
			continue
		}
		if it.projectID != "" && !directsProjects(p) {
			name, err := s.projectNamed(ctx, it)
			if err != nil {
				return nil, err
			}
			rows = append(rows, bulkRow{assignmentID: id, school: it.schoolName,
				mode: first(name, "A Special Project") + "'s work: only its Project Coordinator can withdraw it."})
			continue
		}
		pv, err := s.previewOf(ctx, it)
		if err != nil {
			return nil, err
		}
		row := bulkRow{assignmentID: id, school: it.schoolName, it: it, pv: pv}
		switch {
		case !pv.available:
			row.mode = bulkPaid
		case mustRequest(p.ActiveRole, pv):
			row.mode = bulkRequest
		default:
			row.mode = bulkWithdraw
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// BulkDrawer draws the drawer for the ticked ids (one comma list).
// ErrDetailHandOn is a drawer Go does not draw.
func (s *Service) BulkDrawer(ctx context.Context, p auth.Principal, rawIDs string) (*screensv1.PageDrawer, error) {
	role, ok := s.bulkGate(p)
	if !ok {
		return nil, ErrDetailHandOn
	}
	ids, err := cleanIDs(bulkIDs(rawIDs))
	if err != nil {
		return nil, ErrDetailHandOn
	}
	rows, err := s.bulkPlan(ctx, p, role, ids)
	if err != nil {
		return nil, err
	}
	partners, err := s.bulkPartners(ctx)
	if err != nil {
		return nil, err
	}
	return bulkDrawer(rows, partners), nil
}

// bulkPartners is the active partners by name, a hundred at most.
func (s *Service) bulkPartners(ctx context.Context) ([]*screensv1.DrawerOption, error) {
	rows, err := s.db.Query(ctx, `SELECT id, COALESCE(name, '') FROM partner WHERE active_status AND deleted_at IS NULL
ORDER BY name LIMIT $1`, replacementLimit)
	if err != nil {
		return nil, fmt.Errorf("partneroversight: the partners: %w", err)
	}
	defer rows.Close()
	out := []*screensv1.DrawerOption{{Label: "Choose the partner taking these on…"}}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("partneroversight: the partners: %w", err)
		}
		out = append(out, &screensv1.DrawerOption{Value: id, Label: name})
	}
	return out, rows.Err()
}

// bulkDrawer is bulk_withdrawal_drawer.html as the feed reads it: a list
// whose every row is a label and a value is lines, any other list its
// rows' text.
func bulkDrawer(rows []bulkRow, partners []*screensv1.DrawerOption) *screensv1.PageDrawer {
	w := rules.Work.Withdrawal
	d := &screensv1.PageDrawer{Title: "Withdraw selected schools", HasRequired: true, CancelLabel: "Cancel"}
	if len(rows) > 0 {
		d.Subtitle = strconv.Itoa(len(rows)) + " selected"
	}
	type line struct{ label, value string }
	schools, extra := []line{}, false
	var withdraws, requests int
	var planned, removed int64
	for _, r := range rows {
		label := first(r.school, "Unknown school")
		if r.it != nil {
			label += " · " + r.pv.partner
		}
		value := "Not included"
		switch r.mode {
		case bulkWithdraw:
			value, withdraws = r.pv.kindLabel, withdraws+1
		case bulkRequest:
			value, requests = "Request to Program Lead", requests+1
		}
		schools = append(schools, line{strings.Join(strings.Fields(label), " "), value})
		if !r.actionable() {
			schools, extra = append(schools, line{label: r.mode}), true
		}
		if r.actionable() {
			planned += r.pv.plannedCost
			removed += r.pv.budgetRemoved
		}
	}
	// adjacent: the row's two parts sit side by side in the markup, which
	// the feed reads apart (" · ") where a lower-case word meets a capital.
	list := func(lines []line, asText, adjacent bool) []*screensv1.DrawerItem {
		if !asText {
			facts := make([]*screensv1.PageFact, 0, len(lines))
			for _, l := range lines {
				facts = append(facts, &screensv1.PageFact{Label: l.label, Value: l.value})
			}
			return []*screensv1.DrawerItem{{Kind: &screensv1.DrawerItem_Lines{Lines: &screensv1.PageFacts{Facts: facts}}}}
		}
		out := []*screensv1.DrawerItem{}
		for _, l := range lines {
			out = append(out, dText(rowText(l.label, l.value, adjacent)))
		}
		return out
	}
	d.Items = append([]*screensv1.DrawerItem{dHeading("Schools")}, list(schools, extra, false)...)
	if withdraws+requests == 0 {
		return d
	}
	impact := []line{{"Planned cost on this work", homecountry.Currency + " " + intcomma(planned)}, {"Leaves the live budget", homecountry.Currency + " " + intcomma(removed)}}
	if requests > 0 {
		impact = append(impact, line{label: fmt.Sprintf("%d already scheduled by the partner: your Program Lead decides those.", requests)})
	}
	d.Items = append(d.Items, dHeading("Impact"))
	d.Items = append(d.Items, list(impact, requests > 0, true)...)
	reasons := []*screensv1.DrawerOption{{Label: "Choose a reason…"}}
	for _, c := range w.ReasonChoices {
		reasons = append(reasons, &screensv1.DrawerOption{Value: c[0], Label: c[1]})
	}
	dispositions := []*screensv1.DrawerOption{}
	for _, c := range w.DispositionChoices {
		dispositions = append(dispositions, &screensv1.DrawerOption{Value: c[0], Label: c[1]})
	}
	limit := func(n int32) *int32 { return &n }
	d.Items = append(d.Items,
		dField(&screensv1.DrawerField{Name: "reason_category", Label: "Reason", Kind: "select", Required: true,
			Help: "One reason for every school selected. Decides whether it counts against the partner's performance.", Options: reasons}),
		dField(&screensv1.DrawerField{Name: "partner_facing_reason", Label: "Explanation for the partner", Kind: "textarea",
			Required: true, Placeholder: "Why this work is being withdrawn and what happens next", MaxLength: limit(600)}),
		dField(&screensv1.DrawerField{Name: "internal_note", Label: "Internal note (optional)", Kind: "textarea",
			Placeholder: "Staff only, never shown to the partner", MaxLength: limit(2000)}),
		dField(&screensv1.DrawerField{Name: "disposition", Label: "What happens next", Kind: "select", Required: true,
			Value: returnToPlanning, Options: dispositions}),
		dField(&screensv1.DrawerField{Name: "replacement_partner_id", Label: "Replacement partner", Kind: "select",
			ShowWhen: []*screensv1.DrawerCondition{{Field: "disposition", Values: []string{reassignPartner}}}, Options: partners}),
	)
	d.CanSubmit = true
	switch {
	case withdraws > 0 && requests > 0:
		d.SubmitLabel = fmt.Sprintf("Withdraw %d · request %d", withdraws, requests)
	case requests > 0:
		d.SubmitLabel = fmt.Sprintf("Send %d to Program Lead", requests)
	default:
		d.SubmitLabel = fmt.Sprintf("Withdraw %d school%s", withdraws, plural(withdraws))
	}
	return d
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// bulkOutcome is BulkOutcome.
type bulkOutcome struct {
	school, outcome, message string
}

// BulkSave saves the drawer for the ticked ids and answers the view's
// message, and whether anything moved. ErrDetailHandOn is a save Go does
// not make; nothing has been written then.
func (s *Service) BulkSave(ctx context.Context, pool *pgxpool.Pool, notices *notificationcenter.Writer, logger *slog.Logger,
	recaller Recaller, p auth.Principal, rawIDs string, f WithdrawForm) (string, bool, error) {
	role, ok := s.bulkGate(p)
	if !ok || recaller == nil {
		return "", false, ErrDetailHandOn
	}
	ids, err := cleanIDs(bulkIDs(rawIDs))
	if err != nil {
		return "", false, err
	}
	// The form posts the schools the drawer could act on.
	drawn, err := s.bulkPlan(ctx, p, role, ids)
	if err != nil {
		return "", false, err
	}
	posted := []string{}
	for _, r := range drawn {
		if r.actionable() {
			posted = append(posted, r.assignmentID)
		}
	}
	if ids, err = cleanIDs(posted); err != nil {
		return "", false, err
	}
	plan, err := s.bulkPlan(ctx, p, role, ids)
	if err != nil {
		return "", false, err
	}
	// Every school's withdrawal prepared before any is written: one Go
	// would hand on hands the whole save on.
	type step struct {
		row      bulkRow
		prepared *withdrawal
		refusal  string
	}
	steps := make([]step, 0, len(plan))
	for _, r := range plan {
		st := step{row: r}
		if r.mode == bulkWithdraw {
			if err := withdrawable(r.it, r.pv, recaller); err != nil {
				return "", false, err
			}
			st.prepared, err = s.prepareWithdrawal(ctx, p, recaller, r.it, r.pv, f)
			var refusal *SendError
			switch {
			case errors.As(err, &refusal):
				st.prepared, st.refusal = nil, refusal.Message
			case err != nil:
				return "", false, err
			}
		}
		steps = append(steps, st)
	}
	now := s.now()
	w := rules.Work.Withdrawal
	outcomes := make([]bulkOutcome, 0, len(steps))
	for _, st := range steps {
		school := st.row.school
		switch {
		case !st.row.actionable():
			outcomes = append(outcomes, bulkOutcome{school, "skipped", st.row.mode})
			continue
		case st.refusal != "":
			outcomes = append(outcomes, bulkOutcome{school, "skipped", st.refusal})
			continue
		}
		var answer string
		if st.row.mode == bulkRequest {
			_, err = s.requestWithdrawal(ctx, pool, notices, logger, p, st.row.it, st.row.pv, f, now)
		} else {
			answer, err = s.commitWithdrawal(ctx, pool, notices, logger, recaller, p, st.prepared,
				first(w.Labels[st.prepared.kind], st.prepared.kind), now)
		}
		var refusal *SendError
		switch {
		case errors.As(err, &refusal):
			outcomes = append(outcomes, bulkOutcome{school, "skipped", refusal.Message})
		case errors.Is(err, ErrDetailHandOn):
			// Changed since it was prepared (dated, undated or withdrawn by
			// someone else): left, with the others already written.
			outcomes = append(outcomes, bulkOutcome{school, "skipped", "This school could not be withdrawn here."})
		case err != nil:
			return "", false, err
		case st.row.mode == bulkRequest:
			outcomes = append(outcomes, bulkOutcome{school, "requested", ""})
		default:
			outcomes = append(outcomes, bulkOutcome{school, "withdrawn", answer})
		}
	}
	return bulkMessage(outcomes)
}

// bulkMessage is summary and the view's "Not withdrawn: …" tail.
func bulkMessage(outcomes []bulkOutcome) (string, bool, error) {
	var withdrawn, requested, skipped int
	left := []string{}
	for _, o := range outcomes {
		switch o.outcome {
		case "withdrawn":
			withdrawn++
		case "requested":
			requested++
		default:
			skipped++
			left = append(left, first(o.school, "a school")+" ("+o.message+")")
		}
	}
	parts := []string{}
	if withdrawn > 0 {
		parts = append(parts, fmt.Sprintf("Withdrew %d school%s", withdrawn, plural(withdrawn)))
	}
	if requested > 0 {
		if len(parts) > 0 {
			parts = append(parts, fmt.Sprintf("sent %d to your Program Lead for a decision", requested))
		} else {
			parts = append(parts, fmt.Sprintf("Sent %d to your Program Lead for a decision", requested))
		}
	}
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d not withdrawn", skipped))
	}
	message := first(strings.Join(parts, ", "), "Nothing was withdrawn") + "."
	if len(left) > 0 {
		message += " Not withdrawn: " + strings.Join(left, "; ")
	}
	moved := withdrawn+requested > 0
	if !moved {
		// The drawer stays open on bulk_withdrawal_result.html: the summary,
		// then each school with its reason, read as the feed reads text.
		lines := []string{message}
		for _, o := range outcomes {
			lines = append(lines, first(o.school, "Unknown school")+" — "+o.message)
		}
		message = strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
	}
	return message, moved, nil
}

// rowText is a row's text as the feed reads it (page_blocks.Node.text):
// parts set apart by whitespace join with a space; parts side by side join
// with " · " where a lower-case word meets a capital, and run together
// otherwise.
func rowText(label, value string, adjacent bool) string {
	switch {
	case value == "":
		return strings.TrimSpace(label)
	case !adjacent:
		return strings.TrimSpace(label + " " + value)
	}
	last, _ := utf8.DecodeLastRuneInString(label)
	next, _ := utf8.DecodeRuneInString(value)
	if unicode.IsLower(last) && unicode.IsUpper(next) {
		return label + " · " + value
	}
	return label + value
}
