//go:build integration

package integration

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/analytics"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The figures of the countries go to the analytics worker without a name in
// them, and what comes back is acted on, set aside or passes (RPL-43 to
// RPL-45).
func TestWhatTheFiguresSuggestIsActedOnOrSetAside(t *testing.T) {
	r, _ := startProgram(t)
	const at = "/regional/program/advice"
	// The worker may be down or absent: the page opens and says so.
	r.shows("rpl", at, "Nothing is recommended")
	r.refuses("rpl", at+"/refresh", nil, "not switched on")
	r.refuses("cd", at+"/refresh", nil, "not open to you")

	r.exec(`DELETE FROM notification WHERE recipient_id = $1 AND target_route = '/regional/program/advice'`, r.ids["rpl"])
	client, err := analytics.Dial(analyticsWorker(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	program := programlead.NewService(gateway, time.Now, regional.NewService(gateway, time.Now))
	program.Engine = client
	pooled := &desk.Desk{Pool: gateway, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, Zone: mustNairobi(t)}
	for try := 0; ; try++ { // The worker takes a moment to listen.
		if err = programlead.Advise(r.ctx, pooled, program); err == nil {
			break
		}
		if try > 40 {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	count := func(where string) string {
		return r.text(`SELECT count(*)::text FROM program_lead.recommendation WHERE region_id = $1::uuid AND `+where, r.region)
	}
	all := count("true")
	if all == "0" {
		t.Fatal("the figures suggested nothing")
	}
	if n := count(`(problem = '' OR action = '' OR outcome = '' OR answers = '' OR about_name = '' OR jsonb_array_length(evidence) = 0)`); n != "0" {
		t.Errorf("%s recommendations lack a part", n)
	}
	if n := r.text(`SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND target_route = '/regional/program/advice'`, r.ids["rpl"]); n != "1" {
		t.Errorf("%s notices of what is new, want one", n)
	}
	first := r.text(`SELECT id::text FROM program_lead.recommendation WHERE region_id = $1::uuid AND about_kind = 'country' ORDER BY id LIMIT 1`, r.region)
	r.shows("rpl", at+"/"+first, "Expected outcome", "Period measured", "Who answers", "Uganda")
	r.shows("cd", at+"/"+first, "Expected outcome")
	r.hides("cceo", at+"/"+first)
	r.refuses("cd", at+"/"+first+"/set-aside", map[string]string{"note": "x"}, "not open to you")

	about := "/regional/program/follow-ups/new?about=country:" + r.uganda() + "&issue=data&origin=advice&origin_id=" + first
	r.saves("rpl", about, map[string]string{"ask": "clarify", "to": r.ids["cd"], "title": "Missing records", "gap": "Some records are missing.", "action": "Complete them.", "expected": "Complete", "urgency": "normal", "due_date": r.day(10)})
	if n := count(`id = '` + first + `' AND status = 'acted' AND settled_by IS NOT NULL`); n != "1" {
		t.Error("the recommendation acted on is still open")
	}
	r.shows("rpl", at+"/"+first, "Acted on", "Missing records")
	if second := r.text(`SELECT COALESCE((SELECT id::text FROM program_lead.recommendation WHERE region_id = $1::uuid AND status = 'open' ORDER BY id LIMIT 1), '')`, r.region); second != "" {
		r.saves("rpl", at+"/"+second+"/set-aside", map[string]string{"note": "Known, and planned for."})
	}
	// Asked again, what was acted on or set aside does not come back.
	r.exec(`UPDATE program_lead.recommendation SET seen_at = seen_at - interval '2 days' WHERE region_id = $1::uuid`, r.region)
	if err := programlead.Advise(r.ctx, pooled, program); err != nil {
		t.Fatal(err)
	}
	if n := count("true"); n != all {
		t.Errorf("%s recommendations after a second reading, want %s", n, all)
	}
}
