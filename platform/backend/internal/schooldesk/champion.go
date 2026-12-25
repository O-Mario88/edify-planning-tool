package schooldesk

import (
	"context"
	"slices"
	"strconv"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreoversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
)

// Graduating a Core school to Champion, or turning its candidacy down
// (champion_services.ChampionEligibilityService, champion_review_drawer).

const (
	candidatesPath = "/core-schools/champion-candidates"
	coreGate       = "/core-schools"

	graduate = "graduate"
	turnDown = "reject"

	notTheirs = "This school sits in another staff member's portfolio, so the graduation decision is theirs. " +
		"You can review the score here and raise it with them."
	noCandidate = "This school has no live Core package and confirmed SSA to score."
	notReady    = "This school does not meet every graduation requirement yet, so it cannot be graduated."
)

func (s *Service) championRoutes() []desk.Route {
	const id = "/core-schools/([^/]+)"
	return []desk.Route{
		{Path: id + "/champion-review", Gate: coreGate, Drawer: s.championDrawer, Save: s.decideChampion},
		{Path: id + "/champion-approve", Gate: coreGate, Drawer: s.championDrawer, Save: s.graduate},
		{Path: id + "/champion-reject", Gate: coreGate, Drawer: s.championDrawer, Save: s.turnDown},
	}
}

// mayDecideChampion is may_write_school, or assert_may_write_school's
// open_to: a school nobody holds has no owner to ask.
func mayDecideChampion(c *desk.Call, scope schooldirectory.Scope, id string) (bool, error) {
	if schoolprofile.MayWriteSchool(scope, id) {
		return true, nil
	}
	held := scope
	held.CountryScope, held.SchoolIDs = false, nil
	return schooldirectory.RecordVisible(c, c.Pool, c.Person, held, id, schoolprofile.MayTakeSchools(c.Person.ActiveRole))
}

func (s *Service) championDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	sc, scope, err := open(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	m, judged, err := coreoversight.ChampionReview(c, c.Pool, sc.Code, schooldirectory.OperationalFY(c.Now))
	if err != nil {
		return nil, err
	}
	title := "Graduation review for " + sc.Name
	if !judged {
		return desk.Informs(title, "", desk.Line(noCandidate)), nil
	}
	figure := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	mark := func(ok bool) string {
		if ok {
			return "Met"
		}
		return "Not met"
	}
	verdict := "Insufficient margins"
	if m.Eligible {
		verdict = "Graduation ready"
	}
	items := []*desk.Item{
		desk.Facts("Candidate score", figure(m.Score)+" /100", "Verdict", verdict),
		desk.Line("Graduation formula weights"),
		desk.Lines("Latest SSA average (40% weight)", figure(m.LatestAvg)+" / 10.0",
			"Improvement delta (25% weight)", say("%+.1f average improvement", m.Delta),
			"Intervention balance (15% weight)", "Lowest score: "+figure(m.LowestScore),
			"Package completion (10% weight)", say("%d / %d slots completed", m.Completed, m.Total),
			"Evidence/IA quality (5% weight)", figure(m.EvidencePct)+"% validated",
			"Repeat SSA performance (5% weight)", say("%d SSA records", m.Assessments)),
		desk.Line("Graduation gate checklist"),
		desk.Lines("Latest SSA average score ≥ 8.0", say("%s (%s / 8.0)", mark(m.LatestAvg >= 8), figure(m.LatestAvg)),
			"No intervention score below 7.0", say("%s (Lowest: %s)", mark(m.LowestScore >= 7), figure(m.LowestScore)),
			"All 8 package slots (4 visits + 4 trainings) closed", say("%s (%d / 8)", mark(m.Completed >= 8), m.Completed)),
	}
	may, err := mayDecideChampion(c, scope, sc.ID)
	if err != nil {
		return nil, err
	}
	if !may {
		return desk.Informs(title, "", append(items, desk.Line(notTheirs))...), nil
	}
	choices := []*screensv1.DrawerOption{{Label: "Choose…"}}
	if m.Eligible {
		choices = append(choices, &screensv1.DrawerOption{Value: graduate, Label: "Graduate school"})
	}
	choices = append(choices, &screensv1.DrawerOption{Value: turnDown, Label: "Reject candidacy"})
	return desk.Form(title, "", "Record decision", append(items, desk.Select("decision", "Decision", "", true, choices))...), nil
}

func (s *Service) decideChampion(c *desk.Call) (desk.Answer, error) {
	switch c.Values.Text("decision") {
	case graduate:
		return s.graduate(c)
	case turnDown:
		return s.turnDown(c)
	}
	return desk.Answer{}, desk.Refuse("Choose whether to graduate the school or reject its candidacy.")
}

// candidate is the school a decision is about, for someone who may decide it.
func candidate(c *desk.Call, doing string) (*school, error) {
	sc, scope, err := open(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	may, err := mayDecideChampion(c, scope, sc.ID)
	if err != nil {
		return nil, err
	}
	if !may {
		return nil, desk.Refuse("You can only %s a school in your own portfolio. This one belongs to another staff member — "+
			"ask its owner, or a country role, to act.", doing)
	}
	return sc, nil
}

func (s *Service) graduate(c *desk.Call) (desk.Answer, error) {
	sc, err := candidate(c, "graduate")
	if err != nil {
		return desk.Answer{}, err
	}
	m, judged, err := coreoversight.ChampionReview(c, c.Q, sc.Code, schooldirectory.OperationalFY(c.Now))
	if err != nil {
		return desk.Answer{}, err
	}
	if !judged || !m.Eligible {
		return desk.Answer{}, desk.Refuse(notReady)
	}
	var done bool
	if _, err := c.One(`SELECT gateway_desk.decide_champion($1, 'Champion', $2, $3)`, []any{sc.ID, c.Person.UserID, c.Now}, &done); err != nil {
		return desk.Answer{}, err
	}
	if !done {
		return desk.Answer{}, desk.Refuse("Failed to graduate school.")
	}
	if _, err := c.Exec(`SELECT gateway_desk.save_school($1, $2, false, $3)`, sc.ID, map[string]any{"school_type": "champion"}, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "School successfully graduated to Champion Status!", Redirect: coreGate}, nil
}

func (s *Service) turnDown(c *desk.Call) (desk.Answer, error) {
	sc, err := candidate(c, "review the candidacy of")
	if err != nil {
		return desk.Answer{}, err
	}
	var done bool
	if _, err := c.One(`SELECT gateway_desk.decide_champion($1, 'Not Eligible', $2, $3)`, []any{sc.ID, c.Person.UserID, c.Now}, &done); err != nil {
		return desk.Answer{}, err
	}
	if !done {
		return desk.Answer{}, desk.Refuse("Failed to reject candidacy.")
	}
	return desk.Answer{Message: "Candidacy proposal rejected.", Redirect: coreGate}, nil
}

// drawCandidates gives the queue's rows their Review, and records the
// schools it lists as Potential Champions, as evaluate_all does.
func (s *Service) drawCandidates(d *desk.Desk) {
	d.Draw(candidatesPath, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		desk.Tables(page, func(t *screensv1.PageTable) {
			if n := len(t.GetColumns()); n == 0 || t.Columns[n-1].Label != "Review Action" {
				return
			}
			for _, r := range t.GetRows() {
				if cells := r.GetCells(); len(cells) > 1 && cells[0].GetText() != "—" {
					cells[len(cells)-1].Text = ""
					desk.Act(r, desk.Button("Review", "/core-schools/"+cells[0].GetText()+"/champion-review", true))
				}
			}
		})
		list, err := coreoversight.ChampionCandidates(c, c.Pool, schooldirectory.OperationalFY(c.Now))
		if err != nil {
			return err
		}
		codes := []string{}
		for _, m := range list {
			if m.Waits() && !slices.Contains(codes, m.Code) {
				codes = append(codes, m.Code)
			}
		}
		if len(codes) == 0 {
			return nil
		}
		ctx := context.WithoutCancel(c)
		if err := desk.Write(ctx, c.Pool, `SELECT gateway_desk.mark_potential_champions($1)`, codes); err != nil {
			c.Logger().WarnContext(ctx, "the Potential Champions were not recorded", "error", err.Error())
		}
		return nil
	})
}
