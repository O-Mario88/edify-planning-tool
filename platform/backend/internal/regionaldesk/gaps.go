package regionaldesk

import (
	"errors"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A follow-up that starts from a problem the figures show. The form is
// already written: what stands behind, what is asked, by when. The task moves
// as any other; the problem keeps its own end, so that a follow-up that was
// closed is never read as a problem that was solved.

// asks are the three things to ask for: the button, the name, what the person
// is told and what they deliver.
var asks = map[string]struct{ submit, name, heading, deliver string }{
	"follow":  {"Send follow-up", "Follow up", "Follow-up from the Regional Vice President", "A written answer: where it stands and what happens next"},
	"explain": {"Request explanation", "Request explanation", "The Regional Vice President asks for an explanation", "The reasons, the corrective action you propose and the day it will be right"},
	"correct": {"Assign corrective action", "Corrective action", "Corrective action from the Regional Vice President", "The correction made, with its evidence"},
}

func hidden(name, value string) *desk.Item {
	return desk.Field(&desk.F{Kind: "hidden", Name: name, Value: value})
}

// problem is the warning a form was opened on.
func (s *Service) problem(c *desk.Call, region string) (regional.Issue, bool, error) {
	q := c.Query
	x, found, err := s.Region.Problem(c, c.Person, region, q.Get("country"), q.Get("issue"), q.Get("person"))
	if errors.Is(err, pagegate.ErrNotAvailable) {
		return x, false, desk.Refuse(desk.NoPage)
	}
	return x, found, err
}

func (s *Service) raiseForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, r, err := region(c, orgstructure.TasksAssign)
	if err != nil {
		return nil, err
	}
	ask := c.Query.Get("ask")
	kind, ok := asks[ask]
	if !ok {
		ask, kind = "follow", asks["follow"]
	}
	x, found, err := s.problem(c, r.ID)
	if err != nil {
		return nil, err
	}
	people := reportChoices(reports(c, a, r))
	person := c.Query.Get("person")
	if !people.Has(person) {
		person = ""
	}
	title, text, due, urgency := "", "", c.Today().AddDate(0, 0, 7), "normal"
	items := []*desk.Item{}
	if found {
		title, text, due = cut(x.What, 200), x.Ask, c.Today().AddDate(0, 0, x.Days)
		if ask == "correct" {
			text += " Then carry the correction out by the day given, and send what shows it."
		}
		if x.Grave {
			urgency = "high"
		}
		if x.Asked != nil {
			items = append(items, desk.Note(x.Asked.Who+" was already asked about this and answers by "+dayWords(x.Asked.Due)+". Send a reminder from that follow-up unless you want a second one.", "warning"))
		}
		items = append(items, desk.Line(x.Data), hidden("about", x.Key))
	} else {
		items = append(items, desk.Line("The figures show no open problem here, so the message is yours to write."))
	}
	countries := []string{}
	if in := countryOf(a.Countries(r.ID, orgstructure.TasksAssign), c.Query.Get("country")); in.ID != "" {
		countries = []string{in.ID}
	}
	items = append(items, desk.Select("person", "To", person, true, people.Options("Choose a direct report")), desk.Input("text", "title", "Subject", title, true),
		desk.Area("description", "Message", text, true, 4000, ""), desk.Input("text", "deliverable", "What you expect back", kind.deliver, true),
		desk.Day("due_date", "Answer by", due.Format(time.DateOnly), true, ""), desk.Select("urgency", "Urgency", urgency, true, urgencies.Options("")),
		desk.Tick("evidence", "Evidence is required", ask == "correct", ""), hidden("countries", strings.Join(countries, ",")), hidden("priority", ""))
	return desk.Form(kind.name, r.Name, kind.submit, items...), nil
}

func countryOf(list []orgstructure.Country, code string) orgstructure.Country {
	if i := slices.IndexFunc(list, func(k orgstructure.Country) bool { return code != "" && strings.EqualFold(k.Code, code) }); i >= 0 {
		return list[i]
	}
	return orgstructure.Country{}
}

func (s *Service) saveRaise(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	a, r, err := region(c, orgstructure.TasksAssign)
	if err != nil {
		return none, err
	}
	ask := c.Query.Get("ask")
	kind, ok := asks[ask]
	if !ok {
		ask, kind = "follow", asks["follow"]
	}
	follows := c.Query.Get("follows")
	if follows != "" {
		t, err := readTask(c, follows, false)
		if err != nil {
			return none, err
		}
		if t.Assigner != c.Person.UserID && !t.leads || t.Region != r.ID {
			return none, desk.Refuse(desk.NoPage)
		}
	}
	about := c.Values.Text("about")
	x, found := regional.Issue{}, false
	if about != "" {
		c.Query.Set("issue", about)
		// The figures are read again: what is kept is how they stand now.
		if x, found, err = s.problem(c, r.ID); err != nil {
			return none, err
		}
	}
	made, out, err := s.create(c, follows, kind.heading)
	if err != nil {
		return none, err
	}
	out.Message = strings.Replace(out.Message, "Task assigned to", "Sent to", 1)
	if !found {
		return out, nil
	}
	in := countryOf(a.Countries(r.ID, orgstructure.TasksAssign), x.Country.Code)
	if _, err := c.Exec(`INSERT INTO org_structure.gap (task_id, country_id, issue, ask, finding, unit, higher, before, wanted, latest, latest_on, created_at)
 VALUES ($1, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7, $8::float8, $9::float8, $8::float8, $10::date, $11)`, made, in.ID, x.Key, ask, x.What+". "+x.Data, x.Unit, x.Higher, x.Now, x.Wanted, c.Today(), c.Now); err != nil {
		return none, err
	}
	if follows != "" {
		// The new follow-up watches the same problem from here on.
		if _, err := c.Exec(`UPDATE org_structure.gap SET outcome = 'closed', outcome_note = 'A corrective action follows it', settled_by = $2, settled_at = $3 WHERE task_id = $1 AND outcome = 'watching'`, follows, c.Person.UserID, c.Now); err != nil {
			return none, err
		}
	}
	return out, c.Audit("regional_task.problem", "ExtraAssignment", made, map[string]any{"problem": x.Key, "asked": ask, "figure": regional.Figure(x.Now, x.Unit), "wanted": regional.Figure(x.Wanted, x.Unit), "country": x.Country.Code})
}

// gapOf is the problem behind a task, if it has one.
func gapOf(c *desk.Call, id string) (regional.Gap, bool, error) {
	list, err := regional.ReadGaps(c, c.Q, `g.task_id = $1`, id)
	if err != nil {
		return regional.Gap{}, false, err
	}
	g, ok := list[id]
	return g, ok, nil
}

func figures(g regional.Gap) *desk.Item {
	return desk.Lines("When asked", regional.Figure(g.Before, g.Unit), "To reach", regional.Figure(g.Wanted, g.Unit), "Now", regional.Figure(g.Latest, g.Unit))
}

// explainForm asks for an explanation's three parts instead of one box.
func explainForm(c *desk.Call, t task) *screensv1.PageDrawer {
	help := "Optional."
	if t.EvidenceRequired {
		help = "This needs evidence: a file, a link or a note."
	}
	return desk.Form("Answer", t.Title, "Send answer", desk.Area("why", "Why it is so", "", true, 2000, ""), desk.Area("plan", "What you will do about it", "", true, 1500, ""),
		desk.Day("right_by", "The day it will be right", "", true, ""), pickFile("evidence_file", "Evidence file", help), desk.Input("text", "evidence_uri", "Evidence link", "", false), desk.Area("evidence_note", "Evidence note", "", false, 2000, ""))
}

func (s *Service) submitGap(c *desk.Call) (desk.Answer, error) {
	if g, about, err := gapOf(c, c.Args[0]); err != nil {
		return desk.Answer{}, err
	} else if about && g.Ask == "explain" {
		why, err := must(c, "why", "Say why it is so.", 2000)
		if err != nil {
			return desk.Answer{}, err
		}
		plan, err := must(c, "plan", "Say what you will do about it.", 1500)
		if err != nil {
			return desk.Answer{}, err
		}
		by, err := day(c, "right_by", "Give the day it will be right.")
		if err != nil {
			return desk.Answer{}, err
		}
		if by.Before(c.Today()) {
			return desk.Answer{}, desk.Refuse("Give a day from today on.")
		}
		c.Values["outcome"] = "Why: " + why + "\n\nWhat we will do: " + plan + "\n\nRight by: " + dayWords(by) + "."
	}
	return s.moves("submit", "Submitted for review.")(c)
}

// The three ends a problem can have when its follow-up is accepted.
var endings = desk.Choices{{regional.Watching, "Close the follow-up and keep watching the figure"}, {regional.Closed, "Close it by decision, and stop watching"}}

func (s *Service) acceptGap(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	g, about, err := gapOf(c, c.Args[0])
	if err != nil {
		return none, err
	}
	done := "Accepted."
	end := ""
	if about {
		end = c.Values.Text("end")
		switch now, better, err := s.look(c, c.Args[0]); {
		case err != nil:
			return none, err
		case better:
			end, done = regional.Solved, "Accepted. The figure is right again, so the problem is solved."
			g.Latest = now
		case !endings.Has(end):
			return none, desk.Refuse("Say what happens to the problem: its figure is not right yet.")
		case end == regional.Closed && c.Values.Text("note") == "":
			return none, desk.Refuse("Say why it is closed while the figure is not right.")
		case end == regional.Watching:
			g.Latest, done = now, "Accepted. The figure is watched, and you are told when it is right."
		}
	}
	out, err := s.moves("verify", done)(c)
	if err != nil || !about {
		return out, err
	}
	_, err = c.Exec(`UPDATE org_structure.gap SET outcome = $2, outcome_note = $3, latest = COALESCE($4::float8, latest), latest_on = $5::date, settled_by = $6, settled_at = $7 WHERE task_id = $1`,
		c.Args[0], end, cut(c.Values.Text("note"), 1000), g.Latest, c.Today(), c.Person.UserID, c.Now)
	return out, err
}

func closeGapForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := readTask(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Close by decision", t.Title, "Stop watching", desk.Line("The problem stays on record as not solved. The figure can still raise a warning."), desk.Area("note", "Why", "", true, 1000, "")), nil
}

func (s *Service) saveClose(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	t, err := readTask(c, c.Args[0], true)
	if err != nil {
		return none, err
	}
	if t.Assigner != c.Person.UserID && !t.leads {
		return none, desk.Refuse("You did not send this follow-up.")
	}
	why, err := must(c, "note", "Say why.", 1000)
	if err != nil {
		return none, err
	}
	n, err := c.Exec(`UPDATE org_structure.gap SET outcome = 'closed', outcome_note = $2, settled_by = $3, settled_at = $4 WHERE task_id = $1 AND outcome = 'watching'`, t.ID, why, c.Person.UserID, c.Now)
	if err != nil {
		return none, err
	}
	if n == 0 {
		return none, desk.Refuse("This problem is not watched now.")
	}
	return desk.Answer{Message: "Closed by decision."}, c.Audit("regional_task.problem_closed", "ExtraAssignment", t.ID, map[string]any{"note": cut(why, 200)})
}

type watched struct {
	Task, Region, Country, Issue, Assignee, Assigner, Title, Outcome string
	Created                                                          time.Time
}

const watchedSQL = `SELECT g.task_id, t.region_id::text, COALESCE(g.country_id::text, ''), g.issue, x.assignee_id, x.assigner_id, x.title, g.outcome, g.created_at
 FROM org_structure.gap g JOIN org_structure.task t ON t.task_id = g.task_id JOIN hr_extra_assignment x ON x.id = g.task_id WHERE `

// find is a problem's figures among a region's.
func (w watched) find(list []regional.Issue) (regional.Issue, bool) {
	i := slices.IndexFunc(list, func(x regional.Issue) bool {
		return x.Key == w.Issue && x.Country.ID == w.Country && (x.Owner.UserID == w.Assignee || w.Country != "")
	})
	if i < 0 {
		return regional.Issue{}, false
	}
	return list[i], true
}

// look reads one problem's figure again.
func (s *Service) look(c *desk.Call, task string) (*float64, bool, error) {
	list, err := desk.Rows[watched](c, watchedSQL+`g.task_id = $1`, task)
	if err != nil || len(list) == 0 {
		return nil, false, err
	}
	st, err := orgstructure.Load(c, c.Q, c.Today())
	if err != nil {
		return nil, false, err
	}
	r, _ := st.Region(list[0].Region)
	issues, err := s.Region.Reread(c, st, r, regional.YearOf(list[0].Created))
	if err != nil {
		return nil, false, err
	}
	x, ok := list[0].find(issues)
	return x.Now, ok && x.Better(), nil
}

// watch reads again the figure behind every follow-up whose problem has no
// end yet, and says once when one that was closed is solved.
func watch(c *desk.Call, figures *regional.Service) error {
	list, err := desk.Rows[watched](c, watchedSQL+`(g.outcome = 'watching' OR g.outcome = '' AND x.status NOT IN ('verified', 'cancelled')) AND (g.latest_on IS NULL OR g.latest_on < $1::date OR g.outcome = 'watching') ORDER BY t.region_id, g.created_at, g.task_id LIMIT 500`, c.Today())
	if err != nil || len(list) == 0 {
		return err
	}
	st, err := orgstructure.Load(c, c.Q, c.Today())
	if err != nil {
		return err
	}
	read := map[string][]regional.Issue{}
	for _, w := range list {
		fy := regional.YearOf(w.Created)
		if _, ok := read[w.Region+fy]; !ok {
			r, there := st.Region(w.Region)
			if !there {
				continue
			}
			if read[w.Region+fy], err = figures.Reread(c, st, r, fy); err != nil {
				return err
			}
		}
	}
	return c.InTx(func() error {
		for _, w := range list {
			x, ok := w.find(read[w.Region+regional.YearOf(w.Created)])
			if !ok || x.Now == nil {
				continue
			}
			end := w.Outcome
			if w.Outcome == regional.Watching && x.Better() {
				end = regional.Solved
			}
			n, err := c.Exec(`UPDATE org_structure.gap SET latest = $2::float8, latest_on = $3::date, outcome = $4::varchar, settled_at = CASE WHEN $4::varchar = 'solved' THEN $5::timestamptz ELSE settled_at END, told_at = CASE WHEN $4::varchar = 'solved' THEN $5::timestamptz ELSE told_at END WHERE task_id = $1 AND outcome = $6`,
				w.Task, x.Now, c.Today(), end, c.Now, w.Outcome)
			if err != nil {
				return err
			}
			if n > 0 && end == regional.Solved {
				if err := c.Trigger(desk.Notice{Event: "regional_task.solved", Category: "extra_work", Priority: "normal", Title: "Problem solved", Body: cut(w.Title, 180) + ". The figure is now " + regional.Figure(x.Now, x.Unit) + ".", Kind: "extra_assignment", ID: w.Task}, w.Assigner, w.Assignee); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
