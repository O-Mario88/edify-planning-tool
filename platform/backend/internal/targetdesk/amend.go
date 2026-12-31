package targetdesk

import (
	"maps"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/milestonefigures"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// An approved figure changes only here (target_distribution's
// request_amendment and approve_amendment): one person asks, with a reason,
// and another who may approve the holder's spread decides. The existing
// application checks and applies these but draws no way to ask for one.
// What was asked, by whom, and both figures stay on record.

const (
	annualChange  = "amendment"
	quarterChange = "reforecast"
	waiting       = "requested"
	declined      = "rejected"
	amendmentKind = "MilestoneAllocationAmendment"
)

var changeKinds = desk.Choices{{annualChange, "The annual target"}, {quarterChange, "The quarterly spread, same annual target"}}

func amendRoutes() []desk.Route {
	return []desk.Route{
		{Path: masterPage + "/milestones/([^/]+)/holders", Gate: masterPage, Drawer: holdersDrawer},
		{Path: masterPage + "/allocations/([^/]+)/quarters", Gate: masterPage, Drawer: quartersDrawer, Save: approveQuarters},
		{Path: masterPage + "/allocations/([^/]+)/amend", Gate: masterPage, Drawer: amendDrawer, Save: requestAmendment},
		{Path: masterPage + "/changes/([^/]+)", Gate: masterPage, Drawer: decideDrawer, Save: decideAmendment},
		{Path: teamPage + "/allocations/([^/]+)/amend", Gate: teamPage, Drawer: amendDrawer, Save: requestAmendment},
		{Path: teamPage + "/changes/([^/]+)", Gate: teamPage, Drawer: decideDrawer, Save: decideAmendment},
	}
}

// homePage is where this person works on targets.
func homePage(c *desk.Call) string {
	if c.Is(lead) {
		return teamPage
	}
	return masterPage
}

// mayAmend is who may ask for a change: Impact Assessment and the Country
// Director for any figure, a lead for the people they supervise and for the
// target their own team received ("IA and PLs Set target based on each PL",
// owner, 30 December 2026). Impact Assessment decides that one.
func mayAmend(c *desk.Call, a *allocation) error {
	switch {
	case c.Is(ia, director) && c.May(allocateRight):
		return nil
	case !c.Is(lead):
		return desk.Refuse("An approved target is changed by Impact Assessment, the Country Director or the supervising Program Lead.")
	case a.Kind == teamScope && a.Team == c.Person.StaffProfileID && a.Team != "":
		return nil
	case a.Kind == teamScope:
		return desk.Refuse("A Program Lead asks for a change to their own team's target only.")
	}
	return mayApproveSpread(c, a)
}

// changeTo is the approved figure a change is asked of.
func changeTo(c *desk.Call, id string, lock bool) (*milestone, *allocation, error) {
	a, err := allocationOf(c, id, lock)
	if err != nil {
		return nil, nil, err
	}
	if err := mayAmend(c, a); err != nil {
		return nil, nil, err
	}
	if a.Status != approved {
		return nil, nil, desk.Refuse("Only an approved (locked) allocation is amended; a draft is simply edited before approval.")
	}
	m, err := milestoneOf(c, a.Milestone, false)
	return m, a, err
}

// figureChange is one amendment.
type figureChange struct {
	ID, Allocation, Kind, Reason, Status, By string
	Was, Now                                 *string
	Quarters                                 string
	Asked                                    time.Time
	Asker, Decider                           string
}

func changes(c *desk.Call, where string, args ...any) ([]figureChange, error) {
	return desk.Rows[figureChange](c, `SELECT x.id, x.allocation_id, x.kind, x.reason, x.status, x.requested_by, x.previous_target::text, x.new_target::text,
  x.new_quarters::text, x.created_at, COALESCE(asker.name, ''), COALESCE(decider.name, '')
 FROM hr_milestone_allocation_amendment x LEFT JOIN "user" asker ON asker.id = x.requested_by LEFT JOIN "user" decider ON decider.id = x.approved_by
 WHERE `+where, args...)
}

// says is a change in words: "18 → 15".
func (x figureChange) says(unit string) string {
	if x.Kind == quarterChange {
		q := figures(x.Quarters)
		words := []string{}
		for _, name := range quarterNames {
			v := q[name]
			words = append(words, name+" "+plainly(&v))
		}
		return strings.Join(words, ", ")
	}
	return strings.TrimSpace(figure(x.Was) + " → " + figure(x.Now) + " " + unit)
}

func amendDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, a, err := changeTo(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	past, err := changes(c, "x.allocation_id = $1 ORDER BY x.created_at DESC LIMIT 20", a.ID)
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{desk.Facts("Holder", a.Holder, "Annual target", strings.TrimSpace(figure(&a.Target)+" "+m.Unit)),
		desk.Line("Someone else who may approve this holder's targets decides the change. The approved figure stands until then, and work already verified keeps counting.")}
	if slices.ContainsFunc(past, func(x figureChange) bool { return x.Status == waiting }) {
		items = append(items, desk.Note("A change to this figure is already waiting for a decision.", "warning"))
		return desk.Informs("Change an approved target", m.Title, append(items, pastChanges(past, m.Unit)...)...), nil
	}
	annual := number("newTarget", "New annual target", figure(&a.Target), "", false)
	annual.ShowWhen = []*screensv1.DrawerCondition{{Field: "kind", Values: []string{annualChange}}}
	items = append(items, desk.Select("kind", "What changes", annualChange, true, changeKinds.Options("")), annual)
	held := figures(a.Quarters)
	for _, q := range quarterNames {
		v := held[q]
		field := number(strings.ToLower(q), q, plainly(&v), "", false)
		field.ShowWhen = []*screensv1.DrawerCondition{{Field: "kind", Values: []string{quarterChange}}}
		items = append(items, field)
	}
	items = append(items, desk.Area("reason", "Reason", "", true, 0, "Why the figure has to change"))
	return desk.Form("Change an approved target", m.Title, "Ask for the change", append(items, pastChanges(past, m.Unit)...)...), nil
}

// pastChanges is every change asked of a figure, the latest first.
func pastChanges(past []figureChange, unit string) []*desk.Item {
	if len(past) == 0 {
		return nil
	}
	items := []*desk.Item{desk.Heading("Changes so far")}
	for _, x := range past {
		words := []string{x.says(unit), changeWords[x.Status], "asked by " + x.Asker + " on " + x.Asked.Format("2 Jan 2006")}
		if x.Decider != "" {
			words = append(words, "decided by "+x.Decider)
		}
		items = append(items, desk.Line(strings.Join(words, " · ")+". "+x.Reason))
	}
	return items
}

var changeWords = map[string]string{waiting: "Waiting for a decision", approved: "Approved", declined: "Declined"}

// closedQuarters is _assert_reforecast_moves_future_only: a quarter already
// over keeps its figure.
func closedQuarters(c *desk.Call, m *milestone, a *allocation, want map[string]pydecimal.Decimal) error {
	today, held := c.Today(), figures(a.Quarters)
	for _, q := range quarterNames {
		_, end := targets.QuarterRange(m.FY, q)
		if was, ok := held[q]; ok && !end.After(today) && was.Cmp(want[q]) != 0 {
			return desk.Refuse("%s has already closed — a reforecast may only move targets between remaining quarters.", q)
		}
	}
	return nil
}

// requestAmendment is request_amendment.
func requestAmendment(c *desk.Call) (desk.Answer, error) {
	m, a, err := changeTo(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse("An amendment requires a reason.")
	}
	open := false
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM hr_milestone_allocation_amendment WHERE allocation_id = $1 AND status = 'requested')`, []any{a.ID}, &open); err != nil {
		return desk.Answer{}, err
	}
	if open {
		return desk.Answer{}, desk.Refuse("A change to this figure is already waiting for a decision.")
	}
	kind := c.Values.Text("kind")
	target, quarters := a.Target, map[string]string{}
	switch kind {
	case annualChange:
		value, err := pydecimal.Parse(strings.ReplaceAll(c.Values.Text("newTarget"), ",", ""))
		if err != nil {
			return desk.Answer{}, desk.Refuse("The new annual target must be numeric.")
		}
		value = value.Quantize(-2)
		switch {
		case value.Sign() <= 0:
			return desk.Answer{}, desk.Refuse("The new annual target must be greater than zero.")
		case m.Measure == "count" && value.Cmp(value.Quantize(0)) != 0:
			return desk.Answer{}, desk.Refuse("Count targets must be whole numbers.")
		case value.Cmp(q2(&a.Target)) == 0:
			return desk.Answer{}, desk.Refuse("That is the target already approved. Enter the figure it should change to.")
		}
		target = value.String()
	case quarterChange:
		want, err := entered(c, m, a)
		if err != nil {
			return desk.Answer{}, err
		}
		if err := closedQuarters(c, m, a, want); err != nil {
			return desk.Answer{}, err
		}
		for q, v := range want {
			quarters[q] = v.String()
		}
	default:
		return desk.Answer{}, desk.Refuse("Choose what changes: the annual target or the quarterly spread.")
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO hr_milestone_allocation_amendment (created_at, updated_at, id, allocation_id, kind, reason, previous_target, new_target,
  previous_quarters, new_quarters, requested_by, status) VALUES ($1, $1, $2, $3, $4, $5, $6::numeric, $7::numeric, $8::jsonb, $9, $10, 'requested')`,
		c.Now, id, a.ID, kind, reason, a.Target, target, a.Quarters, quarters, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	deciders, err := decidersOf(c, a, c.Person.UserID)
	if err != nil {
		return desk.Answer{}, err
	}
	x := figureChange{Kind: kind, Was: &a.Target, Now: &target}
	what := "the quarterly spread"
	if kind == annualChange {
		what = x.says(m.Unit)
	}
	c.Tells(desk.Notice{Event: "target_allocation.change_requested", Category: "performance", Priority: "high", Title: "A target change needs your decision",
		Body: a.Holder + " · “" + m.Title + "”: " + what + ". " + clip(reason, 300), Kind: amendmentKind, ID: id}, deciders...)
	message := "Change sent for approval."
	if len(deciders) == 0 {
		message = "Change recorded. Nobody else can decide it yet: it needs another person in Impact Assessment."
	}
	return desk.Answer{Message: message, Redirect: homePage(c) + "?fy=" + m.FY},
		c.Audit("hr.milestone_allocation_amendment_requested", allocationKind, a.ID, map[string]any{"amendment": id, "kind": kind, "previousTarget": a.Target, "newTarget": target})
}

// decidersOf are the staff who may decide a change someone asked for: Impact
// Assessment, and for an officer's figure the lead whose team it is.
func decidersOf(c *desk.Call, a *allocation, asker string) ([]string, error) {
	return desk.Column[string](c, `SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE sp.deleted_at IS NULL AND u.status = 'active' AND u.id <> $1 AND ($2 = ANY(u.roles)
  OR ($3 = 'employee' AND sp.id = (SELECT team_id FROM hr_milestone_allocation WHERE id = NULLIF($4, '')))) ORDER BY sp.id`, asker, ia, a.Kind, a.Parent)
}

// waitingChange is a change with what it is asked of.
func waitingChange(c *desk.Call, id string, lock bool) (*figureChange, *milestone, *allocation, error) {
	where := "x.id = $1"
	if lock {
		where += " FOR UPDATE OF x"
	}
	rows, err := changes(c, where, id)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(rows) == 0 {
		return nil, nil, nil, desk.Refuse("That change no longer exists.")
	}
	x := &rows[0]
	a, err := allocationOf(c, x.Allocation, lock)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := mayApproveSpread(c, a); err != nil {
		return nil, nil, nil, err
	}
	m, err := milestoneOf(c, a.Milestone, false)
	return x, m, a, err
}

const ownChange = "You asked for this change. Someone else who may approve it decides."

func decideDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, m, a, err := waitingChange(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{desk.Facts("Holder", a.Holder, "Change", x.says(m.Unit), "Asked by", x.Asker, "Asked on", x.Asked.Format("2 Jan 2006"), "Status", changeWords[x.Status]), desk.Line(x.Reason)}
	switch {
	case x.Status != waiting:
		return desk.Informs("Target change", m.Title, items...), nil
	case x.By == c.Person.UserID:
		return desk.Informs("Target change", m.Title, append(items, desk.Note(ownChange, "info"))...), nil
	}
	if x.Kind == annualChange {
		items = append(items, desk.Line("Once approved, the quarterly spread is approved again against the new figure. Work already verified keeps counting."))
	}
	return desk.Form("Decide a target change", m.Title, "Save decision", append(items,
		desk.Select("decision", "Decision", "", true, desk.Choices{{"approve", "Approve the change"}, {"decline", "Decline it"}}.Options("Choose")))...), nil
}

// decideAmendment is approve_amendment, and its refusal.
func decideAmendment(c *desk.Call) (desk.Answer, error) {
	x, m, a, err := waitingChange(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	decision := c.Values.Text("decision")
	switch {
	case x.Status != waiting:
		return desk.Answer{}, desk.Refuse("This change was already decided.")
	case x.By == c.Person.UserID:
		return desk.Answer{}, desk.Refuse(ownChange)
	case !desk.Among(decision, "approve", "decline"):
		return desk.Answer{}, desk.Refuse("Choose whether to approve or decline the change.")
	}
	back := homePage(c) + "?fy=" + m.FY
	status, event := approved, "hr.milestone_allocation_amended"
	if decision == "decline" {
		status, event = declined, "hr.milestone_allocation_amendment_declined"
	}
	if _, err := c.Exec(`UPDATE hr_milestone_allocation_amendment SET status = $2, approved_by = $3, approved_at = $4, updated_at = $4 WHERE id = $1`,
		x.ID, status, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	warnings := []string{}
	if status == approved {
		if warnings, err = apply(c, m, a, x); err != nil {
			return desk.Answer{}, err
		}
	}
	tellChange(c, m, a, x, status)
	message := "Change declined. The approved figure stands."
	if status == approved {
		message = strings.Join(append([]string{"Change approved and applied."}, warnings...), " ")
	}
	return desk.Answer{Message: message, Redirect: back}, c.Audit(event, allocationKind, a.ID, map[string]any{"amendment": x.ID, "kind": x.Kind,
		"previousTarget": figure(x.Was), "newTarget": figure(x.Now), "warnings": warnings})
}

// apply writes an approved change and lays the figure's periods out again.
// What no longer adds up is said now, not found later.
func apply(c *desk.Call, m *milestone, a *allocation, x *figureChange) ([]string, error) {
	var spread map[string]pydecimal.Decimal
	if x.Kind == annualChange {
		if q2(x.Was).Cmp(q2(&a.Target)) != 0 || x.Now == nil {
			return nil, desk.Refuse("The approved figure has changed since this was asked. Decline it and ask again.")
		}
		a.Target = *x.Now
		// The old spread added up to the old figure: a suggested one holds
		// until the new one is approved.
		days, err := daysOf(c, a, m.FY)
		if err != nil {
			return nil, err
		}
		spread = suggested(m, a, days)
		if _, err := c.Exec(`UPDATE hr_milestone_allocation SET allocated_target = $2::numeric, version = version + 1, quarter_status = 'draft', quarter_distribution = '{}',
  updated_at = $3 WHERE id = $1`, a.ID, a.Target, c.Now); err != nil {
			return nil, err
		}
	} else {
		spread = figures(x.Quarters)
		if err := closedQuarters(c, m, a, spread); err != nil {
			return nil, err
		}
		quarters := map[string]string{}
		for q, v := range spread {
			quarters[q] = v.String()
		}
		if _, err := c.Exec(`UPDATE hr_milestone_allocation SET quarter_distribution = $2, version = version + 1, updated_at = $3 WHERE id = $1`, a.ID, quarters, c.Now); err != nil {
			return nil, err
		}
	}
	warnings, err := phase(c, m, a, maps.Clone(spread))
	if err != nil {
		return nil, err
	}
	if err := milestonefigures.Refresh(c, c.Tx(), m.ID, c.Now); err != nil {
		return nil, err
	}
	if x.Kind != annualChange || !summable(m.Measure) {
		return warnings, nil
	}
	off := func(b *balance, err error) error {
		if err == nil {
			for _, wrong := range b.errors {
				warnings = append(warnings, "The distribution no longer adds up: "+wrong)
			}
		}
		return err
	}
	if a.Kind == teamScope {
		if err := off(teamBalance(c, m)); err != nil {
			return nil, err
		}
		held := 0
		if _, err := c.One(`SELECT count(*) FROM hr_milestone_allocation a WHERE a.parent_id = $1 AND `+live, []any{a.ID}, &held); err != nil {
			return nil, err
		}
		if held > 0 {
			err = off(memberBalance(c, m, a))
		}
		return warnings, err
	}
	if a.Parent == "" {
		return warnings, nil
	}
	team, err := allocationOf(c, a.Parent, false)
	if err != nil {
		return nil, err
	}
	return warnings, off(memberBalance(c, m, team))
}

// tellChange tells who asked, and once approved who holds the figure.
func tellChange(c *desk.Call, m *milestone, a *allocation, x *figureChange, status string) {
	asker, err := desk.Column[string](c, `SELECT id FROM staff_profile WHERE user_id = $1 AND deleted_at IS NULL`, x.By)
	if err != nil {
		c.Logger().WarnContext(c, "who asked for a target change was not read", "error", err.Error())
	}
	notice := desk.Notice{Event: "target_allocation.change_decided", Category: "performance", Priority: "high", Title: "Target change " + strings.ToLower(changeWords[status]),
		Body: a.Holder + " · “" + m.Title + "”: " + x.says(m.Unit) + ".", Kind: amendmentKind, ID: x.ID}
	c.Tells(notice, asker...)
	holder := a.Employee
	if holder == "" {
		holder = a.Team
	}
	if status == approved && holder != "" && !slices.Contains(asker, holder) {
		c.Tells(desk.Notice{Event: "target_allocation.approved", Category: "performance", Priority: "high", Title: "Annual target changed",
			Body: "Your FY" + m.FY + " target for “" + m.Title + "” changed: " + x.says(m.Unit) + ".", Kind: milestoneKind, ID: m.ID}, holder)
	}
}

// holdersDrawer lists who holds a published milestone's figures.
func holdersDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.Is(ia, director, admin) {
		return nil, desk.Refuse("%s", iaOnly)
	}
	m, err := milestoneOf(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	b, err := teamBalance(c, m)
	if err != nil {
		return nil, err
	}
	if len(b.rows) == 0 {
		return desk.Informs("Who holds this target", m.Title, desk.Note("No Program Lead holds a share yet.", "info")), nil
	}
	return desk.Informs("Who holds this target", m.Title, lockedFigures(c, m, b)...), nil
}

// lockedFigures is a distribution's approved figures with what may be done
// to each.
func lockedFigures(c *desk.Call, m *milestone, b *balance) []*desk.Item {
	base := teamPage + "/allocations/"
	if homePage(c) == masterPage {
		base = masterPage + "/allocations/"
	}
	t := &screensv1.PageTable{Title: "Approved figures", Columns: []*screensv1.PageColumn{{Label: "Holder"}, {Label: "Annual target", Numeric: true}, {Label: "Quarterly spread"}}}
	for i := range b.rows {
		a := &b.rows[i]
		state := &screensv1.PageCell{Text: "Draft", Tone: "neutral"}
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: a.Holder, Strong: true}, {Text: strings.TrimSpace(figure(&a.Target) + " " + m.Unit)}, state}}
		if a.Status == approved {
			state.Text, state.Tone = "Spread pending", "warning"
			if a.Spread == approved {
				state.Text, state.Tone = "Spread approved", "success"
			} else if mayApproveSpread(c, a) == nil {
				path := teamPage + "/" + a.ID + "/quarters"
				if homePage(c) == masterPage {
					path = base + a.ID + "/quarters"
				}
				desk.Act(row, desk.Button("Approve spread", path, true))
			}
			if mayAmend(c, a) == nil {
				desk.Act(row, desk.Button("Change", base+a.ID+"/amend", false))
			}
		}
		t.Rows = append(t.Rows, row)
	}
	t.Subtitle = plural(int64(len(b.rows)), "holder")
	return []*desk.Item{{Kind: &screensv1.DrawerItem_Block{Block: &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}}}}
}
