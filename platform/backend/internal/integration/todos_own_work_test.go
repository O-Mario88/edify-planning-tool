//go:build integration

package integration

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/identity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

// queueOf is a person's To-Do queue as the gateway reads it with the old
// application switched off. A list that fails is only left out of the queue
// and logged, so a table the gateway may not read would go unseen: here it
// fails the test.
func queueOf(t *testing.T, email string) []todos.Row {
	t.Helper()
	ctx := pagegate.WithDjangoAbsent(context.Background(), true)
	account, err := identity.NewStore(gateway).LoadAccount(ctx, borrowAccount(t, email))
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(before)
	q, served, err := todos.NewService(gateway, time.Now).HomeQueue(ctx, auth.Principal{Account: account})
	if err != nil || !served {
		t.Fatalf("%s's queue: served %v, %v", email, served, err)
	}
	if strings.Contains(log.String(), "a builder failed") {
		t.Errorf("%s's queue is short of a list: %s", email, log.String())
	}
	return q.Rows
}

// weekOfItsOwn starts a made-up weekly request today, or tomorrow on a Monday:
// real requests start on Mondays and a person has one for each start.
func weekOfItsOwn(now time.Time) time.Time {
	if now.Weekday() == time.Monday {
		return now.AddDate(0, 0, 1)
	}
	return now
}

func holds(rows []todos.Row, text string) (n int) {
	for _, r := range rows {
		if strings.Contains(r.Title+" "+r.Description+" "+r.Linked, text) {
			n++
		}
	}
	return n
}

// Every role's queue reads with the gateway's own rights, and each piece of
// work stands once in the queue of the person who must do it and in nobody
// else's.
func TestTodosAreTheReadersOwnWork(t *testing.T) {
	ctx := context.Background()
	id := func(sql, email string) (v string) {
		t.Helper()
		if err := admin.QueryRow(ctx, sql, email).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	user := func(email string) string { return id(`SELECT id FROM "user" WHERE email = $1`, email) }
	staff := func(email string) string {
		return id(`SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = $1`, email)
	}
	now := time.Now()
	fy := operationalYear(now)
	officer, lead := "cceo@edify.org", "pl1@edify.org"
	stage(t, "team_action", map[string]any{"condition_key": "own-work", "issue_type": "no_visit", "sender_id": user(lead), "recipient_id": user(officer),
		"requested_action": "Ownwork visit asked", "workflow_route": "/schools", "state": "open", "severity": "high", "priority": "high", "fy": fy})
	week := weekOfItsOwn(now)
	stage(t, "weekly_fund_request", map[string]any{"fy": fy, "week_start_date": week, "week_end_date": week.AddDate(0, 0, 6), "responsible_user": user(officer),
		"total_amount": 123457, "status": "submitted_to_pl"})
	debrief := stage(t, "daily_debrief", map[string]any{"fy": fy, "date": now, "submitted_by_user_id": user(officer), "submitted_by_role": "CCEO",
		"staff_id": staff(officer), "status": "clarification_requested", "title": "Ownwork debrief"})
	stage(t, "daily_debrief_action", map[string]any{"debrief_id": debrief, "action": "Ownwork action to do", "owner_user_id": user(lead), "status": "open"})
	stage(t, "leave", map[string]any{"staff_id": staff(officer), "type": "annual", "start_date": now.AddDate(0, 0, 20).Format(time.DateOnly),
		"end_date": now.AddDate(0, 0, 22).Format(time.DateOnly), "days": 3, "status": "pending"})

	queues := map[string][]todos.Row{}
	for _, who := range []string{officer, "cceo1@edify.org", lead, "pl2@edify.org", "cd@edify.org", "ia@edify.org", "hr@edify.org", "accountant@edify.org",
		"coordinator@edify.org", "business-transformation@edify.org", "rvp@edify.org", "admin@edify.org"} {
		queues[who] = queueOf(t, who)
		seen := map[string]bool{}
		for _, r := range queues[who] {
			if seen[r.ID] {
				t.Errorf("%s is asked twice for %s (%s)", who, r.ID, r.Title)
			}
			seen[r.ID] = true
		}
	}
	for _, want := range []struct{ text, who, other string }{
		{"Ownwork visit asked", officer, "cceo1@edify.org"},
		{"Respond to Debrief Clarification", officer, "cceo1@edify.org"},
		{"Ownwork action to do", lead, "pl2@edify.org"},
		{"Approve Fund Request", lead, "pl2@edify.org"},
	} {
		if n := holds(queues[want.who], want.text); n != 1 {
			t.Errorf("%s: %q stands %d times in the queue: %+v", want.who, want.text, n, queues[want.who])
		}
		if holds(queues[want.other], want.text) != 0 {
			t.Errorf("%s is shown another person's work: %q", want.other, want.text)
		}
	}
}

// Once a year's targets are approved, the Country Director's oversight rows
// are read from them and still stand in the queue.
func TestTheDirectorsOversightOutlastsApprovedTargets(t *testing.T) {
	ctx := context.Background()
	oversight := func() (n int) {
		for _, r := range queueOf(t, "cd@edify.org") {
			if strings.HasPrefix(r.ID, "cd-") {
				n++
			}
		}
		return n
	}
	before := oversight()
	if before == 0 {
		t.Fatal("the Country Director has no oversight row to keep")
	}
	var milestone, status, team string
	if err := admin.QueryRow(ctx, `SELECT m.id, m.definition_status, (SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = 'pl1@edify.org')
FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id WHERE p.fy = $1 AND NOT m.active ORDER BY m.id LIMIT 1`,
		operationalYear(time.Now())).Scan(&milestone, &status, &team); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `UPDATE hr_priority_milestone SET active = false, definition_status = $2 WHERE id = $1`, milestone, status)
	})
	if _, err := admin.Exec(ctx, `UPDATE hr_priority_milestone SET active = true, definition_status = 'approved' WHERE id = $1`, milestone); err != nil {
		t.Fatal(err)
	}
	stage(t, "hr_milestone_allocation", map[string]any{"milestone_id": milestone, "allocated_to_type": "team", "team_id": team, "allocated_target": 40,
		"weight": 100, "status": "approved", "effective_date": time.Now()})
	if after := oversight(); after < before {
		t.Errorf("%d of %d oversight rows left once a target is approved", after, before)
	}
}
