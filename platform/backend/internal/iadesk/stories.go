package iadesk

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	storiesPath  = iapages.StoriesPath
	changeStory  = "MostSignificantChangeStory"
	toReview     = "submitted"
	storyReason  = 512
	noticeLength = 500
)

// verdict is what a decision makes of a story, and how its author hears it.
type verdict struct{ status, title, priority string }

var verdicts = map[string]verdict{
	"approve": {"approved", "Your change story was approved", "normal"},
	"return":  {"returned", "Your change story was returned", "high"},
	"reject":  {"rejected", "Your change story was not accepted", "high"},
}

// storyRoutes are the change stories Impact Assessment reads and judges
// (ia_stories_views.story_drawer and story_decide).
func (s *Service) storyRoutes() []desk.Route {
	return []desk.Route{{Path: storiesPath + `([^/]+)/?(?:decide)?`, Gate: storiesPath, Drawer: s.storyDrawer, Save: s.judgeStory}}
}

func (s *Service) story(c *desk.Call, lock string) (*iapages.Told, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, err
	}
	t, err := iapages.ReadStory(c, c.Q, scope, c.Args[0], lock)
	if err == nil && t == nil {
		err = desk.Refuse("That story is not in your country.")
	}
	return t, err
}

// reviews is how the reader may judge a story (review.assert_can_review), or
// why not.
func (s *Service) reviews(c *desk.Call, t *iapages.Told) (string, error) {
	how, err := s.Reviews.Reviewer(c, c.Person, t.Author, t.Country)
	var no *iaframework.Refusal
	if errors.As(err, &no) {
		return "", desk.Refuse("%s", no.Message)
	}
	return how, err
}

func storyAreas(c *desk.Call) (desk.Choices, error) {
	areas, err := iapages.OutcomeAreas(c, c.Pool)
	return byLabel(areas), err
}

// byLabel is a list to choose from, in the words' order.
func byLabel(labels map[string]string) desk.Choices {
	out := desk.Choices{}
	for key, label := range labels {
		out = append(out, [2]string{key, label})
	}
	slices.SortFunc(out, func(a, b [2]string) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a[1]), strings.ToLower(b[1])), cmp.Compare(a[0], b[0]))
	})
	return out
}

func (s *Service) storyDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := s.story(c, "")
	if err != nil {
		return nil, err
	}
	areas, err := storyAreas(c)
	if err != nil {
		return nil, err
	}
	facts := []string{"Told by", cmp.Or(t.AuthorName, "Staff member"), "School", t.School, "Story date", t.Date.Format("2 Jan 2006"),
		"The story", t.Narrative, "Evidence", t.Evidence, "Status", iapages.StoryStatus(t.Status)}
	if t.Reviewed != nil {
		facts = append(facts, "Reviewed by", cmp.Or(t.Reviewer, "Reviewer")+" · "+t.Reviewed.In(c.Zone).Format("2 Jan 2006"))
	}
	if t.OutcomeArea != "" || t.Intervention != "" {
		says := []string{}
		if t.OutcomeArea != "" {
			says = append(says, cmp.Or(areas.Label(t.OutcomeArea), t.OutcomeArea))
		}
		if domain := iapages.StoryDomain(t.Intervention); domain != "" {
			says = append(says, domain)
		}
		facts = append(facts, "Evidences", strings.Join(says, " · "))
	}
	if t.ReturnReason != "" {
		facts = append(facts, "Reason", t.ReturnReason)
	}
	if t.Status != toReview {
		return desk.Informs(t.Title, "Change story", desk.Lines(facts...), desk.Line("Reviewed. The decision is in the audit trail.")), nil
	}
	if _, err := s.reviews(c, t); err != nil {
		why, refused := desk.Said(err)
		if !refused {
			return nil, err
		}
		return desk.Informs(t.Title, "Change story", desk.Lines(facts...), desk.Line(why)), nil
	}
	return desk.Form(t.Title, "Review a change story", "Save decision",
		desk.Line("Approve a story that shows a change in the school, credibly told. An approved story counts on its author's My Targets."),
		desk.Lines(facts...),
		desk.Select("decision", "Decision", "approve", true, desk.Choices{{"approve", "Approve — counts as evidence of change"},
			{"return", "Return to the author"}, {"reject", "Reject — not evidence of change"}}.Options("")),
		desk.Select("outcome_area", "Outcome area it evidences", "", false, areas.Options("Choose (needed to approve)")),
		desk.Select("intervention", "SSA domain it speaks to", "", false, byLabel(iapages.StoryDomains()).Options("None")),
		desk.Area("note", "Note to the author", "", false, storyReason, "Required when you return or reject the story.")), nil
}

// judgeStory is mscs_review.decide.
func (s *Service) judgeStory(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	decision, note, area, domain := c.Values.Text("decision"), c.Values.Text("note"), c.Values.Text("outcome_area"), c.Values.Text("intervention")
	made, known := verdicts[decision]
	switch {
	case !known:
		return none, desk.Refuse("Choose approve, return or reject.")
	case decision != "approve" && note == "":
		return none, desk.Refuse("Tell the author why: a returned or rejected story needs a reason.")
	case domain != "" && iapages.StoryDomain(domain) == "":
		return none, desk.Refuse("Choose an SSA domain from the list.")
	}
	if decision == "approve" {
		areas, err := storyAreas(c)
		switch {
		case err != nil:
			return none, err
		case area != "" && !areas.Has(area):
			return none, desk.Refuse("Choose an outcome area from the list.")
		case area == "" && domain == "":
			return none, desk.Refuse("Tag the outcome area (or SSA domain) this story evidences, so it counts toward that outcome.")
		}
	}
	t, err := s.story(c, " FOR UPDATE OF m")
	if err != nil {
		return none, err
	}
	if t.Status != toReview {
		return none, desk.Refuse("This story is %s; only a submitted story is reviewed.", strings.ToLower(iapages.StoryStatus(t.Status)))
	}
	basis, err := s.reviews(c, t)
	if err != nil {
		return none, err
	}
	var reason *string
	if decision != "approve" {
		cut := clip(note, storyReason)
		reason, area, domain = &cut, t.OutcomeArea, t.Intervention
	}
	if _, err := c.Exec(`UPDATE mscs_story SET status = $2, reviewed_by = $3, reviewed_at = $4, return_reason = $5, country = $6, outcome_area = $7, intervention = $8, updated_at = $4
 WHERE id = $1`, t.ID, made.status, c.Person.UserID, c.Now, reason, t.Country, area, domain); err != nil {
		return none, err
	}
	// The author's targets are worked out again when next read.
	if _, err := c.Exec(`INSERT INTO target_ledger_dirty (owner_id, fy, marked_at) VALUES ($1, $2, $3)
ON CONFLICT (owner_id, fy) DO UPDATE SET marked_at = EXCLUDED.marked_at`, t.Author, schooldirectory.OperationalFY(t.Date), c.Now); err != nil {
		return none, err
	}
	body := t.Title
	if reason != nil && *reason != "" {
		body += ": " + *reason
	}
	if decision == "return" {
		body += " Submit it again with what the reviewer asked for."
	}
	c.Tells(desk.Notice{Event: "mscs.story_reviewed", Category: "targets", Priority: made.priority, Title: made.title, Body: clip(body, noticeLength),
		Kind: changeStory, ID: t.ID}, t.Author)
	return desk.Answer{Message: "“" + t.Title + "” " + strings.ToLower(iapages.StoryStatus(made.status)) + ".", Redirect: storiesPath},
		c.AuditRow(desk.Row{Action: "mscs.story_" + made.status, Kind: changeStory, ID: t.ID, Reason: note, Payload: map[string]any{"decision": decision,
			"review_basis": basis, "outcome_area": area, "intervention": domain, "author_id": t.Author, "country": t.Country}})
}

// clip is text no longer than a column holds.
func clip(text string, most int) string {
	if r := []rune(text); len(r) > most {
		return string(r[:most])
	}
	return text
}
