// Package qualitydesk saves the quality pages' decisions: the flags a
// Country Director raises and a Programme Lead answers (apps.flags), the Data
// Quality Center's issues (schools.services.triage_data_quality_issue) and
// Impact Assessment's file of learning results.
package qualitydesk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/qualityflags"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolevidence"
)

const (
	flagsPage    = "/quality-checks"
	evidencePage = "/ia/school-evidence/"
	flagKind     = "CdFlag"
	director     = "CountryDirector"

	notAssignee = "Only the Programme Lead a flag is assigned to resolves it, and only while it is still open."
	shownFaults = 10
)

// Service makes the saves.
type Service struct {
	Files   desk.Files
	Results schoolevidence.Evidence
}

// Routes are the package's saves.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		{Path: flagsPage, Form: "raise", Gate: flagsPage, Save: s.raise},
		{Path: flagsPage, Gate: flagsPage, Drawer: s.flagDrawer, Save: s.answer},
		{Path: "/data-quality/issue/([^/]+)/(assign|resolve)", Gate: "/data-quality/issue/x/action", Drawer: s.issueDrawer, Save: s.triage},
		{Path: evidencePage, Form: evidencePage + "learning/upload", Gate: evidencePage, Save: s.upload},
		{Path: "/my-plan/([^/]+)/learning-results(?:/save)?", Gate: "/my-plan", Drawer: s.visitResultsDrawer, Save: s.visitResults, Own: true},
	}
}

// Draw offers a delivered OneTest visit's results on the visit's own page.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw(`/(?:activities|my-plan)/([A-Za-z0-9]{1,30})`, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		may, err := s.Results.MayRecordFromVisit(c, c.Person, c.Args[0])
		if err == nil && may && page.GetHeader() != nil {
			page.Header.Actions = append(page.Header.Actions, desk.Button("Record learning results", "/my-plan/"+c.Args[0]+"/learning-results", true))
		}
		return err
	})
}

// visitResultsDrawer records the class results of a delivered OneTest visit.
func (s *Service) visitResultsDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	return s.Results.VisitDrawer(c, c.Person, c.Args[0], c.Query.Get("result"))
}

func (s *Service) visitResults(c *desk.Call) (desk.Answer, error) {
	said, err := s.Results.RecordFromVisit(c, c.Person, c.Args[0], c.Values)
	var no *schoolevidence.Refusal
	if errors.As(err, &no) {
		return desk.Answer{}, desk.Refuse("%s", no.Message)
	}
	return desk.Answer{Message: said}, err
}

func (s *Service) raise(c *desk.Call) (desk.Answer, error) {
	if !c.Is(director, rbac.Admin) {
		return desk.Answer{}, desk.Refuse("Only the Country Director may raise flags.")
	}
	to := c.Values.Text("assigned_to_user_id")
	if to == "" {
		return desk.Answer{}, desk.Refuse("Choose the Programme Lead this flag is for.")
	}
	leads, err := qualityflags.NewService(c.Q, func() time.Time { return c.Now }).Leads(c, c.Person)
	if err != nil {
		return desk.Answer{}, err
	}
	if !desk.Choices(leads).Has(to) {
		return desk.Answer{}, desk.Refuse("Choose a Programme Lead in your country.")
	}
	note, advice := c.Values.Text("note"), c.Values.Text("recommended_action")
	if note == "" {
		return desk.Answer{}, desk.Refuse("Write a note, so the Programme Lead knows what to respond to.")
	}
	for _, f := range []struct {
		name, words string
		most        int
	}{{"category", "The category", 64}, {"recommended_action", "The recommended action", 512}, {"scope_type", "What it is about", 32},
		{"scope_id", "What it is about", 30}, {"scope_name", "What it is about", 255}} {
		if len([]rune(c.Values.Text(f.name))) > f.most {
			return desk.Answer{}, desk.Refuse("%s can have at most %d characters.", f.words, f.most)
		}
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO cd_flag (id, created_at, updated_at, raised_by_user_id, raised_by_name, assigned_to_user_id, category,
  scope_type, scope_id, scope_name, note, recommended_action, priority, status)
VALUES ($1, $2, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''), NULLIF($9, ''), $10, $11, 'normal', 'open')`,
		id, c.Now, c.Person.UserID, c.Person.Name, to, c.Values.Text("category"), c.Values.Text("scope_type"), c.Values.Text("scope_id"),
		c.Values.Text("scope_name"), note, advice); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Flag raised and assigned to the Program Lead."}, c.Trigger(desk.Notice{Event: "cd_flag_raised", Category: "leadership",
		Priority: "normal", Title: "Flag from the Country Director", Body: clip(note, 500), Kind: flagKind, ID: id}, to)
}

// asked is the flag a drawer's address names and what it does to it.
func (s *Service) asked(c *desk.Call) (*qualityflags.Flag, string, error) {
	act, id := "resolve", c.Query.Get("resolve")
	if id == "" {
		act, id = "acknowledge", c.Query.Get("acknowledge")
	}
	if id == "" {
		return nil, "", desk.ErrPass
	}
	f, err := qualityflags.NewService(c.Q, func() time.Time { return c.Now }).Read(c, c.Person, id)
	if err != nil {
		return nil, "", err
	}
	switch {
	case f == nil:
		return nil, "", desk.Refuse("Flag not found.")
	case f.AssignedTo != c.Person.UserID && !c.Is(rbac.Admin):
		return nil, "", desk.Refuse(notAssignee)
	case f.Status == "resolved":
		return nil, "", desk.Refuse("This flag is already resolved.")
	case act == "acknowledge" && f.Status != "open":
		return nil, "", desk.Refuse("This flag has already been acknowledged.")
	}
	return f, act, nil
}

func (s *Service) flagDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	f, act, err := s.asked(c)
	if err != nil {
		return nil, err
	}
	if act == "acknowledge" {
		return desk.Confirm("Acknowledge flag", f.About, "The Country Director is told that you have seen it. You resolve it once it is done.", "Acknowledge")(c)
	}
	return desk.Form("Resolve flag", "Quality flag from the Country Director", "Resolve flag",
		desk.Facts("About", f.About, "Raised by", f.RaisedByName, "Flag", f.Note, "Recommended action", f.Recommended),
		desk.Area("note", "Resolution note", "", true, 2000, "What was done. The Country Director reads this.")), nil
}

func (s *Service) answer(c *desk.Call) (desk.Answer, error) {
	id := c.Query.Get("resolve") + c.Query.Get("acknowledge")
	if _, err := c.One(`SELECT id FROM cd_flag WHERE id = $1 FOR UPDATE`, []any{id}, new(string)); err != nil {
		return desk.Answer{}, err
	}
	f, act, err := s.asked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	about := f.Scope
	if about == "" {
		about = f.Category
	}
	if about == "" {
		about = "your flag"
	}
	actor := c.Person.Name
	if actor == "" {
		actor = "The Programme Lead"
	}
	status, note := "acknowledged", c.Values.Text("note")
	notice := desk.Notice{Event: "cd_flag_acknowledged", Title: actor + " acknowledged your flag", Body: about + ": " + f.Note}
	said := "Flag acknowledged. The Country Director has been told."
	if act == "resolve" {
		if note == "" {
			return desk.Answer{}, desk.Refuse("Add a resolution note saying what was done — the Country Director reads it.")
		}
		status, said = "resolved", "Flag resolved. The Country Director has your note."
		notice = desk.Notice{Event: "cd_flag_resolved", Title: actor + " resolved your flag", Body: about + ": " + note}
	}
	if _, err := c.Exec(`UPDATE cd_flag SET status = $2::varchar, updated_at = $3, resolution_note = CASE WHEN $2::varchar = 'resolved' THEN $4 ELSE resolution_note END,
  resolved_at = CASE WHEN $2::varchar = 'resolved' THEN $3 ELSE resolved_at END WHERE id = $1`, f.ID, status, c.Now, note); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("flag_"+act, flagKind, f.ID, map[string]any{"status": status}); err != nil {
		return desk.Answer{}, err
	}
	events := []string{"cd_flag_raised"}
	if act == "resolve" {
		events = append(events, "cd_flag_acknowledged")
	}
	for _, event := range events {
		if err := c.Settle(event, flagKind, f.ID); err != nil {
			return desk.Answer{}, err
		}
	}
	if f.RaisedBy == "" {
		return desk.Answer{Message: said}, nil
	}
	notice.Category, notice.Priority, notice.Kind, notice.ID, notice.Body = "leadership", "normal", flagKind, f.ID, clip(notice.Body, 500)
	return desk.Answer{Message: said}, c.Trigger(notice, f.RaisedBy)
}

// issue is an open Data Quality Center issue.
type issue struct{ Kind, School, Name, Fix, Status string }

func readIssue(c *desk.Call, lock string) (*issue, error) {
	rows, err := desk.Rows[issue](c, `SELECT i.issue_type, i.school_id, COALESCE(s.name, 'School not recorded'), COALESCE(i.suggested_fix, ''), i.status
  FROM data_quality_issue i LEFT JOIN school s ON s.id = i.school_id WHERE i.id = $1`+lock, c.Args[0])
	switch {
	case err != nil:
		return nil, err
	case len(rows) == 0:
		return nil, desk.Refuse("Data-quality issue not found.")
	case rows[0].Status != "open":
		return nil, desk.Refuse("This data-quality issue is already resolved.")
	}
	return &rows[0], nil
}

func (s *Service) issueDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	i, err := readIssue(c, "")
	if err != nil {
		return nil, err
	}
	if c.Args[1] == "assign" {
		return desk.Confirm("Assign to me", i.Name, "You take this issue. Others see that somebody is on it.", "Assign to me")(c)
	}
	return desk.Form("Resolve issue", i.Name, "Resolve", desk.Line(i.Fix),
		desk.Line("Resolving says the problem is dealt with. It opens again when the school is saved with the same problem.")), nil
}

func (s *Service) triage(c *desk.Call) (desk.Answer, error) {
	i, err := readIssue(c, " FOR UPDATE OF i")
	if err != nil {
		return desk.Answer{}, err
	}
	id, act := c.Args[0], c.Args[1]
	said := "Issue assigned to you."
	change := `UPDATE data_quality_issue SET assigned_to = $2, updated_at = $3 WHERE id = $1`
	if act == "resolve" {
		said = "Issue resolved."
		change = `UPDATE data_quality_issue SET assigned_to = $2, status = 'resolved', resolved_at = $3, updated_at = $3 WHERE id = $1`
	}
	if _, err := c.Exec(change, id, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: said}, c.Audit("data_quality_issue."+act, "DataQualityIssue", id,
		map[string]any{"issue_type": i.Kind, "school_id": i.School, "assigned_to": c.Person.UserID})
}

func (s *Service) upload(c *desk.Call) (desk.Answer, error) {
	sent := c.Values.Text("results_file")
	if sent == "" {
		return desk.Answer{}, desk.Refuse("Choose a CSV file to upload.")
	}
	name, body, err := s.sent(c, sent)
	if err != nil {
		return desk.Answer{}, err
	}
	made, faults, err := s.Results.Import(c, c.Tx(), c.Person, name, body)
	var no *schoolevidence.Refusal
	switch {
	case errors.As(err, &no):
		return desk.Answer{}, desk.Refuse("%s", no.Message)
	case err != nil:
		return desk.Answer{}, err
	case len(faults) > 0:
		more := ""
		if n := len(faults) - shownFaults; n > 0 {
			faults, more = faults[:shownFaults], fmt.Sprintf(" …and %d more.", n)
		}
		return desk.Answer{}, desk.Refuse("%s", "Nothing was recorded — fix these rows and upload the file again: "+strings.Join(faults, " ")+more)
	}
	plural := "s"
	if made == 1 {
		plural = ""
	}
	return desk.Answer{Message: fmt.Sprintf("%d learning result%s recorded; each counts once someone else confirms it.", made, plural)}, nil
}

// sent is a file the form staged: its name and what it holds. The staged
// copy goes once the save is kept.
func (s *Service) sent(c *desk.Call, id string) (string, []byte, error) {
	file, err := evidence.Take(c, c.Tx(), id, c.Person.UserID, c.Now)
	var gone *evidence.Refusal
	if errors.As(err, &gone) {
		return "", nil, desk.Refuse("%s", gone.Message)
	}
	if err != nil {
		return "", nil, err
	}
	body, err := s.Files.Get(c, evidence.Namespace, file.Stored)
	c.AfterCommit(func(ctx context.Context) {
		if err := s.Files.Delete(ctx, evidence.Namespace, file.Stored); err != nil {
			c.Logger().WarnContext(ctx, "the staged copy of a file was not removed", "error", err.Error())
		}
	})
	return file.Name, body, err
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
