package todos

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/escalations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// The RVP's and the Country Director's executive rows (todo_service
// _rvp_todos and _strategy_note_todos), and the Country Director's turn of
// the builders other roles share.

const (
	rvpRole = "RegionalVicePresident"
	cdRole  = "CountryDirector"
	// rvpPending is a budget submitted to the RVP.
	rvpPending = "submitted_to_rvp"
	// strategyOpen is an RVP strategy note the Country Director has not
	// acted on.
	strategyOpen = "open"
	// strategyNoteLimit is how many notes the queue lists.
	strategyNoteLimit = 8
	// strategyInstructionLength is how much of a note's instruction its
	// row describes.
	strategyInstructionLength = 180
)

// rvpTodos is _rvp_todos: every General Budget and Country Annual Budget of
// the operational year submitted to the RVP, in every country (the RVP is a
// regional role), then the escalations and the leave the RVP decides.
func rvpTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != rvpRole {
		return nil, nil
	}
	approval := func(id, title, description, linked, url string) todo {
		shape, _, _ := strings.Cut(url, "?")
		return todo{ID: id, Title: title, Description: description, Category: "Approvals", Priority: "high",
			StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "warning", DueLabel: "—", DueTone: "neutral",
			Actionable: true, Linked: linked, ActionLabel: "Review", ActionURL: url, Shape: shape, Due: &r.today}
	}
	rows, err := s.db.Query(ctx, `SELECT id, month_key, total_amount, activity_count FROM monthly_work_plan_budget
WHERE fy = $1 AND status = $2 ORDER BY month_key ASC`, r.fy, rvpPending)
	if err != nil {
		return nil, err
	}
	type budget struct {
		id, month  string
		total      int64
		activities int
	}
	budgets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (budget, error) {
		var b budget
		return b, row.Scan(&b.id, &b.month, &b.total, &b.activities)
	})
	if err != nil {
		return nil, err
	}
	var out []todo
	for _, b := range budgets {
		out = append(out, approval("rvp-mwpb-"+b.id, "Review General Budget "+b.month, homecountry.Currency+" "+thousands(int(b.total))+" across "+
			strconv.Itoa(b.activities)+" plan-backed activities awaits your approval.", "General Budget · "+b.month, "/country-budget/"))
	}
	// An unordered queryset in the existing builder: the order rows were
	// filed in.
	rows, err = s.db.Query(ctx, `SELECT id, fy, total_amount FROM country_annual_budget
WHERE fy = $1 AND status = $2 ORDER BY created_at ASC, id ASC`, r.fy, rvpPending)
	if err != nil {
		return nil, err
	}
	annual, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var id, fy string
		var total int64
		if err := row.Scan(&id, &fy, &total); err != nil {
			return todo{}, err
		}
		return approval("rvp-annual-"+id, "Review Country Annual Budget FY "+fy, homecountry.Currency+" "+thousands(int(total))+
			" annual baseline awaiting approval — approval locks the baseline.", "Annual Budget · FY "+fy, "/dashboard?view=operations"), nil
	})
	if err != nil {
		return nil, err
	}
	rows, err = s.db.Query(ctx, `SELECT DISTINCT fy FROM hr_strategic_priority WHERE level = 'country' AND country_id = $1 AND cycle_id IS NOT NULL
AND status <> 'published' AND fy >= $2 ORDER BY fy`, homecountry.Name, r.fy)
	if err != nil {
		return nil, err
	}
	years, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, fy := range years {
		a, err := targets.ReadAgreement(ctx, s.db, fy)
		if err != nil {
			return nil, err
		}
		if a != nil && a.Waits() {
			annual = append(annual, approval("rvp-priorities-"+fy, "Agree "+homecountry.Name+"'s Priorities FY "+fy,
				"The Country Director has confirmed every figure and publishes them once you agree.", "Country Priorities · FY "+fy, "/strategic-priorities?fy="+fy))
		}
	}
	raised, err := vicePresidentEscalations(ctx, s, r)
	if err != nil {
		return nil, err
	}
	leave, err := leaveTodos(ctx, s, r)
	return slices.Concat(out, annual, raised, leave), err
}

// vicePresidentEscalations are the open escalations the reader decides, by
// the rule the Escalations page uses, the longest waiting first.
func vicePresidentEscalations(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	open, err := s.escalations(ctx, `status <> 'resolved' AND raised_by_user_id IS DISTINCT FROM $1 ORDER BY created_at, id LIMIT 50`, r.p.UserID)
	if err != nil {
		return nil, err
	}
	var out []todo
	for _, e := range open {
		_, err := escalations.ForDecider(ctx, s.db, r.p, e.id, false)
		var refused *escalations.RaiseError
		if errors.As(err, &refused) {
			continue
		}
		if err != nil {
			return nil, err
		}
		t := asked("esc-decide-"+e.id, "Decide an Escalation", e.raiser+" asks: "+e.subject, "Leadership", "high", e.subject, "Decide", "/escalations")
		t.StatusKey, t.StatusLabel, t.StatusTone = "waiting_me", "Waiting on Me", "warning"
		t.DueLabel, t.Due = e.days(r.now)+"d open", &r.today
		if escalations.Overdue(e.status, e.severity, e.created, r.now) {
			t.StatusKey, t.StatusLabel, t.StatusTone, t.DueTone = "overdue", "Overdue", "danger", "danger"
		}
		out = append(out, t)
	}
	return out, nil
}

// strategyNoteTodos is _strategy_note_todos: the RVP's open strategy notes
// addressed to the Country Director, or to no one, eight of them.
func strategyNoteTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != cdRole {
		return nil, nil
	}
	// An unordered queryset in the existing builder: the order notes were
	// written in.
	rows, err := s.db.Query(ctx, `SELECT id, priority_label, scope, instruction, deadline FROM rvp_strategy_note
WHERE status = $1 AND (responsible_cd_id = $2 OR responsible_cd_id IS NULL)
ORDER BY created_at ASC, id ASC LIMIT $3`, strategyOpen, r.p.UserID, strategyNoteLimit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (todo, error) {
		var id, label, scope, instruction string
		var deadline *time.Time
		if err := row.Scan(&id, &label, &scope, &instruction, &deadline); err != nil {
			return todo{}, err
		}
		t := todo{ID: "strategy-note-" + id, Title: "Act on RVP guidance — " + label, Description: firstRunes(instruction, strategyInstructionLength),
			Category: "Strategy", Priority: "high", StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "info",
			DueLabel: "—", DueTone: "neutral", Actionable: true, Linked: scope, ActionLabel: "Open",
			ActionURL: "/dashboard", Shape: "/dashboard", Due: &r.today}
		if deadline != nil {
			t.Due = dateOf(*deadline)
			t.DueLabel, t.DueTone = t.Due.Format("Jan 02"), "warning"
		}
		return t, nil
	})
}

// firstRunes is Python's s[:n].
func firstRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// cdOr is cd for the Country Director and other for everyone else.
func cdOr(cd, other builder) builder {
	return func(ctx context.Context, s *Service, r *reader) ([]todo, error) {
		if r.role == cdRole {
			return cd(ctx, s, r)
		}
		return other(ctx, s, r)
	}
}
