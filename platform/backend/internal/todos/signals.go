package todos

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Signals are what a Programme Lead's dashboard says needs following up in
// their officers' portfolios this year.
type Signals struct {
	// WithoutSSA is how many of the officers' schools have no verified SSA.
	WithoutSSA int
	// Weak are the clusters below 5.0 on their latest verified SSA.
	Weak []WeakCluster
	// Behind are the officers at high or critical risk, the worst first.
	Behind []OfficerBehind
}

// WeakCluster is a cluster and its average SSA score.
type WeakCluster struct {
	ID, Name string
	Average  float64
}

// OfficerBehind is an officer behind their target and how badly.
type OfficerBehind struct{ StaffID, Name, Risk string }

// SignalReader reads a lead's signals.
type SignalReader func(context.Context, schooldirectory.Querier, auth.Principal, time.Time) (Signals, error)

// leadSignals is set by the dashboard, which computes the figures its own
// pages show and imports this package.
var leadSignals SignalReader

// ReadSignalsWith sets who reads a lead's signals. Call it from an init.
func ReadSignalsWith(read SignalReader) { leadSignals = read }

// signalsShown is how many clusters, and how many officers, are listed.
const signalsShown = 3

// plAnalyticsTodos is _pl_analytics_todos: following up the officers'
// schools, clusters and delivery. These ask for supervision, not planning:
// a lead does not schedule work in an officer's portfolio.
func plAnalyticsTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != leadRole {
		return nil, nil
	}
	if leadSignals == nil {
		return nil, errors.New("todos: nobody reads the lead's signals")
	}
	found, err := leadSignals(ctx, s.db, r.p, r.now)
	if err != nil {
		return nil, err
	}
	const rollout = "/programme-rollout?view=ssa"
	row := func(id, title, description, priority, label, url, shape string) todo {
		return todo{ID: id, Title: title, Description: description, Described: true, Category: "Programme implementation",
			Priority: priority, StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "info",
			DueLabel: "—", DueTone: "neutral", Linked: "My Profile", ActionLabel: label, ActionURL: url, Shape: shape,
			Actionable: true, Due: &r.today}
	}
	var out []todo
	if n := found.WithoutSSA; n > 0 {
		have := "have"
		if n == 1 {
			have = "has"
		}
		out = append(out, row("pl-analytics-ssa", "Follow up SSA collection with CCEOs",
			fmt.Sprintf("%s in your officers' portfolios %s no verified SSA this year.", plural(n, "school"), have), "high", "Review", rollout, rollout))
	}
	for _, c := range found.Weak[:min(len(found.Weak), signalsShown)] {
		out = append(out, row("pl-analytics-cluster-"+c.ID, "Follow up support for "+c.Name,
			fmt.Sprintf("%s averages %.1f/10 on its latest verified SSA, below 5.0. Agree the cluster's support plan with the officer who holds it.", c.Name, c.Average),
			"high", "Review", rollout, rollout))
	}
	for _, o := range found.Behind[:min(len(found.Behind), signalsShown)] {
		out = append(out, row("pl-analytics-cceo-"+o.StaffID, "Follow up "+o.Name+"'s delivery",
			fmt.Sprintf("%s is behind target (%s risk).", o.Name, o.Risk), "medium", "Open plan",
			"/team-planning-oversight/?owner="+o.StaffID, "/team-planning-oversight/?owner={id}"))
	}
	return out, nil
}
