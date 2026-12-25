package moneydesk

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closurepages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const closureQueue = "/activities/closure"

// reasons a reopened activity is put down to; the first four mean the work
// itself does not stand.
var categories = desk.Choices{{"wrong_evidence", "Wrong Evidence File"}, {"wrong_salesforce_id", "Wrong Salesforce ID"},
	{"wrong_school", "Wrong School Assignment"}, {"duplicate_discovered", "Duplicate Discovered"}, {"audit_correction", "Audit Correction"},
	{"other", "Other Reason"}}

var invalidating = []string{"wrong_evidence", "wrong_salesforce_id", "wrong_school", "duplicate_discovered"}

func inScope(c *desk.Call, id string) error {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return err
	}
	in, err := closurepages.InReach(c, c.Pool, scope, c.Person, id)
	if err == nil && !in {
		err = missing("Activity")
	}
	return err
}

// close is close_activity_action.
func (s *Service) close(c *desk.Call) (desk.Answer, error) {
	id := c.Args[0]
	if err := inScope(c, id); err != nil {
		return desk.Answer{}, err
	}
	if err := hold(c, "activity", id); err != nil {
		return desk.Answer{}, err
	}
	ready, err := eligible(c, id)
	if err != nil {
		return desk.Answer{}, err
	}
	if ready {
		if _, err := c.Exec(`SELECT gateway_money_desk.publish($1, $2)`, id, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if _, err := eligible(c, id); err != nil {
			return desk.Answer{}, err
		}
	}
	var status, owner string
	var locked bool
	if _, err := c.One(`SELECT a.status, COALESCE(a.responsible_staff_id, ''), EXISTS (SELECT 1 FROM activity_closure x WHERE x.activity_id = a.id)
  FROM activity a WHERE a.id = $1`, []any{id}, &status, &owner, &locked); err != nil {
		return desk.Answer{}, err
	}
	// Reaching Planning to ask for a visit is not authority to close one.
	if c.Is(accountant, "ImpactAssessment") && !desk.Among(owner, c.Person.UserID, c.Person.StaffProfileID) {
		return desk.Answer{}, desk.Refuse("Closure failed: Your role cannot close an activity.")
	}
	if !ready {
		return desk.Answer{}, desk.Refuse("Closure failed: Activity does not meet final closure checklist requirements.")
	}
	if status != "closed" || !locked {
		if err := closeActivity(c, id); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: "Activity #" + cut(id, 8) + " closed, locked, and moved to Completed Activities.", Redirect: closureQueue}, nil
}

// closeActivity is ActivityClosureService.close once the checks have passed.
func closeActivity(c *desk.Call, id string) error {
	var budget, paid, spent int64
	if _, err := c.One(`SELECT budget, disbursed, spent FROM gateway_money_desk.close_activity($1, $2, $3)`,
		[]any{id, c.Person.UserID, c.Now}, &budget, &paid, &spent); err != nil {
		return err
	}
	var school *string
	var owner string
	if _, err := c.One(`SELECT school_id, COALESCE(responsible_staff_id, '') FROM activity WHERE id = $1`, []any{id}, &school, &owner); err != nil {
		return err
	}
	if err := plreview.RaiseSaved(c, c.Tx(), id, c.Now); err != nil {
		return err
	}
	if err := c.AuditRow(desk.Row{Action: "activity.closed", Kind: "Activity", ID: id, Role: "System",
		Payload: map[string]any{"school_id": school, "final_budget": budget, "disbursed": paid, "actual_spend": spent}}); err != nil {
		return err
	}
	if owner == "" {
		return nil
	}
	return c.Trigger(desk.Notice{Event: "activity_closed", Category: "my_plan", Priority: "normal", Title: "Activity Closed",
		Body: "Activity #" + cut(id, 8) + " is now closed and archived under Completed Activities.", Kind: "Activity", ID: id}, owner)
}

func (s *Service) reopenDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if err := inScope(c, c.Args[0]); err != nil {
		return nil, err
	}
	return desk.Form("Reopen Activity", "", "Reopen Activity",
		desk.Line("The closed record is unlocked and goes back to the people responsible for it."),
		desk.Select("category", "Correction category", "wrong_evidence", true, categories.Options("")),
		desk.Area("reason", "Reason for reopening", "", true, 0, "What has to be corrected…")), nil
}

// reopen is ActivityReopenService.reopen.
func (s *Service) reopen(c *desk.Call) (desk.Answer, error) {
	id, reason, category := c.Args[0], c.Values.Text("reason"), c.Values.Text("category")
	if category == "" {
		category = "other"
	}
	if err := inScope(c, id); err != nil {
		return desk.Answer{}, err
	}
	if reason == "" {
		return desk.Answer{}, desk.Refuse("Say why the activity is reopened.")
	}
	if err := hold(c, "activity", id); err != nil {
		return desk.Answer{}, err
	}
	var status string
	var twice bool
	if _, err := c.One(`SELECT a.status, EXISTS (SELECT 1 FROM activity_closure x JOIN activity_reopen_request r ON r.activity_id = x.activity_id
   AND r.created_at >= x.closed_at WHERE x.activity_id = a.id) FROM activity a WHERE a.id = $1`, []any{id}, &status, &twice); err != nil {
		return desk.Answer{}, err
	}
	if !desk.Among(status, "closed", "accountant_confirmed", "ia_verified") {
		return desk.Answer{}, desk.Refuse("%s", "Reopen failed: Only closed or verified activities can be reopened; this one is '" + status +
			"'. Nothing has been closed to reopen.")
	}
	if twice {
		return desk.Answer{}, desk.Refuse("Reopen failed: This activity has already been reopened since it was last closed.")
	}
	invalid := desk.Among(category, invalidating...)
	if _, err := c.Exec(`SELECT gateway_money_desk.reopen_activity($1, $2, $3, $4, $5, $6)`, id, c.Person.UserID, reason, category, invalid, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := plreview.RaiseSaved(c, c.Tx(), id, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if invalid {
		pool, now := c.Pool, c.Now
		c.AfterCommit(func(ctx context.Context) {
			if err := giveBack(ctx, pool, id, now); err != nil {
				c.Logger().WarnContext(ctx, "the reopened work's milestone progress was not given back", "activity", id, "error", err.Error())
			}
		})
	}
	return desk.Answer{Message: "Activity #" + cut(id, 8) + " reopened and returned to responsible queues.", Redirect: closureQueue}, nil
}

// giveBack reverses the progress invalidated work had earned, after the
// reopening stands.
func giveBack(ctx context.Context, pool interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}, id string, now time.Time) error {
	return pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		return plreview.ReverseProgress(ctx, tx, id, "IA returned/invalidated", now)
	})
}

// drawClosure offers the close beside each activity that is ready for it.
func drawClosure(_ *desk.Call, page *screensv1.GetPageResponse) error {
	desk.Blocks(page, func(b *screensv1.PageBlock) {
		for _, seg := range b.GetSegments().GetSegments() {
			for _, inner := range seg.GetBlocks() {
				offerClose(inner)
			}
		}
		offerClose(b)
	})
	return nil
}

func offerClose(b *screensv1.PageBlock) {
	for _, item := range b.GetPanel().GetItems() {
		links := item.GetLinks()
		if len(links.GetLinks()) != 1 || links.Links[0].GetText() != "Open Workspace" {
			continue
		}
		path, ok := strings.CutSuffix(links.Links[0].GetHref(), "/closure/")
		if ok {
			links.Links = append(links.Links, &screensv1.PageLink{Text: "Close Activity", Href: path + "/closure/close", Drawer: true})
		}
	}
}

// drawCompleted offers the reopening beside each closed record, for those
// who reach Planning.
func drawCompleted(c *desk.Call, page *screensv1.GetPageResponse) error {
	if !c.Opens(closureGate) {
		return nil
	}
	desk.Tables(page, func(t *screensv1.PageTable) {
		for _, row := range t.GetRows() {
			for _, cell := range row.GetCells() {
				for _, a := range cell.GetActions() {
					if id, ok := strings.CutPrefix(a.GetHref(), closurepages.CompletedPath+"/"); ok {
						cell.Actions = append(cell.Actions, desk.Button("Reopen", "/activities/"+strings.TrimSuffix(id, "/")+"/reopen", false))
						break
					}
				}
			}
		}
	})
	return nil
}
