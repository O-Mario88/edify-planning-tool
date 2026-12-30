package regional

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// A gap is a problem somebody was asked about: its figure when it was asked,
// the figure to reach, and whether it was solved or only closed.

// Gap is one follow-up's.
type Gap struct {
	Task, Issue, Ask, Finding, Unit, Outcome, Note string
	Higher                                         bool
	Before, Wanted, Latest                         *float64
	LatestOn, SettledAt                            *time.Time
}

// How a follow-up ended for its problem.
const (
	Watching = "watching"
	Solved   = "solved"
	Closed   = "closed"
)

// The states of a problem after its follow-up was accepted.
var outcomes = map[string][2]string{Watching: {"Closed, still watched", "warning"}, Solved: {"Solved", "success"}, Closed: {"Closed by decision", "neutral"}}

// Figure is a warning's figure in words.
func Figure(v *float64, unit string) string {
	switch {
	case v == nil:
		return none
	case unit == "%":
		return percent(v)
	case unit == "points":
		return trim(*v) + " points"
	case unit == "":
		return fmt.Sprintf("%.2f", *v)
	}
	return trim(*v) + " " + unit
}

func trim(v float64) string {
	return strings.TrimSuffix(fmt.Sprintf("%.1f", math.Round(v*10)/10), ".0")
}

// Problem is a warning as it stands, for a follow-up about it: the one named,
// or, where none is, the gravest nobody was asked about yet that the person
// answers for. found is false where the figures show none.
func (s *Service) Problem(ctx context.Context, p auth.Principal, region, country, key, person string) (x Issue, found bool, err error) {
	q := url.Values{"region": {region}}
	if country != "" {
		q.Set("country", country)
	}
	v, err := s.open(ctx, p, page{permission: orgstructure.TasksAssign}, Root+"/warnings", q)
	if err != nil {
		return x, false, err
	}
	list, err := v.issues()
	if err != nil {
		return x, false, err
	}
	for _, x := range list {
		if key != "" && x.Key != key || person != "" && x.Owner.UserID != person || country != "" && !strings.EqualFold(x.Country.Code, country) || key == "" && x.Asked != nil {
			continue
		}
		return x, true, nil
	}
	return Issue{}, false, nil
}

// Reread is a problem's figures today, for the daily look at the follow-ups
// that were closed before it was solved.
func (s *Service) Reread(ctx context.Context, st *orgstructure.Structure, region orgstructure.Region, fy string) ([]Issue, error) {
	v := &view{Access: st.Access(auth.Principal{}), ctx: ctx, s: s, region: region, regions: []orgstructure.Region{region}, countries: region.Countries, allowed: region.Countries, today: s.today(), fy: fy, path: Root + "/warnings", query: url.Values{}}
	return v.readings()
}

// Better is whether a problem is over: its figure can be read, and raises no
// warning.
func (x Issue) Better() bool { return x.Now != nil && !x.Bad }

const gapSQL = `SELECT g.task_id, g.issue, g.ask, g.finding, g.unit, g.outcome, g.outcome_note, g.higher, g.before::float8, g.wanted::float8, g.latest::float8, g.latest_on, g.settled_at FROM org_structure.gap g JOIN org_structure.task t ON t.task_id = g.task_id WHERE `

// ReadGaps are the problems behind some follow-ups.
func ReadGaps(ctx context.Context, q orgstructure.Querier, where string, args ...any) (map[string]Gap, error) {
	rows, err := q.Query(ctx, gapSQL+where, args...)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the problems asked about: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Gap, error) {
		var g Gap
		return g, r.Scan(&g.Task, &g.Issue, &g.Ask, &g.Finding, &g.Unit, &g.Outcome, &g.Note, &g.Higher, &g.Before, &g.Wanted, &g.Latest, &g.LatestOn, &g.SettledAt)
	})
	if err != nil {
		return nil, fmt.Errorf("regional: reading the problems asked about: %w", err)
	}
	out := map[string]Gap{}
	for _, g := range list {
		out[g.Task] = g
	}
	return out, nil
}

// moved is a gap's figure since it was asked about: 54% → 62%.
func (g Gap) moved() *screensv1.PageCell {
	if g.Before == nil {
		return cell(none)
	}
	out := cell(Figure(g.Before, g.Unit) + " then, " + Figure(g.Latest, g.Unit) + " now")
	if g.Latest != nil && *g.Latest != *g.Before {
		out.Tone = map[bool]string{true: "success", false: "danger"}[(*g.Latest > *g.Before) == g.Higher]
	}
	return out
}

// solvedCell is whether the problem is solved, apart from whether the task is
// done.
func (g Gap) solvedCell() *screensv1.PageCell {
	if s, ok := outcomes[g.Outcome]; ok {
		return badge(s[0], s[1])
	}
	return badge("Not solved yet", "warning")
}

// panel is the problem on its follow-up's own page.
func (g Gap) panel() *screensv1.PageBlock {
	facts := []*screensv1.PageFact{{Label: "Problem", Value: IssueName(g.Issue)}, {Label: "When asked", Value: Figure(g.Before, g.Unit)}, {Label: "To reach", Value: Figure(g.Wanted, g.Unit)},
		{Label: "Now", Value: Figure(g.Latest, g.Unit) + map[bool]string{true: ", read on " + when(g.LatestOn)}[g.LatestOn != nil]}, {Label: "Is it solved?", Value: g.solvedCell().GetText()}}
	if g.Outcome != "" {
		facts = append(facts, &screensv1.PageFact{Label: "Decided", Value: when(g.SettledAt)})
	}
	if g.Note != "" {
		facts = append(facts, &screensv1.PageFact{Label: "Note", Value: g.Note})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Facts{Facts: &screensv1.PageFacts{Facts: facts}}}
}

// raiseAgain is where a corrective action follows an explanation that was
// accepted while the problem stands.
func raiseAgain(t Task, g Gap, country string) *screensv1.PageAction {
	q := url.Values{"issue": {g.Issue}, "ask": {"correct"}, "region": {t.RegionID}, "person": {t.Assignee}, "follows": {t.ID}}
	if country != "" {
		q.Set("country", country)
	}
	return desk.Button("Assign corrective action", Root+"/tasks/raise?"+q.Encode(), true)
}

// gapsOf are the problems behind a list of tasks.
func (v *view) gapsOf(list []Task) (map[string]Gap, error) {
	ids := make([]string, len(list))
	for i, t := range list {
		ids[i] = t.ID
	}
	return ReadGaps(v.ctx, v.s.db, `g.task_id = ANY($1)`, ids)
}

// YearOf is the fiscal year a problem's figures belong to.
func YearOf(at time.Time) string { return schooldirectory.OperationalFY(at) }

// codeOf is a country's code by its name in a task's scope.
func (v *view) codeOf(names []string) string {
	if len(names) != 1 {
		return ""
	}
	for _, c := range v.region.Countries {
		if slices.Contains(names, c.Name) {
			return c.Code
		}
	}
	return ""
}
