package perfconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
)

// The conversation as Go draws it once the existing application is gone:
// every state of it, with each person's column opened from a button.

type frozen struct {
	taken  time.Time
	signed bool
	data   struct {
		Priorities []struct {
			Sequence int  `json:"sequence"`
			Actual   *int `json:"actual"`
			Pct      *int `json:"pct"`
		} `json:"priorities"`
		Distributed []struct {
			Milestone string   `json:"milestone"`
			Target    float64  `json:"target"`
			Actual    float64  `json:"actual"`
			Pct       *float64 `json:"pct"`
			Unit      string   `json:"unit"`
		} `json:"distributedPriorities"`
		Pct   *float64 `json:"distributedAchievement"`
		Scope string   `json:"accountabilityScope"`
	}
}

func words(t string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: t}}
}

func heading(t string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Heading{Heading: t}}
}

func opens(list ...*screensv1.PageLink) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: list}}}
}

func drawer(text, path string) *screensv1.PageLink {
	return &screensv1.PageLink{Text: text, Href: path, Drawer: true}
}

func card(title string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Items: items}}}
}

func (s *Service) snapshot(ctx context.Context, reviewID, window string) (*frozen, error) {
	var f frozen
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT taken_at, signed_off_at IS NOT NULL, data FROM hr_performance_snapshot WHERE review_id = $1 AND "window" = $2`, reviewID, window).Scan(&f.taken, &f.signed, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("perfconversation: reading the snapshot: %w", err)
	}
	if err := json.Unmarshal(raw, &f.data); err != nil {
		return nil, fmt.Errorf("perfconversation: reading the snapshot: %w", err)
	}
	return &f, nil
}

func (f *frozen) contract() allocations.Contract {
	c := allocations.Contract{Pct: f.data.Pct, Scope: f.data.Scope}
	for _, r := range f.data.Distributed {
		c.Rows = append(c.Rows, allocations.Row{Title: r.Milestone, Unit: r.Unit, Pct: r.Pct, Target: new(big.Rat).SetFloat64(r.Target), Actual: new(big.Rat).SetFloat64(r.Actual)})
	}
	return c
}

// alone is every block of the page.
func (s *Service) alone(ctx context.Context, c conversation, window string, open bool, priorities []priority, now time.Time) ([]*screensv1.PageBlock, error) {
	out := []*screensv1.PageBlock{}
	if c.caps["employee"] {
		plan, err := s.ownPlan(ctx, c.target.id)
		if err != nil {
			return nil, err
		}
		if plan != nil {
			out = append(out, plan)
		}
	}
	if c.reviewID == "" {
		return feedOf(out, notice("No performance agreement exists for this person yet.", "HR opens the cycle and the draft agreement is generated first.")), nil
	}
	step := conversationPath(c.reviewID)
	if c.caps["employee"] && len(priorities) > 0 && slices.Contains([]string{"priorities_draft", "not_started", "priorities_manager_review"}, c.stage) {
		mine := card("Your FY"+c.fy+" priorities", words("Read them, then send them to your manager to agree."))
		if c.stage == "priorities_manager_review" {
			mine = card("Your FY"+c.fy+" priorities are with your manager", words("You are told when they are agreed."))
		}
		for _, pr := range priorities {
			mine.GetPanel().Items = append(mine.GetPanel().Items, words(fmt.Sprintf("%d. %s (weight %d%%)", pr.sequence, pr.outcome, pr.weight)))
		}
		if c.stage != "priorities_manager_review" {
			mine.GetPanel().Items = append(mine.GetPanel().Items, opens(drawer("Send to my manager", step+"/send-priorities")))
		}
		out = append(out, mine)
	}
	if c.caps["manager"] && c.stage == "priorities_manager_review" {
		waiting := card(c.target.name+" submitted their priorities for your agreement",
			words("Agreeing locks them as the FY"+c.fy+" agreement the year's conversations are held against."))
		for _, pr := range priorities {
			waiting.GetPanel().Items = append(waiting.GetPanel().Items, words(fmt.Sprintf("%d. %s (weight %d%%)", pr.sequence, pr.outcome, pr.weight)))
		}
		if len(priorities) == 0 {
			waiting.GetPanel().Items = append(waiting.GetPanel().Items, words("No priorities are recorded on this agreement."))
		}
		waiting.GetPanel().Items = append(waiting.GetPanel().Items, opens(drawer("Agree these priorities", step+"/agree-priorities")))
		out = append(out, waiting)
	}
	if c.caps["employee"] && c.stage == "final_rating_confirmed" {
		var rating *string
		if err := s.db.QueryRow(ctx, `SELECT rating FROM hr_performance_review WHERE id = $1`, c.reviewID).Scan(&rating); err != nil {
			return nil, fmt.Errorf("perfconversation: reading the final rating: %w", err)
		}
		out = append(out, card("Your final rating is confirmed", words(ratingName(deref(rating))), opens(drawer("Acknowledge", step+"/acknowledge"))))
	}
	if !open {
		return feedOf(out, notice("The performance form is locked.", "A conversation can only be completed inside an HR-activated window.")), nil
	}
	snap, err := s.snapshot(ctx, c.reviewID, window)
	if err != nil {
		return nil, err
	}
	who, err := SubjectOf(ctx, s.db, c.reviewID)
	if err != nil {
		return nil, err
	}
	signed := snap != nil && snap.signed
	var contract allocations.Contract
	if snap != nil {
		out = append(out, card("", words("Numbers frozen from the snapshot taken "+snap.taken.In(zone).Format("2 Jan 2006")+". The conversation is held against these figures, not live data.")))
		if signed {
			out[len(out)-1].GetPanel().Items = append(out[len(out)-1].GetPanel().Items, words("This conversation is signed off and locked."))
		}
		contract = snap.contract()
	} else if contract, err = who.contract(ctx, s.db, now); err != nil {
		return nil, err
	}
	out = append(out, allocations.SummaryBlocks(contract)...)
	if len(priorities) > 0 {
		gauge, err := NewGauge(ctx, s.db, who)
		if err != nil {
			return nil, err
		}
		for _, pr := range priorities {
			block, err := aloneCard(ctx, gauge, pr, snap, c.caps, signed)
			if err != nil {
				return nil, err
			}
			out = append(out, block)
		}
	}
	values, err := s.commitments(ctx, c.reviewID)
	if err != nil {
		return nil, err
	}
	if len(values) > 0 {
		out = append(out, aloneValues(values, c.caps, signed))
	}
	if signed || snap == nil {
		return out, nil
	}
	ready := true
	if c.caps["manager"] && !c.caps["employee"] {
		if ready, err = Reflected(ctx, s.db, c.reviewID, &snap.taken); err != nil {
			return nil, err
		}
	}
	if !ready {
		return append(out, card("Sign off this conversation", words("Sign-off opens once "+c.target.name+" saves their reflection for this conversation."))), nil
	}
	return append(out, card("Sign off this conversation", words("Locks the snapshot permanently. Only HR can reopen it, with a reason."), opens(drawer("Sign off & lock", step+"/sign-off")))), nil
}

// ownPlan is the reader's own improvement plan while it runs: what was
// agreed, the support, and the reviews. The page of plans is Human
// Resources' and the managers', so the employee reads theirs here.
func (s *Service) ownPlan(ctx context.Context, staff string) (*screensv1.PageBlock, error) {
	var id, agreed, support string
	var end time.Time
	err := s.db.QueryRow(ctx, `SELECT id, action_plan, COALESCE(support_offered, ''), end_date FROM hr_pip_plan
WHERE staff_id = $1 AND plan_type = 'formal' AND status IN ('active', 'progress_review', 'extended') ORDER BY start_date DESC, id LIMIT 1`, staff).Scan(&id, &agreed, &support, &end)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("perfconversation: reading the improvement plan: %w", err)
	}
	items := []*screensv1.PagePanelItem{heading("What was agreed"), words(agreed)}
	if support != "" {
		items = append(items, heading("Support"), words(support))
	}
	rows, err := s.db.Query(ctx, `SELECT description, due_date, is_complete FROM hr_recovery_milestone WHERE plan_id = $1 ORDER BY due_date, created_at`, id)
	if err != nil {
		return nil, fmt.Errorf("perfconversation: reading the plan's reviews: %w", err)
	}
	facts := &screensv1.PageFacts{}
	var name string
	var due *time.Time
	var done bool
	if _, err := pgx.ForEachRow(rows, []any{&name, &due, &done}, func() error {
		when := "No date"
		if due != nil {
			when = due.Format("2 Jan 2006")
		}
		if done {
			when += ", held"
		}
		facts.Facts = append(facts.Facts, &screensv1.PageFact{Label: name, Value: when})
		return nil
	}); err != nil {
		return nil, fmt.Errorf("perfconversation: reading the plan's reviews: %w", err)
	}
	if len(facts.Facts) > 0 {
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: facts}})
	}
	return card("Your improvement plan", append(items, words("Confidential to you, your managers and Human Resources."))...), nil
}

func conversationPath(id string) string { return Path + "/" + id }

func ratingName(value string) string {
	for _, r := range rules.Ratings {
		if r[0] == value {
			return r[1]
		}
	}
	return value
}

// written adds a column's words and rating under the name of whoever wrote it.
func written(items []*screensv1.PagePanelItem, who string, said, rating *string) []*screensv1.PagePanelItem {
	items = append(items, heading(who), words(orDash(said)))
	if deref(rating) != "" {
		items = append(items, words("Rating: "+ratingName(*rating)))
	}
	return items
}

func aloneCard(ctx context.Context, g *Gauge, pr priority, snap *frozen, caps map[string]bool, signed bool) (*screensv1.PageBlock, error) {
	about := "weight " + strconv.Itoa(pr.weight) + "%"
	if deref(pr.alignment) != "" {
		about = *pr.alignment + " · " + about
	}
	items := []*screensv1.PagePanelItem{words(about)}
	if pr.mandatory {
		items = append(items, words("Organisation priority. Milestones and phasing are yours to agree; whether it applies is not."))
	}
	measure := Measure{Key: pr.metricKey, Target: pr.target}
	var shown Progress
	state := "live"
	if snap != nil {
		for _, x := range snap.data.Priorities {
			if x.Sequence == pr.sequence {
				shown, state = Progress{x.Actual, x.Pct}, "frozen"
			}
		}
	}
	if state == "live" {
		var err error
		if shown, err = g.Live(ctx, measure); err != nil {
			return nil, err
		}
	}
	if shown.Actual != nil {
		figure := strconv.Itoa(*shown.Actual)
		if pr.target != nil && *pr.target != 0 {
			figure += " / " + strconv.Itoa(*pr.target)
		}
		if shown.Pct != nil {
			figure += " · " + strconv.Itoa(*shown.Pct) + "%"
		}
		items = append(items, words(figure+" · "+state))
	} else {
		items = append(items, words("Qualitative"))
	}
	steps, err := g.Milestones(ctx, measure)
	if err != nil {
		return nil, err
	}
	if len(steps) > 0 {
		facts := []*screensv1.PageFact{}
		for _, m := range steps {
			v := "—"
			if m.Value != nil {
				v = strconv.Itoa(*m.Value)
				if m.Kind == "calc" {
					v += "%"
				}
			}
			facts = append(facts, &screensv1.PageFact{Label: m.Label, Value: v})
		}
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: facts}}})
	}
	items = written(items, "Employee", pr.reflection, pr.employeeRating)
	items = written(items, "Manager", pr.assessment, pr.managerRating)
	if deref(pr.action) != "" {
		items = append(items, words("Agreed: "+*pr.action))
	}
	if deref(pr.functionalRating) != "" {
		items = append(items, heading("Functional Manager"), words("Rating: "+ratingName(*pr.functionalRating)))
	}
	items = columns(items, Path+"/priority/"+pr.id, caps, signed, "Write my reflection", "Write manager review", "Functional rating")
	return card(strconv.Itoa(pr.sequence)+". "+pr.outcome, items...), nil
}

// columns offers the reader the columns they write.
func columns(items []*screensv1.PagePanelItem, path string, caps map[string]bool, signed bool, employee, manager, functional string) []*screensv1.PagePanelItem {
	list := []*screensv1.PageLink{}
	for _, x := range [][2]string{{"employee", employee}, {"manager", manager}, {"functional", functional}} {
		if caps[x[0]] && !signed && x[1] != "" {
			list = append(list, drawer(x[1], path+"/"+x[0]))
		}
	}
	if len(list) == 0 {
		return items
	}
	return append(items, opens(list...))
}

func aloneValues(values []commitment, caps map[string]bool, signed bool) *screensv1.PageBlock {
	items := []*screensv1.PagePanelItem{words("Manual and reflective. Never rated from activity counts.")}
	for _, v := range values {
		items = append(items, heading(v.name))
		said := []string{}
		for _, x := range []struct {
			who  string
			text *string
		}{{"Commitment", v.behaviour}, {"Reflection", v.reflection}, {"Manager", v.evidence}} {
			if deref(x.text) != "" {
				said = append(said, x.who+": "+*x.text)
			}
		}
		if len(said) == 0 {
			said = append(said, "Nothing written yet.")
		}
		for _, line := range said {
			items = append(items, words(strings.TrimSpace(line)))
		}
		items = columns(items, Path+"/value/"+v.id, caps, signed, "Write my commitment", "Write observation", "")
	}
	return card("Edify Values & Spiritual Formation", items...)
}
