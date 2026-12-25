//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/scheduler"
)

// The Period Snapshots drawers are Go's: the country's locked periods, one
// of them with its figures, and an Admin's revision recorded beside it with
// its reason and audit, the original unchanged; nobody else may revise.
func TestPeriodSnapshotsOpenAndAreRevised(t *testing.T) {
	ctx := context.Background()
	clear := func() {
		if _, err := admin.Exec(ctx, `DELETE FROM execution_period_snapshot`); err != nil {
			t.Errorf("clearing the snapshots: %v", err)
		}
	}
	clear()
	t.Cleanup(clear)
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	open := func(bearer, path string) (*screensv1.GetDrawerResponse, error) {
		a, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: path}, bearer))
		if err != nil {
			return nil, err
		}
		return a.Msg, nil
	}
	director := token(t, userIDOf(t, "cd@edify.org"), "CountryDirector", time.Hour)
	boss := token(t, userIDOf(t, "admin@edify.org"), "Admin", time.Hour)
	const base = "/country-planning-oversight/execution/snapshots"
	none, err := open(director, base)
	if err != nil || none.GetDrawer().GetTitle() != "Period Snapshots" {
		t.Fatalf("no locked periods: %v %v", none, err)
	}
	if _, err := scheduler.LockExecutionSnapshotsFor(ctx, gateway, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Now()); err != nil {
		t.Fatalf("the close: %v", err)
	}
	tableIn := func(d *screensv1.PageDrawer) *screensv1.PageTable {
		for _, i := range d.GetItems() {
			if tbl := i.GetBlock().GetTable(); tbl != nil {
				return tbl
			}
		}
		return nil
	}
	all, err := open(director, base)
	if err != nil || len(tableIn(all.GetDrawer()).GetRows()) != 4 {
		t.Fatalf("the locked periods: %v %v, want the week, month, quarter and year", all, err)
	}
	months, err := open(director, base+"?type=month")
	if err != nil || len(tableIn(months.GetDrawer()).GetRows()) != 1 {
		t.Fatalf("the locked months: %v %v", months, err)
	}
	cells := tableIn(months.GetDrawer()).GetRows()[0].GetCells()
	at := cells[len(cells)-1].GetActions()[0].GetHref()
	one, err := open(director, at)
	if err != nil || one.GetDrawer().GetCanSubmit() || !strings.HasSuffix(one.GetDrawer().GetSubtitle(), "original snapshot") {
		t.Fatalf("the month for the Director: %v %v", one, err)
	}
	if _, err := open(director, base+"/nothing"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("an unknown period: %v", err)
	}
	officer := token(t, userIDOf(t, "cceo1@edify.org"), "CCEO", time.Hour)
	if a, err := open(officer, base); err != nil || a.GetRefusal() == "" {
		t.Fatalf("a CCEO: %v %v, want refused", a, err)
	}

	save := func(bearer, reason string) *screensv1.SaveDrawerResponse {
		t.Helper()
		a, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: at, Values: map[string]string{"reason": reason}}, bearer))
		if err != nil {
			t.Fatalf("saving a revision: %v", err)
		}
		return a.Msg
	}
	if a := save(director, "Because"); a.GetSaved() || a.GetError() == "" {
		t.Fatalf("a Director revised a locked period: %v", a)
	}
	if a := save(boss, "  "); a.GetSaved() || a.GetError() != "Say why the period's snapshot is being revised." {
		t.Fatalf("a revision without a reason: %v", a)
	}
	if a := save(boss, "A visit was corrected"); !a.GetSaved() || a.GetMessage() != "Recorded revision 1. The original stays beside it." {
		t.Fatalf("the revision: %v", a)
	}
	var kind, reason, revises, by string
	if err := admin.QueryRow(ctx, `SELECT r.kind, r.reason, o.id, r.taken_by_id FROM execution_period_snapshot r
		JOIN execution_period_snapshot o ON o.id = r.revises_id WHERE r.version = 2 AND o.version = 1 AND o.kind = 'original'`).
		Scan(&kind, &reason, &revises, &by); err != nil || kind != "revision" || reason != "A visit was corrected" ||
		!strings.HasSuffix(at, revises) || by != userIDOf(t, "admin@edify.org") {
		t.Fatalf("the revision's row: %q %q of %q by %q, %v", kind, reason, revises, by, err)
	}
	var audited int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'execution_snapshot.revised' AND payload->>'revises' = $1`,
		revises).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("%d audit rows, %v", audited, err)
	}
	again, err := open(boss, at)
	if err != nil || !again.GetDrawer().GetCanSubmit() {
		t.Fatalf("the month for the Admin: %v %v", again, err)
	}
}
