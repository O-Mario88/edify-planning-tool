//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// A saved route opens as it was saved: its order, its settings and what it
// left out. A visit cancelled since comes off it and is named; a school the
// person added themselves is not reported; and once the day has started a save
// is refused and changes nothing.
func TestASavedRouteReopensAsItWasSaved(t *testing.T) {
	ctx := context.Background()
	const day, prefix = "2031-03-04", "savedroute-"
	var userID string
	var schools, names []string
	if err := admin.QueryRow(ctx, `
SELECT u.id, array_agg(s.id ORDER BY s.id), array_agg(s.name ORDER BY s.id)
FROM (SELECT s.* FROM school s JOIN staff_profile sp ON sp.id = s.account_owner_id JOIN "user" u ON u.id = sp.user_id
      WHERE u.email = 'cceo@edify.org' AND s.deleted_at IS NULL AND s.closed_at IS NULL ORDER BY s.id LIMIT 5) s
JOIN staff_profile sp ON sp.id = s.account_owner_id JOIN "user" u ON u.id = sp.user_id GROUP BY u.id`).Scan(&userID, &schools, &names); err != nil || len(schools) < 5 {
		t.Skip("the seeded officer holds fewer than five schools")
	}
	clean := func() {
		for _, sql := range []string{
			`DELETE FROM field_routes.route_calculation WHERE user_id = $1 AND day = '` + day + `'`,
			`DELETE FROM field_routes.route_stop WHERE route_id IN (SELECT route_id FROM field_routes.route_plan WHERE user_id = $1 AND day = '` + day + `')`,
			`DELETE FROM field_routes.route_plan WHERE user_id = $1 AND day = '` + day + `'`,
			`DELETE FROM field_routes.field_day WHERE user_id = $1 AND day = '` + day + `'`,
			`DELETE FROM activity WHERE responsible_staff_id = $1 AND id LIKE '` + prefix + `%'`,
		} {
			if _, err := admin.Exec(context.Background(), sql, userID); err != nil {
				t.Errorf("clearing: %v", err)
			}
		}
	}
	places := map[string][2]*float64{}
	for _, id := range schools {
		var lat, lng *float64
		if err := admin.QueryRow(ctx, `SELECT latitude, longitude FROM school WHERE id = $1`, id).Scan(&lat, &lng); err != nil {
			t.Fatal(err)
		}
		places[id] = [2]*float64{lat, lng}
	}
	clean()
	t.Cleanup(func() {
		clean()
		for id, at := range places {
			if _, err := admin.Exec(context.Background(), `UPDATE school SET latitude = $2, longitude = $3 WHERE id = $1`, id, at[0], at[1]); err != nil {
				t.Errorf("putting a school back: %v", err)
			}
		}
	})
	// Four planned visits, the fourth to a school with no GPS; the fifth
	// school is one the officer adds to the route themselves.
	for i, id := range schools {
		if _, err := admin.Exec(ctx, `UPDATE school SET latitude = $2, longitude = 32.70 WHERE id = $1`, id, []any{0.30, 0.40, 0.35, nil, 0.45}[i]); err != nil {
			t.Fatal(err)
		}
		if i == 4 {
			continue
		}
		if _, err := admin.Exec(ctx, `INSERT INTO activity SELECT (jsonb_populate_record(NULL::activity, to_jsonb(a) || jsonb_build_object(
  'id', $1::text, 'school_id', $2::text, 'responsible_staff_id', $3::text, 'status', 'scheduled', 'activity_type', 'school_visit',
  'scheduled_date', ($4::text || 'T08:00:00+03:00'), 'planned_date', $4::text, 'deleted_at', NULL, 'daily_visit_batch_id', NULL,
  'follow_up_of_activity_id', NULL, 'paired_school_visit_id', NULL))).* FROM (SELECT * FROM activity LIMIT 1) a`,
			prefix+string(rune('a'+i)), id, userID, day); err != nil {
			t.Fatalf("planning a visit: %v", err)
		}
	}
	borrowAccount(t, "cceo@edify.org")
	token := sessionOf(t, "cceo@edify.org", seededPassword).GetAccessToken()
	type answer struct {
		Reopened bool `json:"reopened"`
		Result   struct {
			Mode      string `json:"mode"`
			WorkStart string `json:"work_start"`
			WorkEnd   string `json:"work_end"`
			Start     *struct {
				Lat float64 `json:"lat"`
			} `json:"start"`
			Stops []struct {
				SchoolID     string `json:"school_id"`
				VisitMinutes int    `json:"visit_minutes"`
			} `json:"stops"`
			Excluded []struct {
				SchoolID   string `json:"school_id"`
				ReasonCode string `json:"reason_code"`
			} `json:"excluded"`
		} `json:"result"`
		Reasons []string `json:"reasons"`
		Review  bool     `json:"may_review_roads"`
	}
	call := func(method, path string, body any) (int, answer) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, method, baseURL+"/api/v1/smart-route/"+path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		var out answer
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	open := func() (answer, []string) {
		t.Helper()
		status, a := call(http.MethodGet, "day?date="+day, nil)
		if status != http.StatusOK {
			t.Fatalf("opening the day: %d", status)
		}
		ids := []string{}
		for _, st := range a.Result.Stops {
			ids = append(ids, st.SchoolID)
		}
		return a, ids
	}
	reasons := func() string {
		t.Helper()
		_, a := call(http.MethodPost, "validate", map[string]any{"date": day})
		return strings.Join(a.Reasons, " ")
	}

	// Before anything is saved the day is planned to 17:00 over the planned
	// schools alone, and an officer does not review road reports.
	first, ids := open()
	if slices.Sort(ids); first.Reopened || first.Review || first.Result.WorkEnd != "17:00" || !slices.Equal(ids, schools[:3]) {
		t.Errorf("an unsaved day opens to %s over %v (review %t), planned are %v", first.Result.WorkEnd, ids, first.Review, schools[:3])
	}
	// Moving a school keeps those left out listed; hours that end before they
	// start, and a visit of weeks, are refused.
	work := func(change map[string]any) (int, answer) {
		body := map[string]any{"date": day, "mode": "as_given", "school_ids": []string{schools[2], schools[0]},
			"left_out": []map[string]string{{"school_id": schools[1], "reason_code": "left_out"}, {"school_id": schools[3], "reason_code": "missing_gps"}, {"school_id": "not-a-school", "reason_code": "left_out"}}}
		for k, v := range change {
			body[k] = v
		}
		return call(http.MethodPost, "optimize", body)
	}
	status, after := work(nil)
	still := map[string]string{}
	for _, ex := range after.Result.Excluded {
		still[ex.SchoolID] = ex.ReasonCode
	}
	if status != http.StatusOK || len(still) != 2 || still[schools[1]] != "left_out" || still[schools[3]] != "missing_gps" {
		t.Errorf("after a move (%d) the schools left out are %v", status, still)
	}
	for _, bad := range []map[string]any{{"work_start": "17:00", "work_end": "08:00"}, {"visit_minutes": 100000}, {"work_end": "25:99"}} {
		if status, _ := work(bad); status != http.StatusBadRequest {
			t.Errorf("%v: %d", bad, status)
		}
	}

	// Saved in an order no mode would choose, with one school of their own.
	order := []string{schools[0], schools[4], schools[2], schools[1]}
	save := func(ids []string) int {
		stops := []map[string]any{}
		for _, id := range ids {
			visit := ""
			if i := slices.Index(schools, id); i < 4 {
				visit = prefix + string(rune('a'+i))
			}
			stops = append(stops, map[string]any{"school_id": id, "planned_activity_id": visit, "visit_minutes": 45})
		}
		status, _ := call(http.MethodPost, "save", map[string]any{"date": day, "optimization_mode": "as_given", "stops": stops,
			"start": map[string]any{"lat": 0.3136, "lng": 32.5811}, "start_label": "Office", "work_start": "07:30", "work_end": "18:00", "visit_length_minutes": 45})
		return status
	}
	switch status := save(order); status {
	case http.StatusOK:
	case http.StatusServiceUnavailable:
		t.Skip("saved routes are not set up on this gateway")
	default:
		t.Fatalf("saving: %d", status)
	}
	got, ids := open()
	if !got.Reopened || !slices.Equal(ids, order) {
		t.Errorf("reopened %v in order %v, saved %v", got.Reopened, ids, order)
	}
	if r := got.Result; r.WorkStart != "07:30" || r.WorkEnd != "18:00" || r.Start == nil || len(r.Stops) == 0 || r.Stops[0].VisitMinutes != 45 {
		t.Errorf("the settings did not come back: %+v", r)
	}
	if len(got.Result.Excluded) != 1 || got.Result.Excluded[0].SchoolID != schools[3] {
		t.Errorf("the school with no GPS is not listed: %+v", got.Result.Excluded)
	}
	if why := reasons(); why != "" {
		t.Errorf("nothing changed, yet: %s", why)
	}

	// A cancelled visit comes off, and is named.
	if _, err := admin.Exec(ctx, `UPDATE activity SET status = 'cancelled' WHERE id = $1`, prefix+"c"); err != nil {
		t.Fatal(err)
	}
	left := []string{schools[0], schools[4], schools[1]}
	if _, ids := open(); !slices.Equal(ids, left) {
		t.Errorf("after the cancellation: %v, want %v", ids, left)
	}
	if why := reasons(); !strings.HasPrefix(why, names[2]+" was cancelled") || strings.Contains(why, schools[2]) {
		t.Errorf("the notice: %q", why)
	}
	if save(left) != http.StatusOK || reasons() != "" {
		t.Error("saving again did not settle the notice")
	}

	// Once started, the day's route is kept.
	if _, err := admin.Exec(ctx, `UPDATE field_routes.field_day SET started_at = now() WHERE user_id = $1 AND day = $2::date`, userID, day); err != nil {
		t.Fatal(err)
	}
	if status := save([]string{schools[1], schools[0]}); status != http.StatusConflict {
		t.Errorf("saving a started day: %d", status)
	}
	var version int
	if err := admin.QueryRow(ctx, `SELECT route_version FROM field_routes.route_plan WHERE user_id = $1 AND day = $2::date`, userID, day).Scan(&version); err != nil || version != 2 {
		t.Errorf("the saved route changed: version %d (%v)", version, err)
	}
	if _, ids := open(); !slices.Equal(ids, left) {
		t.Errorf("the started day opens as %v, want %v", ids, left)
	}
}
