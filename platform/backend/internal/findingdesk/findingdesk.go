// Package findingdesk keeps what Impact Assessment concludes from the
// evidence (apps.impact.findings), from Programme Learning.
//
// A finding is written by one Impact Assessment officer and reviewed by
// another in the same country, or acknowledged by the Country Director where
// the country has no second officer. The figures it rests on are taken by the
// server from the row it was recorded from, never from the form, so they
// cannot be changed to fit the words. An approved finding is not edited: a
// revision is a new draft, and the approved one stands until the revision is
// approved in turn.
package findingdesk

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
)

const (
	page     = iapages.LearningPath
	register = page + "?view=findings"
	kind     = "ImpactFinding"
	author   = "ImpactAssessment"

	draft      = "draft"
	inReview   = "in_review"
	returned   = "returned"
	approved   = "approved"
	superseded = "superseded"

	reviewAsked   = "ia.finding.review_requested"
	reviewDecided = "ia.finding.review_decided"

	onlyIA      = "Only Impact Assessment records impact findings."
	notYours    = "That finding is not in your country."
	revisionKey = "supersedes_finding_id"
	longest     = 4000
)

// Service saves findings. Reviews says who may review one and who is asked
// to.
type Service struct{ Reviews iaframework.Framework }

// Routes are the finding's drawers and their saves.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		{Path: page + "findings/new", Gate: page, Drawer: newDrawer, Save: s.create},
		{Path: page + "findings/([^/]+)", Gate: page, Drawer: s.drawer, Save: s.save},
	}
}

type finding struct {
	ID, Country, Programme, Intervention, Statement, Contrary, Limitations, Recommendation, Owner string
	Author, Status, ReviewNote, AuthorName, ReviewerName                                          string
	FollowUp                                                                                      *time.Time
	Refs                                                                                          []string
	Cohort, Snapshot                                                                              map[string]any
}

// find reads a finding the reader may read, locked in a save.
func find(c *desk.Call, id string) (*finding, error) {
	reach, args, err := iapages.FindingsReach(c, c.Q, c.Person, c.Now)
	if err != nil {
		return nil, err
	}
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE OF f"
	}
	f := &finding{}
	args = append(args, id)
	found, err := c.One(fmt.Sprintf(`SELECT f.id, f.country, f.programme, f.intervention, f.statement, f.contrary_evidence, f.limitations, f.recommendation, f.action_owner_role,
  f.author_id, f.status, f.review_note, f.follow_up_due, ARRAY(SELECT jsonb_array_elements_text(CASE WHEN jsonb_typeof(f.evidence_refs) = 'array' THEN f.evidence_refs ELSE '[]' END)),
  f.cohort_filters, f.metric_snapshot, COALESCE((SELECT u.name FROM "user" u WHERE u.id = f.author_id), 'Unknown'), COALESCE((SELECT u.name FROM "user" u WHERE u.id = f.reviewed_by_id), '')
FROM impact_finding f WHERE %s AND f.id = $%d`, reach, len(args))+lock, args, &f.ID, &f.Country, &f.Programme, &f.Intervention, &f.Statement, &f.Contrary, &f.Limitations, &f.Recommendation,
		&f.Owner, &f.Author, &f.Status, &f.ReviewNote, &f.FollowUp, &f.Refs, &f.Cohort, &f.Snapshot, &f.AuthorName, &f.ReviewerName)
	if err != nil || !found {
		return nil, err
	}
	return f, nil
}

func named(list [][2]string, code string) string {
	for _, o := range list {
		if o[0] == code {
			return o[1]
		}
	}
	return code
}

func statusName(code string) string { return strings.ToLower(named(iapages.Findings().Statuses, code)) }

func clip(t string, n int) string {
	r := []rune(t)
	return string(r[:min(n, len(r))])
}

func (f *finding) audit(c *desk.Call, action, note string, more map[string]any) error {
	payload := map[string]any{"country": f.Country, "programme": f.Programme, "status": f.Status}
	for k, v := range more {
		payload[k] = v
	}
	return c.AuditRow(desk.Row{Action: action, Kind: kind, ID: f.ID, Reason: note, Payload: payload})
}

// ── The drawers ──

// facts are the figures a finding rests on, in words.
func facts(s map[string]any) []string {
	if s["exposed_n"] == nil {
		return nil
	}
	text := func(key string) string {
		switch v := s[key].(type) {
		case nil:
			return ""
		case string:
			return v
		case float64:
			return fmt.Sprint(v)
		default:
			return fmt.Sprint(v)
		}
	}
	change := func(key string) string {
		if v, ok := number(s[key]); ok {
			return fmt.Sprintf("%+.2f", v)
		}
		return "—"
	}
	schools := text("exposed_n") + " exposed / " + text("comparison_n") + " comparison"
	if s["coverage_pct"] != nil {
		schools += " · " + text("coverage_pct") + "% coverage"
	}
	verdict, reasons := text("verdict"), []string{text("grade_label")}
	if s["p_adjusted"] != nil {
		verdict += " (Holm p " + text("p_adjusted") + ", raw p " + text("p") + ")"
	}
	if list, ok := s["grade_reasons"].([]any); ok {
		for _, r := range list {
			reasons = append(reasons, fmt.Sprint(r))
		}
	}
	out := []string{"Row", text("label") + " · " + text("outcome"), "Period and design", text("period") + " · " + text("design"), "Schools", schools,
		"Median change", change("median_exposed") + " exposed / " + change("median_comparison") + " comparison · difference " + change("difference"),
		"Verdict", verdict, "Evidence grade", strings.Join(reasons, "\n")}
	if at := text("generated_at"); len(at) >= 16 {
		out = append(out, "Figures taken", strings.Replace(at[:16], "T", " ", 1))
	}
	return out
}

func number(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

// snapshotOf is the row as it is stored: read back through JSON's own types.
func snapshotOf(row *iapages.LearningRow) map[string]any {
	out := map[string]any{}
	for k, v := range row.Snapshot() {
		switch v := v.(type) {
		case *float64:
			out[k] = nil
			if v != nil {
				out[k] = *v
			}
		case *int:
			out[k] = nil
			if v != nil {
				out[k] = float64(*v)
			}
		case int:
			out[k] = float64(v)
		default:
			out[k] = v
		}
	}
	return out
}

func choices(list [][2]string, blank string) []*screensv1.DrawerOption {
	return desk.Choices(list).Options(blank)
}

func said(name, label, value string, required bool, help string) *desk.Item {
	most := int32(longest)
	return desk.Field(&desk.F{Name: name, Label: label, Kind: "textarea", Value: value, Required: required, Help: help, MaxLength: &most})
}

// isoDay is a date field's value, empty for none.
func isoDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

func fields(f *finding) []*desk.Item {
	w := iapages.Findings()
	refs := desk.Field(&desk.F{Name: "evidence_refs", Label: "Evidence references", Kind: "textarea", Value: strings.Join(f.Refs, "\n"),
		Help: "One per line: debrief, visit feedback, report or record references."})
	return []*desk.Item{desk.Select("programme", "Programme", f.Programme, true, choices(w.Programmes, "")),
		desk.Select("intervention", "SSA domain it concerns", f.Intervention, false, choices(w.Domains, "Across domains")),
		said("statement", "What the evidence shows", f.Statement, true, "Plain words a Country Director can act on. Association, never proof."),
		said("contrary_evidence", "Evidence that cuts against it", f.Contrary, false, "Figures, field reports or feedback that point the other way."),
		said("limitations", "Limitations", f.Limitations, false, "Required to submit: what this evidence cannot show."),
		said("recommendation", "Recommendation", f.Recommendation, false, ""),
		desk.Select("action_owner_role", "Who should act on it", f.Owner, false, choices(w.Owners, "No action needed")),
		desk.Day("follow_up_due", "Follow up by", isoDay(f.FollowUp), false, ""), refs}
}

func newDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	const title = "Record a finding"
	if !c.Is(author) {
		return desk.Informs(title, "Programme Learning", desk.Line(onlyIA)), nil
	}
	key, fy := strings.TrimSpace(c.Query.Get("row")), iapages.LearningYear(c.Query.Get("fy"), c.Now)
	items, f := []*desk.Item{}, &finding{}
	if key != "" {
		row, _, err := iapages.LearningRowOf(c, c.Q, c.Person, key, fy, c.Now)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return desk.Informs(title, "Programme Learning", desk.Line("That row is no longer in the table; reload the page and try again.")), nil
		}
		f.Programme, _, _ = strings.Cut(key, ":")
		f.Intervention = row.Domain
		items = append(items, desk.Facts(facts(snapshotOf(row))...), desk.Note("The figures above are taken again by the server when you save, from the same row.", "info"))
	}
	items = append(items, desk.Field(&desk.F{Name: "row", Kind: "hidden", Value: key}), desk.Field(&desk.F{Name: "fy", Kind: "hidden", Value: fy}))
	items = append(append(items, fields(f)...), desk.Tick("submit_now", "Submit for review now", false, "Leave unticked to keep a draft you can finish later."))
	return desk.Form(title, "Draft · a second officer reviews it before it is cited", "Record finding", items...), nil
}

// may is whether the reader may review a finding in review.
func may(c *desk.Call, f *finding) (bool, error) {
	if f.Status != inReview {
		return false, nil
	}
	r, err := iaframework.NewReviewer(c, c.Q, c.Person)
	if err != nil {
		return false, err
	}
	return r.May(c, f.Author, f.Country)
}

func (s *Service) drawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	f, err := find(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if f == nil {
		return desk.Informs("Impact finding", "Programme Learning", desk.Line("This finding is not in your country.")), nil
	}
	w := iapages.Findings()
	subtitle := named(w.Programmes, f.Programme) + " · " + named(w.Statuses, f.Status) + " · by " + f.AuthorName
	words := []string{}
	say := func(label, value string) {
		if value != "" {
			words = append(words, label, value)
		}
	}
	say("What the evidence shows", f.Statement)
	say("Evidence that cuts against it", f.Contrary)
	say("Limitations", f.Limitations)
	if f.Recommendation != "" {
		who := f.Recommendation + "\nFor: " + named(w.Owners, f.Owner)
		if f.FollowUp != nil {
			who += " · follow up by " + f.FollowUp.Format("2 Jan 2006")
		}
		say("Recommendation", who)
	}
	say("Evidence references", strings.Join(f.Refs, "\n"))
	if f.ReviewNote != "" {
		say("Review note", f.ReviewNote+" ("+f.ReviewerName+")")
	}
	figures := facts(f.Snapshot)
	reviews, err := may(c, f)
	if err != nil {
		return nil, err
	}
	mine := f.Author == c.Person.UserID && c.Is(author)
	all := desk.Facts(append(words, figures...)...)
	switch {
	case reviews:
		return desk.Form("Review impact finding", subtitle, "Save decision", all,
			desk.Note("Check the statement against the figures and the limitations before approving.", "info"),
			desk.Select("decision", "Decision", "approve", true, choices([][2]string{{"approve", "Approve: the evidence supports it as written"}, {"return", "Return to the author to change"}}, "")),
			said("note", "Review note", "", false, "Required when you return it; the author reads it.")), nil
	case mine && (f.Status == draft || f.Status == returned):
		if f.ReviewNote != "" {
			figures = append(figures, "Review note", f.ReviewNote)
		}
		items := []*desk.Item{}
		if len(figures) > 0 {
			items = append(items, desk.Facts(figures...))
		}
		if f.Status == returned {
			items = append(items, desk.Note("Returned by the reviewer: correct it and submit again.", "warning"))
		} else {
			items = append(items, desk.Note("You wrote this, so a second officer reviews it.", "info"))
		}
		return desk.Form("Edit impact finding", subtitle, "Save", append(append(items, fields(f)...), desk.Tick("submit_now", "Submit for review now", false, ""))...), nil
	case mine && f.Status == approved:
		return desk.Form("Impact finding", subtitle, "Start a revision", all, desk.Field(&desk.F{Name: "revise", Kind: "hidden", Value: "1"}),
			desk.Note("Approved. A revision is a new draft; this finding stands until the revision is approved.", "info")), nil
	}
	note := "Read only."
	switch {
	case f.Status == inReview && mine:
		note = "You wrote this, so a second Impact Assessment officer reviews it."
	case f.Status == inReview:
		note = "A second Impact Assessment officer in this country reviews it; the Country Director only where there is none."
	}
	return desk.Informs("Impact finding", subtitle, all, desk.Note(note, "info")), nil
}

// ── The saves ──

// clean reads the form's words into f (findings._clean).
func clean(v desk.Values, f *finding) error {
	w := iapages.Findings()
	in := func(list [][2]string, code string) bool { return desk.Choices(list).Has(code) }
	if f.Programme = v.Text("programme"); !in(w.Programmes, f.Programme) {
		return desk.Refuse("Choose the programme the finding is about.")
	}
	if f.Intervention = v.Text("intervention"); f.Intervention != "" && !in(w.Domains, f.Intervention) {
		return desk.Refuse("Choose an SSA intervention from the list.")
	}
	if f.Owner = v.Text("action_owner_role"); f.Owner != "" && !in(w.Owners, f.Owner) {
		return desk.Refuse("Choose who should act on the recommendation.")
	}
	f.FollowUp = nil
	if raw := v.Text("follow_up_due"); raw != "" {
		day, ok := desk.ISODay(raw)
		if !ok {
			return desk.Refuse("Follow-up date must be a date (YYYY-MM-DD).")
		}
		f.FollowUp = &day
	}
	for _, t := range []struct {
		into        *string
		name, label string
	}{{&f.Recommendation, "recommendation", "Recommendation"}, {&f.Statement, "statement", "What the evidence shows"},
		{&f.Contrary, "contrary_evidence", "Evidence that cuts against it"}, {&f.Limitations, "limitations", "Limitations"}} {
		*t.into = v.Text(t.name)
		if utf8.RuneCountInString(*t.into) > longest {
			return desk.Refuse("%s must be %d characters or fewer.", t.label, longest)
		}
	}
	if f.Recommendation != "" && f.Owner == "" {
		return desk.Refuse("Say who should act on the recommendation.")
	}
	if f.Statement == "" {
		return desk.Refuse("What the evidence shows is required.")
	}
	f.Refs = []string{}
	for _, line := range strings.Split(v["evidence_refs"], "\n") {
		if line = clip(strings.TrimSpace(line), 255); line != "" && len(f.Refs) < 50 {
			f.Refs = append(f.Refs, line)
		}
	}
	return nil
}

func (f *finding) insert(c *desk.Call) error {
	f.ID, f.Author, f.Status = cuid.New(), c.Person.UserID, draft
	_, err := c.Exec(`INSERT INTO impact_finding (id, created_at, updated_at, author_id, author_role, review_basis, review_note, country, programme, intervention, cohort_filters,
  metric_snapshot, statement, contrary_evidence, limitations, recommendation, action_owner_role, follow_up_due, evidence_refs, status)
VALUES ($1, $2, $2, $3, $4, '', '', $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, to_jsonb($16::text[]), $17)`, f.ID, c.Now, f.Author, c.Person.ActiveRole, f.Country, f.Programme,
		f.Intervention, f.Cohort, f.Snapshot, f.Statement, f.Contrary, f.Limitations, f.Recommendation, f.Owner, f.FollowUp, f.Refs, f.Status)
	return err
}

func (s *Service) create(c *desk.Call) (desk.Answer, error) {
	if !c.Is(author) {
		return desk.Answer{}, desk.Refuse(onlyIA)
	}
	f := &finding{Cohort: map[string]any{}, Snapshot: map[string]any{}}
	if key := c.Values.Text("row"); key != "" {
		row, cohort, err := iapages.LearningRowOf(c, c.Q, c.Person, key, c.Values.Text("fy"), c.Now)
		if err != nil {
			return desk.Answer{}, err
		}
		if row == nil {
			return desk.Answer{}, desk.Refuse("That row is no longer in the table; reload the page and record the finding again.")
		}
		f.Cohort, f.Snapshot = cohort, snapshotOf(row)
	}
	if _, err := c.One(`SELECT btrim(COALESCE(country, '')) FROM staff_profile WHERE user_id = $1 LIMIT 1`, []any{c.Person.UserID}, &f.Country); err != nil {
		return desk.Answer{}, err
	}
	if f.Country == "" {
		return desk.Answer{}, desk.Refuse("Your staff profile has no country, so nobody can be named to review the finding. Ask HR to record your country first.")
	}
	if err := clean(c.Values, f); err != nil {
		return desk.Answer{}, err
	}
	f.Snapshot["generated_at"] = c.Now.UTC().Format("2006-01-02T15:04:05.000000+00:00")
	if err := f.insert(c); err != nil {
		return desk.Answer{}, err
	}
	if err := f.audit(c, "ia.finding.recorded", "", nil); err != nil {
		return desk.Answer{}, err
	}
	if !c.Values.On("submit_now") {
		return desk.Answer{Message: "Finding saved as a draft.", Redirect: register}, nil
	}
	return s.submit(c, f)
}

func (s *Service) submit(c *desk.Call, f *finding) (desk.Answer, error) {
	if f.Limitations == "" {
		return desk.Answer{}, desk.Refuse("State the limitations before submitting: what this evidence cannot show.")
	}
	f.Status = inReview
	if _, err := c.Exec(`UPDATE impact_finding SET status = $2, submitted_at = $3, updated_at = $3 WHERE id = $1`, f.ID, f.Status, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := f.audit(c, "ia.finding.submitted", "", nil); err != nil {
		return desk.Answer{}, err
	}
	who, err := s.Reviews.Asked(c, f.Country, f.Author)
	if err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: reviewAsked, Category: "ia", Priority: "normal", Title: "Impact finding to review · " + named(iapages.Findings().Programmes, f.Programme),
		Body: clip(f.Statement, 500), Kind: kind, ID: f.ID}, who...)
	return desk.Answer{Message: "Finding submitted for review.", Redirect: register}, nil
}

// save is the drawer's save: the decision, the revision or the correction,
// by which form was drawn.
func (s *Service) save(c *desk.Call) (desk.Answer, error) {
	f, err := find(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	_, decides := c.Values["decision"]
	switch {
	case !decides && !c.Is(author):
		return desk.Answer{}, desk.Refuse(onlyIA)
	case f == nil:
		return desk.Answer{}, desk.Refuse(notYours)
	case decides:
		return s.review(c, f)
	case f.Author != c.Person.UserID:
		return desk.Answer{}, desk.Refuse("Only the officer who wrote the finding changes it.")
	case c.Values.On("revise"):
		return revise(c, f)
	}
	return s.update(c, f)
}

func (s *Service) update(c *desk.Call, f *finding) (desk.Answer, error) {
	was := *f
	if err := clean(c.Values, f); err != nil {
		return desk.Answer{}, err
	}
	if f.Status != draft && f.Status != returned {
		return desk.Answer{}, desk.Refuse("This finding is %s; revise it to change what it says.", statusName(f.Status))
	}
	changed := []string{}
	for _, x := range []struct{ name, was, is string }{{"programme", was.Programme, f.Programme}, {"intervention", was.Intervention, f.Intervention}, {"statement", was.Statement, f.Statement},
		{"contrary_evidence", was.Contrary, f.Contrary}, {"limitations", was.Limitations, f.Limitations}, {"recommendation", was.Recommendation, f.Recommendation},
		{"action_owner_role", was.Owner, f.Owner}, {"follow_up_due", isoDay(was.FollowUp), isoDay(f.FollowUp)},
		{"evidence_refs", strings.Join(was.Refs, "\n"), strings.Join(f.Refs, "\n")}} {
		if x.was != x.is {
			changed = append(changed, x.name)
		}
	}
	if _, err := c.Exec(`UPDATE impact_finding SET programme = $2, intervention = $3, statement = $4, contrary_evidence = $5, limitations = $6, recommendation = $7,
  action_owner_role = $8, follow_up_due = $9, evidence_refs = to_jsonb($10::text[]), updated_at = $11 WHERE id = $1`, f.ID, f.Programme, f.Intervention, f.Statement, f.Contrary, f.Limitations,
		f.Recommendation, f.Owner, f.FollowUp, f.Refs, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := f.audit(c, "ia.finding.updated", "", map[string]any{"changed": changed}); err != nil {
		return desk.Answer{}, err
	}
	if c.Values.On("submit_now") {
		return s.submit(c, f)
	}
	return desk.Answer{Message: "Finding saved.", Redirect: register}, nil
}

func (s *Service) review(c *desk.Call, f *finding) (desk.Answer, error) {
	decision, note := c.Values.Text("decision"), c.Values.Text("note")
	if decision != "approve" && decision != "return" {
		return desk.Answer{}, desk.Refuse("Choose approve or return.")
	}
	if decision == "return" && note == "" {
		return desk.Answer{}, desk.Refuse("Say what the author needs to change.")
	}
	if f.Status != inReview {
		return desk.Answer{}, desk.Refuse("This finding is %s, not in review.", statusName(f.Status))
	}
	basis, err := s.Reviews.Reviewer(c, c.Person, f.Author, f.Country)
	var no *iaframework.Refusal
	if errors.As(err, &no) {
		return desk.Answer{}, desk.Refuse("%s", no.Message)
	}
	if err != nil {
		return desk.Answer{}, err
	}
	action, message, title, priority := "ia.finding.approved", "Finding approved.", "Your impact finding was approved", "normal"
	if f.Status = approved; decision == "return" {
		f.Status = returned
		action, message, title, priority = "ia.finding.returned", "Finding returned to its author.", "Your impact finding was returned", "high"
	}
	kept := clip(note, longest)
	if _, err := c.Exec(`UPDATE impact_finding SET status = $2, reviewed_by_id = $3, reviewed_at = $4, review_basis = $5, review_note = $6, updated_at = $4 WHERE id = $1`,
		f.ID, f.Status, c.Person.UserID, c.Now, basis, kept); err != nil {
		return desk.Answer{}, err
	}
	if prior, _ := f.Snapshot[revisionKey].(string); prior != "" && f.Status == approved {
		old := &finding{Country: f.Country, Status: superseded}
		found, err := c.One(`UPDATE impact_finding SET status = 'superseded', updated_at = $3 WHERE id = $1 AND country = $2 AND status = 'approved' RETURNING id, programme`,
			[]any{prior, f.Country, c.Now}, &old.ID, &old.Programme)
		if err != nil {
			return desk.Answer{}, err
		}
		if found {
			if err := old.audit(c, "ia.finding.superseded", "", map[string]any{"superseded_by": f.ID}); err != nil {
				return desk.Answer{}, err
			}
		}
	}
	var why any
	if note != "" {
		why = note
	}
	if err := f.audit(c, action, note, map[string]any{"review_basis": basis, "note": why}); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Settle(reviewAsked, kind, f.ID); err != nil {
		return desk.Answer{}, err
	}
	body := kept
	if body == "" {
		body = f.Statement
	}
	c.Tells(desk.Notice{Event: reviewDecided, Category: "ia", Priority: priority, Title: title, Body: clip(body, 500), Kind: kind, ID: f.ID}, f.Author)
	return desk.Answer{Message: message, Redirect: register}, nil
}

func revise(c *desk.Call, f *finding) (desk.Answer, error) {
	if f.Status != approved {
		return desk.Answer{}, desk.Refuse("Only an approved finding is revised; edit a draft instead.")
	}
	var open bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM impact_finding WHERE metric_snapshot->>'`+revisionKey+`' = $1 AND status IN ('draft', 'in_review', 'returned'))`, []any{f.ID}, &open); err != nil {
		return desk.Answer{}, err
	}
	if open {
		return desk.Answer{}, desk.Refuse("A revision of this finding is already open.")
	}
	next := *f
	next.Snapshot[revisionKey] = f.ID
	if err := next.insert(c); err != nil {
		return desk.Answer{}, err
	}
	if err := next.audit(c, "ia.finding.revision_started", "", map[string]any{"revises": f.ID}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Revision started as a draft.", Redirect: register + "&" + url.Values{"status": {draft}, "open": {next.ID}}.Encode()}, nil
}
