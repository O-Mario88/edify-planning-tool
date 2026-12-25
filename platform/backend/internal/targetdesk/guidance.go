package targetdesk

import (
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myteam"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Team Guidance (apps.cce_leadership.guidance): what a Program Lead asks of
// their officers about a priority, and each officer's answer.

const (
	guidancePage  = "/priorities/guidance"
	officerPage   = "/priorities/master"
	guidanceKind  = "TeamGuidance"
	guidanceSent  = "team_guidance_issued"
	guidanceHeard = "team_guidance_acknowledged"
	leadsOnly     = "Only a Programme Lead issues guidance to their officers."
	noGuidance    = "Guidance not found."
	notDue        = "This guidance is not due for review yet."
	notStanding   = "Only issued guidance that still stands is reviewed."
	wasWithdrawn  = "This guidance was withdrawn."
	sentWords     = "Guidance issued. Each officer has been asked to acknowledge it."
)

func guidanceRoutes() []desk.Route {
	one := guidancePage + "/([^/]+)/"
	return []desk.Route{
		{Path: guidancePage + "/new", Gate: guidancePage, Drawer: newGuidanceDrawer, Save: draftGuidance},
		{Path: one + "edit", Gate: guidancePage, Drawer: editGuidanceDrawer, Save: updateGuidance},
		{Path: one + "issue", Gate: guidancePage, Drawer: issueDrawer, Save: issueGuidance},
		{Path: one + "review", Gate: guidancePage, Drawer: reviewGuidanceDrawer, Save: reviewGuidance},
		{Path: one + "withdraw", Gate: guidancePage, Drawer: withdrawDrawer, Save: withdrawGuidance},
		{Path: one + "acknowledge", Gate: officerPage, Drawer: acknowledgeDrawer, Save: acknowledge},
		{Path: guidancePage + "/([^/]+)", Gate: guidancePage, Drawer: guidanceDrawer},
	}
}

// guidance is a cce_team_guidance row.
type guidance struct {
	ID, Author, AuthorName, FY, Title, Priority, PriorityTitle, Milestone, MilestoneTitle, Instruction, Change string
	Review                                                                                                     *time.Time
	Issued, Withdrawn                                                                                          *time.Time
}

const guidanceSQL = `SELECT g.id, g.author_id, COALESCE(u.name, ''), g.fy, g.title, COALESCE(g.priority_id, ''), COALESCE(p.title, ''), COALESCE(g.milestone_id, ''),
  COALESCE(m.title, ''), g.instruction, g.expected_change, g.review_on, g.issued_at, g.withdrawn_at FROM cce_team_guidance g LEFT JOIN "user" u ON u.id = g.author_id
 LEFT JOIN hr_strategic_priority p ON p.id = g.priority_id LEFT JOIN hr_priority_milestone m ON m.id = g.milestone_id WHERE `

// receipt is one officer's copy.
type receipt struct {
	ID, Staff, User, Name string
	At                    *time.Time
	Response              string
}

func receiptsOf(c *desk.Call, id string) ([]receipt, error) {
	return desk.Rows[receipt](c, `SELECT r.id, r.recipient_staff_id, r.recipient_user_id, COALESCE(u.name, 'Officer'), r.acknowledged_at, r.response
 FROM cce_team_guidance_receipt r LEFT JOIN staff_profile sp ON sp.id = r.recipient_staff_id LEFT JOIN "user" u ON u.id = sp.user_id
 WHERE r.guidance_id = $1 ORDER BY r.created_at, r.id`, id)
}

// readGuidance is guidance the reader may open in the register.
func readGuidance(c *desk.Call, lock string) (*guidance, error) {
	where, args := "g.id = $1", []any{c.Args[0]}
	if !c.Is(admin) {
		where, args = where+" AND g.author_id = $2", append(args, c.Person.UserID)
	}
	rows, err := desk.Rows[guidance](c, guidanceSQL+where+lock, args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || !c.Is(lead, admin) {
		return nil, desk.Refuse(noGuidance)
	}
	return &rows[0], nil
}

// ownGuidance is the lead's own, kept for a change.
func ownGuidance(c *desk.Call, lock string) (*guidance, error) {
	if !c.Is(lead) {
		return nil, desk.Refuse(leadsOnly)
	}
	return readGuidance(c, lock)
}

const lockGuidance = " FOR UPDATE OF g"

func officers(c *desk.Call) (desk.Choices, map[string]string, error) {
	list, users := desk.Choices{}, map[string]string{}
	team, err := myteam.TeamMembers(c, c.Q, c.Person.StaffProfileID, c.Now)
	if err != nil {
		return nil, nil, err
	}
	ids := []string{}
	for _, m := range team {
		ids, users[m.StaffID] = append(ids, m.StaffID), m.UserID
	}
	list, err = c.Pairs(`SELECT sp.id, COALESCE(u.name, '') FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = ANY($1) ORDER BY u.name, sp.id`, ids)
	return list, users, err
}

func onDay(t *time.Time, zone *time.Location) string {
	if t == nil {
		return ""
	}
	return t.In(zone).Format("2 Jan 2006")
}

func (g *guidance) standing() bool { return g.Issued != nil && g.Withdrawn == nil }

// facts are what the guidance says, then where each officer stands with it.
func (g *guidance) facts(c *desk.Call, author bool, list []receipt) *desk.Item {
	out := []string{"Title", g.Title}
	add := func(label, value string) {
		if value != "" {
			out = append(out, label, value)
		}
	}
	if author {
		add("Programme Lead", g.AuthorName)
	}
	add("Financial year", "FY"+g.FY)
	add("Priority", g.PriorityTitle)
	add("Milestone", g.MilestoneTitle)
	add("Instruction", g.Instruction)
	add("Change expected", g.Change)
	add("Review on", onDay(g.Review, time.UTC))
	if g.Issued == nil {
		add("Issued", "Not issued yet (draft)")
	} else {
		add("Issued", onDay(g.Issued, c.Zone))
	}
	add("Withdrawn", onDay(g.Withdrawn, c.Zone))
	for _, r := range list {
		switch {
		case r.At != nil:
			add(r.Name, "Acknowledged "+onDay(r.At, c.Zone)+". "+r.Response)
		case g.standing():
			add(r.Name, "Awaiting acknowledgement")
		default:
			add(r.Name, "Not acknowledged")
		}
	}
	return desk.Lines(out...)
}

func guidanceDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	g, err := readGuidance(c, "")
	if err != nil {
		return nil, err
	}
	list, err := receiptsOf(c, g.ID)
	if err != nil {
		return nil, err
	}
	return desk.Informs(g.Title, "Team Guidance", g.facts(c, c.Is(admin), list)), nil
}

// plans are the country priorities a lead's guidance may serve: their own
// country's plan when it has one for the year, else every country's.
func plans(c *desk.Call, fy string) (priorities, steps desk.Choices, err error) {
	const offered = ` FROM hr_strategic_priority p %s WHERE p.fy = $1 AND p.level = 'country' AND p.cycle_id IS NOT NULL
  AND (p.country_id = $2 OR $2 = '' OR NOT EXISTS (SELECT 1 FROM hr_strategic_priority o WHERE o.fy = $1 AND o.level = 'country' AND o.cycle_id IS NOT NULL AND o.country_id = $2))`
	country, err := homeOf(c)
	if err != nil {
		return nil, nil, err
	}
	if priorities, err = c.Pairs(`SELECT p.id, p.title`+strings.Replace(offered, "%s", "", 1)+` ORDER BY p.sequence, p.title`, fy, country); err != nil {
		return nil, nil, err
	}
	steps, err = c.Pairs(`SELECT m.id, p.title || ' · ' || m.title`+strings.Replace(offered, "%s", "JOIN hr_priority_milestone m ON m.priority_id = p.id", 1)+
		` ORDER BY p.sequence, m.source_order, m.title`, fy, country)
	return priorities, steps, err
}

func homeOf(c *desk.Call) (string, error) {
	country := ""
	_, err := c.One(`SELECT COALESCE(country, '') FROM staff_profile WHERE user_id = $1 LIMIT 1`, []any{c.Person.UserID}, &country)
	return strings.TrimSpace(country), err
}

func guidanceForm(c *desk.Call, title, fy string, g *guidance, list []receipt) (*screensv1.PageDrawer, error) {
	team, _, err := officers(c)
	if err != nil {
		return nil, err
	}
	if len(team) == 0 {
		return desk.Informs(title, "Guidance on the priorities for the officers on your team", desk.Note("No officers are assigned to you yet.", "info")), nil
	}
	priorities, steps, err := plans(c, fy)
	if err != nil {
		return nil, err
	}
	chosen, everyone := []string{}, true
	for _, r := range list {
		chosen = append(chosen, r.Staff)
	}
	if g == nil {
		g = &guidance{}
	} else {
		everyone = !slices.ContainsFunc(team, func(o [2]string) bool { return !slices.Contains(chosen, o[0]) })
	}
	help := func(it *desk.Item, words string) *desk.Item {
		it.GetField().Help = words
		return it
	}
	who := desk.Checks("recipients", "Officers", chosen, team.Options(""))
	who.ShowWhen = []*screensv1.DrawerCondition{{Field: "audience", Values: []string{"some"}}}
	audience := "all"
	if !everyone {
		audience = "some"
	}
	return desk.Form(title, "Guidance on the priorities for the officers on your team", "Save guidance",
		number("title", "Title", g.Title, "For example: Prioritise SSA collection in client schools", true),
		desk.Area("instruction", "What the officers should do", g.Instruction, true, 0, ""),
		help(desk.Area("expected_change", "Change expected in schools", g.Change, false, 0, ""), "Optional: what should be different in the schools when this works."),
		desk.Select("priority_id", "Country priority it serves", g.Priority, false, priorities.Options("No specific priority")),
		help(desk.Select("milestone_id", "Milestone it serves", g.Milestone, false, steps.Options("No specific milestone")), "Optional. A milestone sets its priority for you."),
		desk.Day("review_on", "Review the responses on", isoOf(g.Review), false, "Optional: the day you will read how the officers responded."),
		desk.Select("audience", "Who it is for", audience, true, desk.Choices{{"all", "Every officer on my team"}, {"some", "The officers I choose"}}.Options("")),
		who,
		desk.Tick("issue", "Issue to the officers now", false, "Leave unticked to keep a draft only you can read."),
		desk.Line("Each officer it is issued to is notified and asked to acknowledge it with what they will do.")), nil
}

func newGuidanceDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.Is(lead) {
		return nil, desk.Refuse(leadsOnly)
	}
	return guidanceForm(c, "New guidance", pageYear(c), nil, nil)
}

func pageYear(c *desk.Call) string {
	if fy := strings.TrimSpace(c.Query.Get("fy")); len(fy) == 4 {
		return fy
	}
	return schooldirectory.OperationalFY(c.Now)
}

func (g *guidance) editable() error {
	switch {
	case g.Withdrawn != nil:
		return desk.Refuse(wasWithdrawn)
	case g.Issued != nil:
		return desk.Refuse("This guidance has reached the officers, so it can no longer be changed. Withdraw it and issue new guidance instead.")
	}
	return nil
}

func editGuidanceDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	g, err := ownGuidance(c, "")
	if err != nil {
		return nil, err
	}
	if err := g.editable(); err != nil {
		return nil, err
	}
	list, err := receiptsOf(c, g.ID)
	if err != nil {
		return nil, err
	}
	return guidanceForm(c, "Edit guidance", g.FY, g, list)
}

func dayGiven(c *desk.Call, name, label string) (*time.Time, error) {
	raw := c.Values.Text(name)
	if raw == "" {
		return nil, nil
	}
	day, ok := desk.ISODay(raw)
	if !ok {
		return nil, desk.Refuse("Enter %s as a date.", label)
	}
	return &day, nil
}

// guidanceDraft is what a form asks for, checked (guidance._clean).
type guidanceDraft struct {
	title, instruction, change, fy string
	priority, milestone            *string
	review                         *time.Time
	staff, users                   []string
}

func readForm(c *desk.Call, was *guidance) (*guidanceDraft, error) {
	w := &guidanceDraft{title: c.Values.Text("title"), instruction: c.Values.Text("instruction"), change: c.Values.Text("expected_change"), fy: pageYear(c)}
	if was != nil {
		w.fy = was.FY
	}
	switch {
	case w.title == "":
		return nil, desk.Refuse("Give the guidance a title the officers will recognise.")
	case len([]rune(w.title)) > 200:
		return nil, desk.Refuse("Keep the title to 200 characters.")
	case w.instruction == "":
		return nil, desk.Refuse("Write the instruction: what the officers should do.")
	}
	priority, step := c.Values.Text("priority_id"), c.Values.Text("milestone_id")
	country, err := homeOf(c)
	if err != nil {
		return nil, err
	}
	if priority != "" || step != "" {
		var id, fy string
		offered := false
		const mine = `, (p.country_id = $2 OR $2 = '' OR NOT EXISTS (SELECT 1 FROM hr_strategic_priority o WHERE o.fy = p.fy AND o.level = 'country'
  AND o.cycle_id IS NOT NULL AND o.country_id = $2)) FROM hr_strategic_priority p `
		if priority != "" {
			found, err := c.One(`SELECT p.id, p.fy`+mine+`WHERE p.id = $1 AND p.level = 'country' AND p.cycle_id IS NOT NULL`, []any{priority, country}, &id, &fy, &offered)
			if err != nil {
				return nil, err
			}
			if !found {
				return nil, desk.Refuse("Choose a country priority from the list.")
			}
		}
		if step != "" {
			found, err := c.One(`SELECT p.id, p.fy`+mine+`JOIN hr_priority_milestone m ON m.priority_id = p.id WHERE m.id = $1 AND p.level = 'country' AND p.cycle_id IS NOT NULL`,
				[]any{step, country}, &id, &fy, &offered)
			if err != nil {
				return nil, err
			}
			if !found {
				return nil, desk.Refuse("Choose a milestone from the list.")
			}
			if priority != "" && priority != id {
				return nil, desk.Refuse("The milestone belongs to a different priority. Choose the milestone's own priority, or leave the priority empty.")
			}
			w.milestone = &step
		}
		if !offered {
			return nil, desk.Refuse("Choose a priority from your country's plan.")
		}
		w.priority, w.fy = &id, fy
	}
	if w.review, err = dayGiven(c, "review_on", "the review date"); err != nil {
		return nil, err
	}
	if w.review != nil && w.review.Before(c.Today()) && (was == nil || was.Review == nil || !was.Review.Equal(*w.review)) {
		return nil, desk.Refuse("Choose a review date from today onwards.")
	}
	team, users, err := officers(c)
	if err != nil {
		return nil, err
	}
	everyone := c.Values.Text("audience") != "some"
	picked := c.Values.List("recipients")
	for _, id := range picked {
		if !everyone && !team.Has(id) {
			return nil, desk.Refuse("Choose officers on your team.")
		}
	}
	for _, o := range team {
		if everyone || slices.Contains(picked, o[0]) {
			w.staff, w.users = append(w.staff, o[0]), append(w.users, users[o[0]])
		}
	}
	switch {
	case len(team) == 0:
		return nil, desk.Refuse("No officers are assigned to you yet, so there is nobody to guide.")
	case len(w.staff) == 0:
		return nil, desk.Refuse("Choose the officers this guidance is for, or send it to every officer on your team.")
	}
	return w, nil
}

// address is _set_recipients.
func address(c *desk.Call, id string, w *guidanceDraft) error {
	if _, err := c.Exec(`DELETE FROM cce_team_guidance_receipt WHERE guidance_id = $1 AND recipient_staff_id <> ALL($2)`, id, w.staff); err != nil {
		return err
	}
	for i, staff := range w.staff {
		if _, err := c.Exec(`INSERT INTO cce_team_guidance_receipt (created_at, updated_at, id, guidance_id, recipient_staff_id, recipient_user_id, response)
 VALUES ($1, $1, $2, $3, $4, $5, '') ON CONFLICT (guidance_id, recipient_staff_id) DO NOTHING`, c.Now, cuid.New(), id, staff, w.users[i]); err != nil {
			return err
		}
	}
	return nil
}

// saved answers a save, issuing the guidance when the form asked for that.
func (w *guidanceDraft) saved(c *desk.Call, id, draft string) (desk.Answer, error) {
	back := desk.Answer{Message: draft, Redirect: guidancePage + "?fy=" + w.fy}
	if !c.Values.On("issue") {
		return back, nil
	}
	back.Message = sentWords
	return back, send(c, &guidance{ID: id, Title: w.title, Instruction: w.instruction, Review: w.review})
}

func draftGuidance(c *desk.Call) (desk.Answer, error) {
	if !c.Is(lead) {
		return desk.Answer{}, desk.Refuse(leadsOnly)
	}
	w, err := readForm(c, nil)
	if err != nil {
		return desk.Answer{}, err
	}
	country, err := homeOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO cce_team_guidance (created_at, updated_at, id, author_id, fy, country, title, priority_id, milestone_id, instruction, expected_change, review_on)
 VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, c.Now, id, c.Person.UserID, w.fy, country, w.title, w.priority, w.milestone, w.instruction, w.change, w.review); err != nil {
		return desk.Answer{}, err
	}
	if err := address(c, id, w); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("cce.team_guidance_drafted", guidanceKind, id, map[string]any{"fy": w.fy, "recipients": w.staff, "priority_id": orNothing(w.priority),
		"milestone_id": orNothing(w.milestone)}); err != nil {
		return desk.Answer{}, err
	}
	return w.saved(c, id, "Guidance saved as a draft. Issue it when it is ready.")
}

func updateGuidance(c *desk.Call) (desk.Answer, error) {
	g, err := ownGuidance(c, lockGuidance)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := g.editable(); err != nil {
		return desk.Answer{}, err
	}
	w, err := readForm(c, g)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE cce_team_guidance SET fy = $2, title = $3, priority_id = $4, milestone_id = $5, instruction = $6, expected_change = $7, review_on = $8,
  updated_at = $9 WHERE id = $1`, g.ID, w.fy, w.title, w.priority, w.milestone, w.instruction, w.change, w.review, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := address(c, g.ID, w); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("cce.team_guidance_updated", guidanceKind, g.ID, map[string]any{"recipients": w.staff}); err != nil {
		return desk.Answer{}, err
	}
	return w.saved(c, g.ID, "Draft saved.")
}

// send is issue_guidance: the officers still on the team are told.
func send(c *desk.Call, g *guidance) error {
	team, _, err := officers(c)
	if err != nil {
		return err
	}
	now := []string{}
	for _, o := range team {
		now = append(now, o[0])
	}
	dropped, err := c.Exec(`DELETE FROM cce_team_guidance_receipt WHERE guidance_id = $1 AND recipient_staff_id <> ALL($2)`, g.ID, now)
	if err != nil {
		return err
	}
	list, err := receiptsOf(c, g.ID)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return desk.Refuse("None of the officers chosen for this guidance is on your team any more. Edit the draft and choose who it is for.")
	}
	if _, err := c.Exec(`UPDATE cce_team_guidance SET issued_at = $2, updated_at = $2 WHERE id = $1`, g.ID, c.Now); err != nil {
		return err
	}
	if err := c.Audit("cce.team_guidance_issued", guidanceKind, g.ID, map[string]any{"recipients": len(list), "dropped": dropped}); err != nil {
		return err
	}
	people, body := []string{}, g.Instruction
	for _, r := range list {
		if r.User != "" {
			people = append(people, r.User)
		}
	}
	if g.Review != nil {
		body += " Review on " + g.Review.Format("2 January 2006") + "."
	}
	c.Tells(desk.Notice{Event: guidanceSent, Category: "performance", Priority: "high", Title: "Guidance from " + c.Person.Name + ": " + g.Title,
		Body: clip(body, 500), Kind: guidanceKind, ID: g.ID}, people...)
	return nil
}

// stepDrawer shows the guidance above one decision about it.
func stepDrawer(c *desk.Call, title, submit, note string, allowed func(*guidance) error, fields ...*desk.Item) (*screensv1.PageDrawer, error) {
	g, err := ownGuidance(c, "")
	if err != nil {
		return nil, err
	}
	if err := allowed(g); err != nil {
		return nil, err
	}
	list, err := receiptsOf(c, g.ID)
	if err != nil {
		return nil, err
	}
	return desk.Form(title, "Team Guidance", submit, append([]*desk.Item{desk.Line(note), g.facts(c, false, list)}, fields...)...), nil
}

func (g *guidance) issuable() error {
	switch {
	case g.Withdrawn != nil:
		return desk.Refuse(wasWithdrawn)
	case g.Issued != nil:
		return desk.Refuse("This guidance was already issued.")
	}
	return nil
}

func issueDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	return stepDrawer(c, "Issue guidance", "Issue guidance", "Each officer below is notified and asked to acknowledge it. Issued guidance can no longer be edited, only withdrawn.",
		(*guidance).issuable)
}

func issueGuidance(c *desk.Call) (desk.Answer, error) {
	g, err := ownGuidance(c, lockGuidance)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := g.issuable(); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: sentWords, Redirect: guidancePage}, send(c, g)
}

func reviewable(today time.Time) func(*guidance) error {
	return func(g *guidance) error {
		switch {
		case !g.standing():
			return desk.Refuse(notStanding)
		case g.Review == nil || g.Review.After(today):
			return desk.Refuse(notDue)
		}
		return nil
	}
}

func reviewGuidanceDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	return stepDrawer(c, "Review guidance responses", "Record review",
		"Read each officer's response below. Set the next review date, or leave it empty when no further review is planned.", reviewable(c.Today()),
		desk.Day("next_review", "Next review on", "", false, "Optional. Leave empty to close the review."))
}

func reviewGuidance(c *desk.Call) (desk.Answer, error) {
	next, err := dayGiven(c, "next_review", "the next review date")
	if err != nil {
		return desk.Answer{}, err
	}
	if next != nil && !next.After(c.Today()) {
		return desk.Answer{}, desk.Refuse("Choose a next review date after today, or leave it empty.")
	}
	g, err := ownGuidance(c, lockGuidance)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := reviewable(c.Today())(g); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE cce_team_guidance SET review_on = $2, updated_at = $3 WHERE id = $1`, g.ID, next, c.Now); err != nil {
		return desk.Answer{}, err
	}
	message, on := "Review recorded. No further review is planned.", any(nil)
	if next != nil {
		message, on = "Review recorded. Next review on "+next.Format("2 January 2006")+".", isoOf(next)
	}
	if err := c.Audit("cce.team_guidance_reviewed", guidanceKind, g.ID, map[string]any{"reviewed_due": isoOf(g.Review), "next_review": on}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: message, Redirect: guidancePage}, c.SettleFor(guidanceHeard, guidanceKind, g.ID, c.Person.UserID)
}

func withdrawDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	return stepDrawer(c, "Withdraw guidance", "Withdraw guidance",
		"Withdrawn guidance leaves every officer's Priorities page and To-Do queue. The record and the responses stay in your register.", (*guidance).withdrawable)
}

func (g *guidance) withdrawable() error {
	if g.Withdrawn != nil {
		return desk.Refuse("This guidance was already withdrawn.")
	}
	return nil
}

func withdrawGuidance(c *desk.Call) (desk.Answer, error) {
	g, err := ownGuidance(c, lockGuidance)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := g.withdrawable(); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE cce_team_guidance SET withdrawn_at = $2, updated_at = $2 WHERE id = $1`, g.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("cce.team_guidance_withdrawn", guidanceKind, g.ID, map[string]any{"was_issued": g.Issued != nil}); err != nil {
		return desk.Answer{}, err
	}
	for _, event := range []string{guidanceSent, guidanceHeard} {
		if err := c.Settle(event, guidanceKind, g.ID); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: "Guidance withdrawn.", Redirect: guidancePage}, nil
}

// ── The officer's side ──────────────────────────────────────────────────────

const toMe = `g.issued_at IS NOT NULL AND g.withdrawn_at IS NULL AND (r.recipient_user_id = $1 OR r.recipient_staff_id = $2)`

// myReceipt is guidance that reached the reader, with their own copy of it.
func myReceipt(c *desk.Call, lock string) (*guidance, *receipt, error) {
	none := desk.Refuse("This guidance is not addressed to you, or it was withdrawn.")
	if !c.Is(cceo) {
		return nil, nil, desk.Refuse("The officer the guidance was issued to acknowledges it.")
	}
	rows, err := desk.Rows[receipt](c, `SELECT r.id, r.recipient_staff_id, r.recipient_user_id, '', r.acknowledged_at, r.response FROM cce_team_guidance_receipt r
 JOIN cce_team_guidance g ON g.id = r.guidance_id WHERE `+toMe+` AND g.id = $3`+lock, c.Person.UserID, c.Person.StaffProfileID, c.Args[0])
	if err != nil || len(rows) == 0 {
		if err == nil {
			err = none
		}
		return nil, nil, err
	}
	list, err := desk.Rows[guidance](c, guidanceSQL+"g.id = $1", c.Args[0])
	if err != nil || len(list) == 0 {
		return nil, nil, err
	}
	return &list[0], &rows[0], nil
}

func acknowledgeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	const from = "Guidance from your Programme Lead"
	g, r, err := myReceipt(c, "")
	if err != nil {
		return nil, err
	}
	facts := g.facts(c, true, nil)
	if r.At != nil {
		return desk.Informs(g.Title, from, facts, desk.Lines("You acknowledged", onDay(r.At, c.Zone), "Your response", r.Response)), nil
	}
	return desk.Form(g.Title, from, "Acknowledge", facts, desk.Line("Your Programme Lead reads your response."),
		desk.Area("response", "What you will do", "", true, 0, "The change you will make, and in which schools")), nil
}

// acknowledge is acknowledge_guidance.
func acknowledge(c *desk.Call) (desk.Answer, error) {
	response := c.Values.Text("response")
	if response == "" && c.Is(cceo) {
		return desk.Answer{}, desk.Refuse("Say what you will do with this guidance: the change you will make and where.")
	}
	g, r, err := myReceipt(c, " FOR UPDATE OF r")
	if err != nil {
		return desk.Answer{}, err
	}
	if r.At != nil {
		return desk.Answer{}, desk.Refuse("You already acknowledged this guidance.")
	}
	if _, err := c.Exec(`UPDATE cce_team_guidance_receipt SET acknowledged_at = $2, response = $3, updated_at = $2 WHERE id = $1`, r.ID, c.Now, response); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("cce.team_guidance_acknowledged", guidanceKind, g.ID, map[string]any{"receipt_id": r.ID}); err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: guidanceHeard, Category: "performance", Priority: "normal", Title: c.Person.Name + " acknowledged your guidance",
		Body: clip(g.Title+". "+response, 500), Kind: guidanceKind, ID: g.ID}, g.Author)
	return desk.Answer{Message: "Guidance acknowledged. Your Programme Lead has been told.", Redirect: officerPage},
		c.SettleFor(guidanceSent, guidanceKind, g.ID, c.Person.UserID)
}

// drawInbox puts the officer's guidance on their Priorities page.
func drawInbox(c *desk.Call, page *screensv1.GetPageResponse) error {
	if !c.Is(cceo) {
		return nil
	}
	type line struct {
		ID, Title, From, Priority, Milestone string
		Issued, Review, At                   *time.Time
	}
	rows, err := desk.Rows[line](c, `SELECT g.id, g.title, COALESCE(NULLIF(u.name, ''), 'Your Programme Lead'), COALESCE(p.title, ''), COALESCE(m.title, ''), g.issued_at, g.review_on,
  r.acknowledged_at FROM cce_team_guidance_receipt r JOIN cce_team_guidance g ON g.id = r.guidance_id LEFT JOIN "user" u ON u.id = g.author_id
 LEFT JOIN hr_strategic_priority p ON p.id = g.priority_id LEFT JOIN hr_priority_milestone m ON m.id = g.milestone_id
 WHERE `+toMe+` ORDER BY (r.acknowledged_at IS NOT NULL), g.issued_at DESC LIMIT 20`, c.Person.UserID, c.Person.StaffProfileID)
	if err != nil || len(rows) == 0 {
		return err
	}
	t := &screensv1.PageTable{Title: "Guidance from your Programme Lead"}
	for _, h := range []string{"Guidance", "From", "Priority served", "Issued", "Review on", "State"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: h})
	}
	for _, r := range rows {
		state, button := "Awaiting your acknowledgement", desk.Button("Acknowledge", guidancePage+"/"+r.ID+"/acknowledge", true)
		if r.At != nil {
			state, button = "Acknowledged "+onDay(r.At, c.Zone), desk.Button("Open", guidancePage+"/"+r.ID+"/acknowledge", false)
		}
		serves := strings.Trim(r.Priority+" · "+r.Milestone, " ·")
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: r.Title, Strong: true}, {Text: r.From}, {Text: serves}, {Text: onDay(r.Issued, c.Zone)},
			{Text: onDay(r.Review, time.UTC)}, {Text: state}}}
		desk.Act(row, button)
		t.Rows = append(t.Rows, row)
	}
	page.Blocks = append([]*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Table{Table: t}}}, page.Blocks...)
	return nil
}
