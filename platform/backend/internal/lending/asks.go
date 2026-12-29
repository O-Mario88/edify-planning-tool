package lending

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

// ask is one thing that waits for a person: the lender's Home and the To-Do
// list read the same ones.
type ask struct {
	ID, About, What, By, Tone, Link string
	Due                             *time.Time
	Act                             *screensv1.PageAction
}

func dueIn(d, on time.Time) (string, string) {
	switch n := int(d.Sub(on).Hours() / 24); {
	case n < 0:
		return plural(-n, "day late", "days late"), "rose"
	case n == 0:
		return "Today", "amber"
	case n == 1:
		return "Tomorrow", "amber"
	}
	return d.Format("2 Jan"), "slate"
}

// asks are what a lender has to do: answer Edify first, then late payments,
// then those that fall due this week.
func (s *Service) asks(ctx context.Context, p auth.Principal, list []Loan) ([]ask, error) {
	on := today(s.now())
	out := []ask{}
	if p.ActiveRole == roleLender {
		ids, err := btportfolio.MfiIDs(ctx, s.pool, p.UserID)
		if err != nil {
			return nil, err
		}
		rows, err := s.pool.Query(ctx, trancheSQL+`f.mfi_id = ANY($1) AND t.reconciliation_status = 'awaiting_lender' ORDER BY t.value_date, t.id`, ids)
		if err != nil {
			return nil, fmt.Errorf("lending: reading the money sent: %w", err)
		}
		sent, err := pgx.CollectRows(rows, pgx.RowToStructByPos[tranche])
		if err != nil {
			return nil, fmt.Errorf("lending: reading the money sent: %w", err)
		}
		for _, x := range sent {
			m, err := ledger.ParseMoney(x.Amount)
			if err != nil {
				return nil, err
			}
			link := PartnersPath + "/" + x.Lender
			out = append(out, ask{ID: "money-" + x.ID, About: "Money from Edify", What: "Say that " + amount(m) + " sent on " + day(&x.On) + " arrived", By: "Today", Tone: "amber", Link: link, Due: &on,
				Act: button("", "Answer", PartnersPath+"/money/"+x.ID+"/answer", true)})
		}
	}
	questions, err := s.questions(ctx, idsOf(list), true)
	if err != nil {
		return nil, err
	}
	for _, l := range list {
		link := LoansPath + "/" + l.ID
		if l.Salesforce == "returned" {
			out = append(out, ask{ID: "correct-" + l.ID, About: l.School, What: "Correct the loan: " + l.SentBack, By: "Today", Tone: "amber", Link: link, Due: &on, Act: button("", "Correct", link+"/correct", true)})
		}
		if q, ok := questions[l.ID]; ok {
			out = append(out, ask{ID: "reply-" + l.ID, About: l.School, What: "Edify asked: " + q, By: "Today", Tone: "amber", Link: link, Due: &on, Act: button("", "Reply", link+"/note", true)})
		}
	}
	sent, err := s.referred(ctx, p)
	if err != nil {
		return nil, err
	}
	out = append(out, sent...)
	due := slices.DeleteFunc(slices.Clone(list), func(l Loan) bool {
		return !l.Ledger || l.Status == defaulted || !l.Late() && (l.NextDue == nil || l.NextDue.After(on.AddDate(0, 0, dueSoonIn)))
	})
	slices.SortStableFunc(due, func(a, b Loan) int { return b.DaysLate - a.DaysLate })
	for _, l := range due {
		x := ask{ID: "pay-" + l.ID, About: l.School, Link: LoansPath + "/" + l.ID, Act: button("", "Record payment", LoansPath+"/pay?loan="+l.ID, false)}
		if l.Late() {
			x.What, x.Due = amount(l.Overdue)+" is overdue", l.LateSince
		} else {
			x.What, x.Due = amount(l.NextAmount)+" falls due", l.NextDue
		}
		x.By, x.Tone = dueIn(*x.Due, on)
		out = append(out, x)
	}
	return out, nil
}

// referred are the schools Edify sent a lender that it accepted and has not
// paid out yet.
func (s *Service) referred(ctx context.Context, p auth.Principal) ([]ask, error) {
	a := &btportfolio.Args{}
	where, err := btportfolio.ReferralsWhere(ctx, s.pool, p, s.now(), a)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT r.id, k.school_id, s.name, COALESCE(q.label, '') FROM bt_finance_referral r JOIN bt_case k ON k.id = r.case_id JOIN school s ON s.id = k.school_id LEFT JOIN bt_loan_purpose q ON q.id = r.purpose_id
WHERE `+where+` AND r.status = 'accepted' AND NOT EXISTS (SELECT 1 FROM bt_mfi_loan l WHERE l.referral_id = r.id) ORDER BY r.created_at, r.id LIMIT 50`, *a...)
	if err != nil {
		return nil, fmt.Errorf("lending: reading the schools sent: %w", err)
	}
	out := []ask{}
	var id, school, name, purpose string
	if _, err := pgx.ForEachRow(rows, []any{&id, &school, &name, &purpose}, func() error {
		out = append(out, ask{ID: "referred-" + id, About: name, What: "Add the loan once it is paid out: " + purpose, By: "When paid", Tone: "slate", Link: LoansPath, Act: button("", addLoan, addPath+"?school="+school, false)})
		return nil
	}); err != nil {
		return nil, fmt.Errorf("lending: reading the schools sent: %w", err)
	}
	return out, nil
}

// questions are the loans whose last message came from the other side, with
// its words.
func (s *Service) questions(ctx context.Context, ids []string, fromEdify bool) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT x.loan_id, x.reason FROM (SELECT DISTINCT ON (h.loan_id) h.loan_id, h.reason, h.changed_by, l.mfi_id FROM bt_loan_status_history h JOIN bt_mfi_loan l ON l.id = h.loan_id
  WHERE h.dimension = 'note' AND h.loan_id = ANY($1) ORDER BY h.loan_id, h.effective_at DESC, h.id) x
WHERE EXISTS (SELECT 1 FROM bt_mfi_membership m WHERE m.user_id = x.changed_by AND m.mfi_id = x.mfi_id) = $2`, ids, !fromEdify)
	if err != nil {
		return nil, fmt.Errorf("lending: reading the messages: %w", err)
	}
	out := map[string]string{}
	var id, words string
	if _, err := pgx.ForEachRow(rows, []any{&id, &words}, func() error { out[id] = words; return nil }); err != nil {
		return nil, fmt.Errorf("lending: reading the messages: %w", err)
	}
	return out, nil
}

// Waiting is what loans ask of a person on their To-Do list.
func (s *Service) Waiting(ctx context.Context, p auth.Principal) ([]todos.Ask, error) {
	on := today(s.now())
	shaped := func(id, title, about, label, link string, due *time.Time) todos.Ask {
		shape := LoansPath
		if strings.HasPrefix(link, LoansPath+"/") {
			shape += "/{id}"
		}
		return todos.Ask{ID: "loan-" + id, Title: title, Linked: about, Label: label, URL: link, Due: due, Category: "Business Transformation", Shape: shape}
	}
	out := []todos.Ask{}
	switch p.ActiveRole {
	case roleLender, roleOfficer:
		list, err := Read(ctx, s.pool, p, s.now(), nil)
		if err != nil {
			return nil, err
		}
		asks, err := s.asks(ctx, p, list)
		for _, a := range asks {
			if strings.HasPrefix(a.ID, "correct-") {
				continue // The list has its own row for a loan sent back.
			}
			// The list links to the loan, whose first button is the action.
			out = append(out, shaped(a.ID, a.What, a.About, a.Act.Label, a.Link, a.Due))
		}
		return out, err
	case rolePL:
		list, err := Read(ctx, s.pool, p, s.now(), func(*btportfolio.Args) string {
			return " AND EXISTS (SELECT 1 FROM bt_loan_verification_requirement q WHERE q.loan_id = l.id AND q.status IN ('needs_scheduling', 'scheduled', 'overdue'))"
		})
		if err != nil {
			return nil, err
		}
		for _, l := range list {
			// A Program Lead is told only of what their officer has left a month.
			if l.ToVerify(on) && l.UseDue.Before(on.AddDate(0, -1, 0)) {
				out = append(out, shaped("use-"+l.ID, "Check what the loan paid for: "+l.Use, l.School, "Record check", LoansPath+"/"+l.ID, l.UseDue))
			}
		}
		return s.paperAsks(ctx, p, out)
	case roleCCEO, roleIA:
		return s.paperAsks(ctx, p, out)
	case roleBTO, "CountryDirector":
		list, err := Read(ctx, s.pool, p, s.now(), nil)
		if err != nil {
			return nil, err
		}
		for _, x := range distinct(list, func(l Loan) [2]string { return [2]string{l.MfiID, l.Mfi} }) {
			if n := late(of(list, x[0])); n > 0 {
				out = append(out, shaped("late-"+x[0], plural(n, "loan is", "loans are")+" more than "+strconv.Itoa(lateEnough)+" days late", x[1], "Open", LoansPath+"?show=overdue&mfi="+x[0], &on))
			}
		}
		if p.ActiveRole != roleBTO {
			return out, nil
		}
		answers, err := s.questions(ctx, idsOf(list), false)
		if err != nil {
			return nil, err
		}
		for _, l := range list {
			if words, ok := answers[l.ID]; ok {
				out = append(out, shaped("answer-"+l.ID, l.Mfi+" wrote: "+words, l.School, "Open", LoansPath+"/"+l.ID, &on))
			}
		}
	}
	return out, nil
}

// paperAsks are the requirements that wait for Impact Assessment, or that it
// sent back to the person who recorded them.
func (s *Service) paperAsks(ctx context.Context, p auth.Principal, out []todos.Ask) ([]todos.Ask, error) {
	add := func(id, title, about, label, show string) {
		at := btpages.GovernmentPath + "?show=" + show
		out = append(out, todos.Ask{ID: "paper-" + id, Title: title, Linked: about, Label: label, URL: at, Category: "Business Transformation", Shape: btpages.GovernmentPath})
	}
	if p.ActiveRole == roleIA {
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(DISTINCT c.school_id) FROM bt_school_compliance_assessment a JOIN bt_case c ON c.id = a.case_id JOIN bt_compliance_requirement q ON q.id = a.requirement_id AND q.active
 JOIN school s ON s.id = c.school_id AND s.deleted_at IS NULL AND s.operational_status = 'active' WHERE a.ia_status = 'pending' AND a.status NOT IN ('unknown', 'not_assessed')`).Scan(&n); err != nil {
			return nil, fmt.Errorf("lending: counting the requirements to confirm: %w", err)
		}
		if n > 0 {
			add("confirm", "Confirm government requirements", plural(n, "school", "schools"), "Confirm", "waiting")
		}
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT s.id, s.name, string_agg(q.label || ': ' || a.ia_note, '. ' ORDER BY q.label) FROM bt_school_compliance_assessment a JOIN bt_case c ON c.id = a.case_id JOIN bt_compliance_requirement q ON q.id = a.requirement_id AND q.active
 JOIN school s ON s.id = c.school_id AND s.deleted_at IS NULL WHERE a.ia_status = 'returned' AND a.assessed_by = $1 GROUP BY s.id, s.name ORDER BY s.name, s.id LIMIT 20`, p.UserID)
	type sentBack struct{ ID, Name, Note string }
	list, err := gather[sentBack](rows, err, "the requirements sent back")
	for _, x := range list {
		add("back-"+x.ID, "Correct what was sent back. "+x.Note, x.Name, "Correct", "unknown")
	}
	return out, err
}

// ── messages about a loan ───────────────────────────────────────────────────

func (s *Service) noteDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	l, err := s.asked(c)
	if err != nil {
		return nil, err
	}
	title, start := "Write to Edify", ""
	if !lender(c.Person.ActiveRole) {
		title, start = "Ask "+l.Mfi, about(l)
	}
	items := []*desk.Item{}
	last, err := s.questions(c, []string{l.ID}, lender(c.Person.ActiveRole))
	if err != nil {
		return nil, err
	}
	if words, ok := last[l.ID]; ok {
		items = append(items, desk.Note("They wrote: "+words, "info"))
		start = ""
	}
	return desk.Form(title, l.School+", "+l.Ref, "Send", append(items, desk.Area("words", "Message", start, true, 500, ""))...), nil
}

func (s *Service) note(c *desk.Call) (desk.Answer, error) {
	l, err := s.asked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	words := strings.TrimSpace(c.Values.Text("words"))
	if words == "" {
		return desk.Answer{}, desk.Refuse("Write the message.")
	}
	if len([]rune(words)) > 500 {
		return desk.Answer{}, desk.Refuse("Keep the message under 500 letters.")
	}
	lends := lender(c.Person.ActiveRole)
	var to []string
	name := l.Mfi
	if lends {
		name = "Edify"
		to, err = c.Holders(roleBTO, "")
	} else {
		to, err = lenderTeam(c, l.MfiID, l.Officer)
	}
	if err != nil {
		return desk.Answer{}, err
	}
	if len(to) == 0 {
		return desk.Answer{}, desk.Refuse("Nobody at %s has an account to read this.", name)
	}
	if _, err := c.Exec(`INSERT INTO bt_loan_status_history (id, created_at, updated_at, loan_id, dimension, previous_value, new_value, reason, changed_by, effective_at)
VALUES ($1, $2, $2, $3, 'note', '', 'sent', $4, $5, $2)`, cuid.New(), c.Now, l.ID, words, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("bt.loan.note", "MfiLoan", l.ID, map[string]any{"words": words}); err != nil {
		return desk.Answer{}, err
	}
	title := "Edify asks about " + l.School
	if lends {
		title = l.Mfi + " wrote about " + l.School
	}
	return desk.Answer{Message: "Sent to " + name + "."}, c.Trigger(desk.Notice{Event: "bt.loan.note", Category: btCategory, Priority: "medium", Kind: "MfiLoan", ID: l.ID, Sender: c.Person.UserID, Title: title, Body: words}, to...)
}
