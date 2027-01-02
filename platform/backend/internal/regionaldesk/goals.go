package regionaldesk

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

const goalsPage = root + "/priorities"

func goalRoutes() []desk.Route {
	at := goalsPage + "/" + id
	return []desk.Route{
		{Path: goalsPage + "/new", Drawer: goalForm, Save: saveGoal},
		{Path: at + "/assign", Drawer: shareForm, Save: saveShare},
		{Path: at + "/share", Drawer: changeForm, Save: saveChange},
		{Path: at + "/unassign", Drawer: unassignForm, Save: saveUnassign},
		{Path: at + "/milestone", Drawer: milestoneForm, Save: saveMilestone},
		{Path: at + "/milestone-done", Drawer: milestoneDoneForm, Save: saveMilestoneDone},
		{Path: at + "/withdraw", Drawer: withdrawForm, Save: saveWithdraw},
		{Path: at + "/report", Drawer: reportForm, Save: saveReport},
		{Path: at + "/review", Drawer: reviewForm, Save: saveReview},
	}
}

// number reads a figure to two places at most.
func number(c *desk.Call, name, missing string) (float64, error) {
	v, err := strconv.ParseFloat(strings.ReplaceAll(c.Values.Text(name), ",", ""), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 1e14 || math.Abs(v*100-math.Round(v*100)) > 1e-4 {
		return 0, desk.Refuse("%s", missing)
	}
	return math.Round(v*100) / 100, nil
}

func yearEnd(fy string) time.Time {
	n, _ := strconv.Atoi(fy)
	return time.Date(n, time.September, 30, 0, 0, 0, 0, time.UTC)
}

func amount(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func quantity(name, label, value string, required bool, help string) *desk.Item {
	least, step := 0.0, 0.01
	return desk.Field(&desk.F{Kind: "number", Name: name, Label: label, Value: value, Required: required, Min: &least, Step: &step, Help: help})
}

func goalForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, r, err := region(c, orgstructure.PrioritiesSet)
	if err != nil {
		return nil, err
	}
	goals, err := strategic(c)
	if err != nil {
		return nil, err
	}
	fy := year(c)
	return desk.Form("Add regional priority", r.Name+", FY"+fy, "Add priority", desk.Input("text", "title", "Priority", "", true), desk.Area("description", "What it should achieve", "", false, 2000, ""),
		desk.Select("strategic", "Strategic priority it belongs to", "", false, goals.Options("None")), desk.Select("measure", "Measured by", "", true, desk.Choices(regional.Measures()).Options("Choose a measure")),
		desk.Field(&desk.F{Kind: "text", Name: "unit", Label: "Unit", Help: "Only for progress reported by hand, such as schools or partnerships."}), quantity("target", "Annual target", "", true, "A percentage is a level every holder keeps. A count is divided between holders."),
		desk.Day("due_on", "Due", yearEnd(fy).Format(time.DateOnly), true, "Inside the fiscal year, 1 October to 30 September.")), nil
}

func saveGoal(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	_, r, err := region(c, orgstructure.PrioritiesSet)
	if err != nil {
		return none, err
	}
	fy := year(c)
	title, err := must(c, "title", "Name the priority.", 200)
	if err != nil {
		return none, err
	}
	key := c.Values.Text("measure")
	unit, rate, known := regional.MeasureUnit(key)
	if !known {
		return none, desk.Refuse("Choose what it is measured by.")
	}
	if key == regional.Manual {
		if unit, err = must(c, "unit", "Say what is counted, such as schools or partnerships.", 40); err != nil {
			return none, err
		}
	}
	target, err := number(c, "target", "Give the target as a number.")
	if err != nil {
		return none, err
	}
	if target <= 0 {
		return none, desk.Refuse("Give a target above zero.")
	}
	if rate && target > 100 {
		return none, desk.Refuse("A percentage target goes up to 100.")
	}
	if !rate && key != regional.Manual && target != math.Trunc(target) {
		return none, desk.Refuse("Give a whole number for this measure.")
	}
	due, err := day(c, "due_on", "Set when it is due.")
	if err != nil {
		return none, err
	}
	if due.After(yearEnd(fy)) || !due.After(yearEnd(fy).AddDate(-1, 0, 0)) {
		return none, desk.Refuse("Set a day inside FY%s, 1 October to 30 September.", fy)
	}
	parent := c.Values.Text("strategic")
	if parent != "" {
		goals, err := strategic(c)
		if err != nil {
			return none, err
		}
		if !goals.Has(parent) {
			return none, desk.Refuse("Choose a strategic priority from the list.")
		}
	}
	var made string
	if _, err := c.One(`INSERT INTO org_structure.goal (region_id, fy, strategic_priority_id, title, description, measure, unit, target, due_on, created_by, created_at, updated_at)
 VALUES ($1::uuid, $2, NULLIF($3, ''), $4, $5, $6, $7, $8, $9, $10, $11, $11) RETURNING id::text`, []any{r.ID, fy, parent, title, cut(c.Values.Text("description"), 2000), key, unit, target, due, c.Person.UserID, c.Now}, &made); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Priority added. Now assign its target.", Redirect: goalsPage + "/" + made}, c.Audit("regional_goal.created", "RegionalGoal", made, map[string]any{"title": title, "fy": fy, "measure": key, "target": amount(target), "region": r.Name})
}

// goal is an active goal of a region where the person sets priorities.
func goal(c *desk.Call, ref string) (*orgstructure.Access, regional.Goal, error) {
	g, found, err := regional.ReadGoal(c, c.Q, ref)
	if err != nil {
		return nil, g, err
	}
	a, err := access(c)
	if err != nil {
		return nil, g, err
	}
	if !found || !a.May(g.RegionID, orgstructure.PrioritiesSet) {
		return nil, g, desk.Refuse("This priority is not open to you.")
	}
	return a, g, nil
}

func given(list []regional.Share, but string) float64 {
	sum := 0.0
	for _, x := range list {
		if x.ID != but {
			sum += x.Target
		}
	}
	return math.Round(sum*100) / 100
}

// leaders are the direct reports the Regional Vice President gives a target
// to: those over the whole region. A country's targets are set in the country,
// by its Country Director, Impact Assessment, Program Leads and Project
// Coordinators (Edwin, 2026-12-30).
func leaders(c *desk.Call, a *orgstructure.Access, r orgstructure.Region) []orgstructure.Appointment {
	return slices.DeleteFunc(reports(c, a, r), func(x orgstructure.Appointment) bool { return x.Position.Scope != orgstructure.ScopeRegion })
}

func shareForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	var a *orgstructure.Access
	var g regional.Goal
	var list []regional.Share
	// The goal is read for writing, which the pool's own reads are not.
	if err := c.InTx(func() (err error) {
		if a, g, err = goal(c, c.Args[0]); err != nil {
			return err
		}
		list, err = regional.ReadShares(c, c.Q, g.ID)
		return err
	}); err != nil {
		return nil, err
	}
	_, rate, _ := regional.MeasureUnit(g.Measure)
	r, _ := a.Structure.Region(g.RegionID)
	free := slices.DeleteFunc(leaders(c, a, r), func(x orgstructure.Appointment) bool {
		return slices.ContainsFunc(list, func(y regional.Share) bool { return y.UserID == x.UserID })
	})
	items := []*desk.Item{desk.Select("person", "Regional leader", "", true, reportChoices(free).Options("Choose a regional leader"))}
	if rate {
		items = append(items, desk.Facts("Level to keep", amount(g.Target)+g.Unit))
	} else {
		left := g.Target - given(list, "")
		items = append(items, desk.Facts("Target", amount(g.Target)+" "+g.Unit, "Already assigned", amount(given(list, ""))+" "+g.Unit, "Still to assign", amount(math.Round(left*100)/100)+" "+g.Unit), quantity("target", "Annual target for this person", amount(math.Round(left*100)/100), true, ""))
		items = append(items, quarterFields(regional.Share{})...)
	}
	items = append(items, quantity("weight", "Weight among this person's priorities", "1", true, "Higher counts more in their performance."))
	return desk.Form("Assign target", g.Title, "Assign target", items...), nil
}

func quarterFields(x regional.Share) []*desk.Item {
	value := func(v float64) string {
		if x.ID == "" {
			return ""
		}
		return amount(v)
	}
	return []*desk.Item{quantity("q1", "Q1, October to December", value(x.Q1), false, "Leave all four empty to spread the target evenly."), quantity("q2", "Q2, January to March", value(x.Q2), false, ""),
		quantity("q3", "Q3, April to June", value(x.Q3), false, ""), quantity("q4", "Q4, July to September", value(x.Q4), false, "")}
}

// Spread divides a target over four quarters: whole things stay whole, and
// what does not divide goes to the last quarters, so the four always add up.
func Spread(target float64) [4]float64 {
	unit := 100.0
	if target == math.Trunc(target) {
		unit = 1
	}
	n := int64(math.Round(target * unit))
	var out [4]float64
	for i := range out {
		part := n / 4
		if int64(i) >= 4-n%4 {
			part++
		}
		out[i] = float64(part) / unit
	}
	return out
}

func quarters(c *desk.Call, target float64) ([4]float64, error) {
	var out [4]float64
	empty, sum := true, 0.0
	for i, name := range []string{"q1", "q2", "q3", "q4"} {
		if c.Values.Text(name) == "" {
			continue
		}
		empty = false
		v, err := number(c, name, "Give each quarter as a number.")
		if err != nil {
			return out, err
		}
		if v < 0 {
			return out, desk.Refuse("A quarter's target cannot be below zero.")
		}
		out[i] = v
		sum += v
	}
	if empty {
		return Spread(target), nil
	}
	if math.Abs(sum-target) > 0.001 {
		return out, desk.Refuse("The four quarters add up to %s, not to the annual target of %s.", amount(math.Round(sum*100)/100), amount(target))
	}
	return out, nil
}

// readTerms checks a share's target, quarters and weight against what the
// goal still has to give. But is the share being changed.
func readTerms(c *desk.Call, g regional.Goal, list []regional.Share, but string) (target float64, q [4]float64, weight float64, err error) {
	_, rate, _ := regional.MeasureUnit(g.Measure)
	if rate {
		target, q = g.Target, Spread(g.Target)
	} else {
		if target, err = number(c, "target", "Give the target as a number."); err != nil {
			return
		}
		if target <= 0 {
			err = desk.Refuse("Give a target above zero.")
			return
		}
		if g.Measure != regional.Manual && target != math.Trunc(target) {
			err = desk.Refuse("Give a whole number for this measure.")
			return
		}
		if left := math.Round((g.Target-given(list, but))*100) / 100; target > left {
			err = desk.Refuse("Only %s %s is left to assign.", amount(left), g.Unit)
			return
		}
		if q, err = quarters(c, target); err != nil {
			return
		}
	}
	if weight, err = number(c, "weight", "Give the weight as a number."); err != nil {
		return
	}
	if weight <= 0 || weight > 100 {
		err = desk.Refuse("Give a weight above 0, up to 100.")
	}
	return
}

func saveShare(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	a, g, err := goal(c, c.Args[0])
	if err != nil {
		return none, err
	}
	list, err := regional.ReadShares(c, c.Q, g.ID)
	if err != nil {
		return none, err
	}
	r, _ := a.Structure.Region(g.RegionID)
	people := leaders(c, a, r)
	i := slices.IndexFunc(people, func(x orgstructure.Appointment) bool { return x.UserID == c.Values.Text("person") })
	if i < 0 {
		return none, desk.Refuse("Choose one of the regional leaders. A country's targets are set in the country.")
	}
	who := people[i]
	if slices.ContainsFunc(list, func(x regional.Share) bool { return x.UserID == who.UserID }) {
		return none, desk.Refuse("%s already holds this priority. Change their target instead.", who.Name)
	}
	if err := counted(a.Structure, g, list, who); err != nil {
		return none, err
	}
	target, q, weight, err := readTerms(c, g, list, "")
	if err != nil {
		return none, err
	}
	var made string
	if _, err := c.One(`INSERT INTO org_structure.goal_share (goal_id, user_id, position_key, target, q1, q2, q3, q4, weight, assigned_by, assigned_at, updated_at)
 VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11) RETURNING id::text`, []any{g.ID, who.UserID, who.Position.Key, target, q[0], q[1], q[2], q[3], weight, c.Person.UserID, c.Now}, &made); err != nil {
		return none, err
	}
	if err := c.Trigger(desk.Notice{Event: "regional_goal.assigned", Category: "performance", Priority: "normal", Title: "A regional priority is assigned to you",
		Body: g.Title + ": " + strings.TrimSpace(amount(target)+" "+g.Unit) + " by " + dayWords(g.Due) + ".", Kind: "regional_goal", ID: orgstructure.ShortID(g.ID), Sender: c.Person.UserID}, who.UserID); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Target assigned to " + who.Name + "."}, c.Audit("regional_goal.assigned", "RegionalGoal", g.ID, map[string]any{"share_id": made, "user_id": who.UserID, "position": who.Position.Key, "target": amount(target),
		"quarters": []string{amount(q[0]), amount(q[1]), amount(q[2]), amount(q[3])}, "weight": amount(weight)})
}

// counted refuses a holder whose records would count toward the goal twice:
// two people over the same countries, or one over a region whose every
// country another holder already answers for.
func counted(s *orgstructure.Structure, g regional.Goal, list []regional.Share, who orgstructure.Appointment) error {
	if _, rate, _ := regional.MeasureUnit(g.Measure); rate || g.Measure == regional.Manual {
		return nil
	}
	taken := map[string]string{}
	whole := ""
	for _, x := range list {
		for _, a := range s.Reports(g.RegionID) {
			if a.UserID != x.UserID || a.Position.Key != x.Position {
				continue
			}
			if a.Position.Scope == orgstructure.ScopeRegion {
				whole = a.Name
				continue
			}
			for _, k := range a.Countries {
				taken[k.ID] = a.Name
			}
		}
	}
	if who.Position.Scope == orgstructure.ScopeRegion {
		if whole != "" {
			return desk.Refuse("%s already answers for the region on this priority, and the same records would count twice. Choose someone over a country, or add a second priority.", whole)
		}
		if len(who.Countries) > 0 && !slices.ContainsFunc(who.Countries, func(k orgstructure.Country) bool { return taken[k.ID] == "" }) {
			return desk.Refuse("Every country already has a holder on this priority, so nothing is left to count for %s.", who.Name)
		}
		return nil
	}
	for _, k := range who.Countries {
		if name := taken[k.ID]; name != "" {
			return desk.Refuse("%s already answers for %s on this priority, and the same records would count twice.", name, k.Name)
		}
	}
	if whole != "" && len(taken)+len(who.Countries) >= regionSize(s, g.RegionID) {
		return desk.Refuse("%s answers for the rest of the region on this priority. This would leave them nothing to count.", whole)
	}
	return nil
}

func regionSize(s *orgstructure.Structure, regionID string) int {
	r, _ := s.Region(regionID)
	return len(r.Countries)
}

// share is an active share and its goal, for whoever sets the region's
// priorities.
func share(c *desk.Call) (*orgstructure.Access, regional.Goal, regional.Share, []regional.Share, error) {
	fail := func(err error) (*orgstructure.Access, regional.Goal, regional.Share, []regional.Share, error) {
		return nil, regional.Goal{}, regional.Share{}, nil, err
	}
	var ref string
	found, err := c.One(`SELECT goal_id::text FROM org_structure.goal_share WHERE id::text = $1 AND status = 'active'`, []any{c.Args[0]}, &ref)
	if err != nil {
		return fail(err)
	}
	if !found {
		return fail(desk.Refuse("This target was withdrawn."))
	}
	a, g, err := goal(c, ref)
	if err != nil {
		return fail(err)
	}
	list, err := regional.ReadShares(c, c.Q, g.ID)
	if err != nil {
		return fail(err)
	}
	i := slices.IndexFunc(list, func(x regional.Share) bool { return x.ID == c.Args[0] })
	if i < 0 {
		return fail(desk.Refuse("This target was withdrawn."))
	}
	return a, g, list[i], list, nil
}

func holderName(a *orgstructure.Access, x regional.Share) string {
	for _, h := range a.Structure.Appointments {
		if h.UserID == x.UserID {
			return h.Name
		}
	}
	return "The holder"
}

func changeForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	var out *screensv1.PageDrawer
	err := c.InTx(func() error {
		a, g, x, list, err := share(c)
		if err != nil {
			return err
		}
		items := []*desk.Item{}
		if _, rate, _ := regional.MeasureUnit(g.Measure); rate {
			items = append(items, desk.Facts("Level to keep", amount(g.Target)+g.Unit))
		} else {
			items = append(items, desk.Facts("Most this person can hold", amount(math.Round((g.Target-given(list, x.ID))*100)/100)+" "+g.Unit), quantity("target", "Annual target", amount(x.Target), true, ""))
			items = append(items, quarterFields(x)...)
		}
		items = append(items, quantity("weight", "Weight among this person's priorities", amount(x.Weight), true, ""), desk.Area("reason", "Reason for the change", "", true, 500, ""))
		out = desk.Form("Change target", holderName(a, x)+", "+g.Title, "Save target", items...)
		return nil
	})
	return out, err
}

func saveChange(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	_, g, x, list, err := share(c)
	if err != nil {
		return none, err
	}
	if !regional.Changeable(x) {
		return none, desk.Refuse("A country's targets are set in the country. You can withdraw this one.")
	}
	reason, err := must(c, "reason", "Say why it changes.", 500)
	if err != nil {
		return none, err
	}
	target, q, weight, err := readTerms(c, g, list, x.ID)
	if err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE org_structure.goal_share SET target = $2, q1 = $3, q2 = $4, q3 = $5, q4 = $6, weight = $7, updated_at = $8 WHERE id = $1::uuid`, x.ID, target, q[0], q[1], q[2], q[3], weight, c.Now); err != nil {
		return none, err
	}
	if err := c.Trigger(desk.Notice{Event: "regional_goal.changed", Category: "performance", Priority: "normal", Title: "Your target on a regional priority changed", Body: g.Title + ": " + strings.TrimSpace(amount(target)+" "+g.Unit) + ". " + reason,
		Kind: "regional_goal", ID: orgstructure.ShortID(g.ID), Sender: c.Person.UserID}, x.UserID); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Target saved."}, c.Audit("regional_goal.target_changed", "RegionalGoal", g.ID, map[string]any{"share_id": x.ID, "user_id": x.UserID, "from": amount(x.Target), "to": amount(target),
		"weight_from": amount(x.Weight), "weight_to": amount(weight), "reason": reason})
}

func unassignForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Withdraw target", "It goes back to what is still to assign.", "Withdraw target", desk.Area("reason", "Reason", "", true, 500, "")), nil
}

func saveUnassign(c *desk.Call) (desk.Answer, error) {
	_, g, x, _, err := share(c)
	if err != nil {
		return desk.Answer{}, err
	}
	reason, err := must(c, "reason", "Say why it is withdrawn.", 500)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE org_structure.goal_share SET status = 'withdrawn', updated_at = $2 WHERE id = $1::uuid`, x.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Trigger(desk.Notice{Event: "regional_goal.withdrawn", Category: "performance", Priority: "normal", Title: "A regional priority was withdrawn from you", Body: g.Title + ". " + reason, Kind: "regional_goal", ID: orgstructure.ShortID(g.ID), Sender: c.Person.UserID}, x.UserID); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Target withdrawn."}, c.Audit("regional_goal.unassigned", "RegionalGoal", g.ID, map[string]any{"share_id": x.ID, "user_id": x.UserID, "target": amount(x.Target), "reason": reason})
}

func milestoneForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Add milestone", "", "Add milestone", desk.Input("text", "title", "Milestone", "", true), desk.Day("due_on", "Due", "", true, "")), nil
}

func saveMilestone(c *desk.Call) (desk.Answer, error) {
	_, g, err := goal(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	title, err := must(c, "title", "Name the milestone.", 200)
	if err != nil {
		return desk.Answer{}, err
	}
	due, err := day(c, "due_on", "Set when it is due.")
	if err != nil {
		return desk.Answer{}, err
	}
	if due.After(g.Due) || !due.After(yearEnd(g.FY).AddDate(-1, 0, 0)) {
		return desk.Answer{}, desk.Refuse("Set a day in FY%s, no later than the priority's own due date, %s.", g.FY, dayWords(g.Due))
	}
	if _, err := c.Exec(`INSERT INTO org_structure.goal_milestone (goal_id, title, due_on, created_by, created_at) VALUES ($1::uuid, $2, $3, $4, $5)`, g.ID, title, due, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Milestone added."}, c.Audit("regional_goal.milestone_added", "RegionalGoal", g.ID, map[string]any{"title": title, "due_on": due.Format(time.DateOnly)})
}

func milestoneDoneForm(*desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Mark milestone done", "It counts in the work plan from today.", "Mark done"), nil
}

func saveMilestoneDone(c *desk.Call) (desk.Answer, error) {
	var ref, title, regionID string
	var holds bool
	found, err := c.One(`SELECT g.id::text, m.title, g.region_id::text, EXISTS (SELECT 1 FROM org_structure.goal_share s WHERE s.goal_id = g.id AND s.status = 'active' AND s.user_id = $2)
 FROM org_structure.goal_milestone m JOIN org_structure.goal g ON g.id = m.goal_id AND g.status = 'active' WHERE m.id::text = $1 AND m.done_at IS NULL FOR UPDATE OF m`, []any{c.Args[0], c.Person.UserID}, &ref, &title, &regionID, &holds)
	if err != nil {
		return desk.Answer{}, err
	}
	a, err := access(c)
	if err != nil {
		return desk.Answer{}, err
	}
	_, inPost := a.Position(regionID)
	if !found || !a.May(regionID, orgstructure.PrioritiesSet) && !(holds && inPost) {
		return desk.Answer{}, desk.Refuse("This milestone is done already, or is not yours.")
	}
	if _, err := c.Exec(`UPDATE org_structure.goal_milestone SET done_at = $2, done_by = $3 WHERE id::text = $1`, c.Args[0], c.Now, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Milestone done."}, c.Audit("regional_goal.milestone_done", "RegionalGoal", ref, map[string]any{"title": title})
}

func withdrawForm(*desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Withdraw priority", "Its targets stop counting for everyone who holds it. It stays on record.", "Withdraw priority", desk.Area("reason", "Reason", "", true, 500, "")), nil
}

func saveWithdraw(c *desk.Call) (desk.Answer, error) {
	_, g, err := goal(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	reason, err := must(c, "reason", "Say why it is withdrawn.", 500)
	if err != nil {
		return desk.Answer{}, err
	}
	list, err := regional.ReadShares(c, c.Q, g.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE org_structure.goal SET status = 'withdrawn', updated_at = $2 WHERE id = $1::uuid`, g.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	to := []string{}
	for _, x := range list {
		to = append(to, x.UserID)
	}
	if err := c.Trigger(desk.Notice{Event: "regional_goal.withdrawn", Category: "performance", Priority: "normal", Title: "A regional priority was withdrawn", Body: g.Title + ". " + reason, Kind: "regional_goal", ID: orgstructure.ShortID(g.ID), Sender: c.Person.UserID}, to...); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Priority withdrawn.", Redirect: goalsPage}, c.Audit("regional_goal.withdrawn", "RegionalGoal", g.ID, map[string]any{"reason": reason})
}

// Progress a holder reports on a goal nothing else counts.

func reportForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	var title, unit string
	found, err := c.One(`SELECT g.title, g.unit FROM org_structure.goal_share s JOIN org_structure.goal g ON g.id = s.goal_id AND g.status = 'active' WHERE s.id::text = $1 AND s.status = 'active' AND s.user_id = $2 AND g.measure = 'manual'`,
		[]any{c.Args[0], c.Person.UserID}, &title, &unit)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, desk.Refuse("This target is not yours to report on.")
	}
	return desk.Form("Report progress", title, "Send for acceptance", quantity("amount", "Achieved ("+unit+")", "", true, "Only what is new since your last report."), desk.Day("achieved_on", "Achieved on", c.Today().Format(time.DateOnly), true, ""),
		desk.Area("evidence", "Evidence", "", true, 2000, "What shows it: a document, a link, who confirmed it")), nil
}

func saveReport(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	var goalID, title, unit, fy, regionID, position string
	found, err := c.One(`SELECT g.id::text, g.title, g.unit, g.fy, g.region_id::text, s.position_key FROM org_structure.goal_share s JOIN org_structure.goal g ON g.id = s.goal_id AND g.status = 'active'
 WHERE s.id::text = $1 AND s.status = 'active' AND s.user_id = $2 AND g.measure = 'manual' FOR UPDATE OF s`, []any{c.Args[0], c.Person.UserID}, &goalID, &title, &unit, &fy, &regionID, &position)
	if err != nil {
		return none, err
	}
	a, err := access(c)
	if err != nil {
		return none, err
	}
	if at, ok := a.Position(regionID); !found || !ok || at.Position.Key != position {
		return none, desk.Refuse("This target is not yours to report on.")
	}
	n, err := number(c, "amount", "Give what was achieved as a number.")
	if err != nil {
		return none, err
	}
	if n <= 0 {
		return none, desk.Refuse("Give an amount above zero.")
	}
	on, err := day(c, "achieved_on", "Set the day it was achieved.")
	if err != nil {
		return none, err
	}
	if on.After(c.Today()) || on.After(yearEnd(fy)) || !on.After(yearEnd(fy).AddDate(-1, 0, 0)) {
		return none, desk.Refuse("Set a day in FY%s that has come.", fy)
	}
	evidence, err := must(c, "evidence", "Say what shows it.", 2000)
	if err != nil {
		return none, err
	}
	if _, err := c.Exec(`INSERT INTO org_structure.goal_progress (share_id, achieved_on, amount, evidence, by_user_id, at) VALUES ($1::uuid, $2, $3, $4, $5, $6)`, c.Args[0], on, n, evidence, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	if v, ok := a.Structure.VicePresident(regionID); ok {
		c.Tells(desk.Notice{Event: "regional_goal.progress", Category: "performance", Priority: "normal", Title: "Progress to accept on a regional priority", Body: title + ": " + amount(n) + " " + unit, Kind: "regional_goal", ID: orgstructure.ShortID(goalID), Sender: c.Person.UserID}, v.UserID)
	}
	return desk.Answer{Message: "Sent. It counts once the Regional Vice President accepts it."}, c.Audit("regional_goal.progress_reported", "RegionalGoal", goalID, map[string]any{"share_id": c.Args[0], "amount": amount(n), "achieved_on": on.Format(time.DateOnly)})
}

type progress struct {
	Goal, Region, Title, Unit, By, Evidence string
	Amount                                  float64
	On                                      time.Time
}

func waiting(c *desk.Call, lock bool) (progress, error) {
	var p progress
	sql := `SELECT g.id::text, g.region_id::text, g.title, g.unit, p.by_user_id, p.evidence, p.amount::float8, p.achieved_on FROM org_structure.goal_progress p JOIN org_structure.goal_share s ON s.id = p.share_id
 JOIN org_structure.goal g ON g.id = s.goal_id WHERE p.id::text = $1 AND p.status = 'submitted'`
	if lock {
		sql += ` FOR UPDATE OF p`
	}
	found, err := c.One(sql, []any{c.Args[0]}, &p.Goal, &p.Region, &p.Title, &p.Unit, &p.By, &p.Evidence, &p.Amount, &p.On)
	if err != nil {
		return p, err
	}
	a, err := access(c)
	if err != nil {
		return p, err
	}
	if !found || !a.Leads(p.Region) || p.By == c.Person.UserID {
		return p, desk.Refuse("This report is not waiting for you.")
	}
	return p, nil
}

func reviewForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	p, err := waiting(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Review progress", p.Title, "Save answer", desk.Facts("Achieved", amount(p.Amount)+" "+p.Unit, "On", dayWords(p.On), "Evidence", p.Evidence),
		desk.Select("answer", "Answer", "accepted", true, desk.Choices{{"accepted", "Accept: it counts"}, {"returned", "Return: it does not count"}}.Options("")), desk.Area("note", "Comment", "", false, 1000, "Needed when you return it")), nil
}

func saveReview(c *desk.Call) (desk.Answer, error) {
	p, err := waiting(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	answer, note := c.Values.Text("answer"), cut(c.Values.Text("note"), 1000)
	if !desk.Among(answer, "accepted", "returned") {
		return desk.Answer{}, desk.Refuse("Choose an answer.")
	}
	if answer == "returned" && note == "" {
		return desk.Answer{}, desk.Refuse("Say what is missing.")
	}
	if _, err := c.Exec(`UPDATE org_structure.goal_progress SET status = $2, reviewed_by = $3, reviewed_at = $4, review_note = $5 WHERE id::text = $1`, c.Args[0], answer, c.Person.UserID, c.Now, note); err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: "regional_goal.progress_" + answer, Category: "performance", Priority: "normal", Title: "Your progress was " + answer, Body: strings.TrimSpace(p.Title + ": " + amount(p.Amount) + " " + p.Unit + ". " + note), Kind: "regional_goal", ID: orgstructure.ShortID(p.Goal), Sender: c.Person.UserID}, p.By)
	return desk.Answer{Message: "Answer saved."}, c.Audit("regional_goal.progress_"+answer, "RegionalGoal", p.Goal, map[string]any{"progress_id": c.Args[0], "amount": amount(p.Amount), "note": note})
}
