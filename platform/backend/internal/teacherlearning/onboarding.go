package teacherlearning

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/detailpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// owed are the steps where somebody still has to do something in TalentLMS.
var owed = []string{"awaiting", "exported", "created", "existing", "correction", "failed"}

// confirmed are the steps a person, or a file, can say happened. An export is
// not one: it says only that a list was made.
var confirmed = func() desk.Choices {
	out := desk.Choices{}
	for _, x := range onboardings {
		if x[0] != "awaiting" && x[0] != "exported" {
			out = append(out, x)
		}
	}
	return out
}()

func (v *view) onboarding(w where, in *screensv1.PageFilter, sought *screensv1.PageBlock) (*screensv1.GetPageResponse, error) {
	w.and("a.status = 'approved'")
	step := v.filter("step", "TalentLMS onboarding", "Still to do", append(desk.Choices{{"all", "Every step"}}, onboardings...))
	type line struct {
		Step string
		N    int
	}
	tallied, err := rowsOf[line](v.ctx, v.s.DB, "counting the onboarding", `SELECT a.onboarding, count(*)::int FROM `+from+` WHERE `+w.sql()+` GROUP BY 1`, w.args...)
	if err != nil {
		return nil, err
	}
	n, all := map[string]int{}, 0
	for _, x := range tallied {
		n[x.Step], all = x.N, all+x.N
	}
	switch step.Value {
	case "":
		w.and("a.onboarding = ANY(%s)", owed)
	case "all":
	default:
		w.and("a.onboarding = %s", step.Value)
	}
	list, pager, total, err := window[listed](v, "reading the onboarding", "onboarding_page", listedColumns, from, w, "a.decided_at, a.id")
	if err != nil {
		return nil, err
	}
	rows, runs := []*screensv1.PageRow{}, v.runs()
	for _, x := range list {
		r := regional.RowOf(regional.Link(x.Name, Root+"/teachers/"+x.Teacher), schoolCell(x.School, x.SchoolID), regional.Cell(x.Course), regional.Cell(x.Cohort), regional.Cell(regional.OrNone(first(x.Email, x.Phone))), regional.Cell(accounts.Label(x.Account)), regional.Cell(regional.When(&x.Updated)), regional.Badge(onboardings.Label(x.Onboarding), stepTones[x.Onboarding]))
		if x.AccountRef != "" {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "TalentLMS reference", Value: x.AccountRef})
		}
		if x.Note != "" {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "Note", Value: x.Note})
		}
		if runs {
			r.PickId, r.PickLabel = x.ID, "Select "+x.Name
		}
		rows = append(rows, r)
	}
	h := v.header("TalentLMS Onboarding", "Edify is not connected to TalentLMS. Export who is approved, open their accounts there, then confirm here what was done.", v.find("Find a teacher", "registrations"))
	var ready *screensv1.PageBlock
	if at, err := time.Parse(time.RFC3339Nano, v.query.Get("exported")); runs && err == nil {
		q := url.Values{"at": {at.UTC().Format(time.RFC3339Nano)}, "columns": {v.query.Get("columns")}}
		ready = &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "Your list is ready", Subtitle: "Nobody is onboarded yet. Confirm each account here once it exists in TalentLMS.", Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{
			{Text: "Download for TalentLMS (Excel)", Href: Root + "/onboarding/export.xlsx?" + q.Encode()}, {Text: "Download for TalentLMS (CSV)", Href: Root + "/onboarding/export.csv?" + q.Encode()}}}}}}}}}
	}
	at := func(k string) string { return v.at("/registrations", "tab", "onboarding", "step", k) }
	out := answer(h, ready, v.filters(in, step), sought, regional.Strip("", regional.MetricOf("Approved", regional.Count(all), "", at("all")), regional.MetricOf("Awaiting onboarding", regional.Count(n["awaiting"]), "", at("awaiting")), regional.MetricOf("Exported, not confirmed", regional.Count(n["exported"]), "", at("exported")),
		regional.MetricOf("Enrolled on the course", regional.Count(n["enrolled"]+n["invited"]+n["activated"]), regional.Plural(n["activated"], "has signed in", "have signed in"), at("enrolled")), regional.MetricOf("Need putting right", regional.Count(n["correction"]+n["failed"]), "", at("correction"))),
		tableOf("Onboarding", "Nobody is waiting with these filters.", pager, total, cols("Teacher", "School", "Course", "Cohort", "Reach them at", "TalentLMS account", "Last change", "Step"), rows))
	if runs {
		h.Actions = append(h.Actions, desk.Button("Export for TalentLMS", Root+"/onboarding/export?cohort="+in.Value, true), desk.Button("Upload confirmations", Root+"/uploads/new?kind=onboarding&cohort="+in.Value, false))
		out.Selection = picks("teachers selected", "Export for TalentLMS", Root+"/onboarding/export", "Confirm a step", Root+"/onboarding/confirm", "Schedule a support meeting", "/regional/meetings/plan?kind=meeting&title=TalentLMS+onboarding+support&from=registrations")
		// A meeting takes the registrations, and finds their teachers.
		out.Selection.Actions[2].Param = "registrations"
	}
	return out, nil
}

func (v *view) progress(w where, in *screensv1.PageFilter, sought *screensv1.PageBlock) (*screensv1.GetPageResponse, error) {
	w.and("a.status = 'approved'")
	learning := desk.Choices{}
	for _, k := range []string{"active", "inactive", "unknown", "activation", "started", "completed", "certified", "support"} {
		learning = append(learning, [2]string{k, learnerstate.Label(k)})
	}
	state := v.filter("state", "Learning", "Everyone onboarded", learning)
	counts := make([]string, 0, 5)
	for _, k := range []string{"onboarded", "active", "inactive", "unknown", "completed"} {
		counts = append(counts, `(count(*) FILTER (WHERE `+learnerstate.Of(k)+`))::int`)
	}
	var n [5]int
	var newest *time.Time
	if err := v.s.DB.QueryRow(v.ctx, `SELECT `+strings.Join(counts, ", ")+`, max(a.progress_as_of)::timestamptz FROM `+from+` WHERE `+w.sql(), w.args...).Scan(&n[0], &n[1], &n[2], &n[3], &n[4], &newest); err != nil {
		return nil, fail("counting the learning", err)
	}
	if state.Value == "" {
		w.and(strings.ReplaceAll(learnerstate.Any([]string{"onboarded", "started"}), "%", "%%"))
	} else {
		w.and(strings.ReplaceAll(learnerstate.Of(state.Value), "%", "%%"))
	}
	list, pager, total, err := window[listed](v, "reading the learning", "progress_page", listedColumns, from, w, "a.completed_on IS NOT NULL, lower(t.name), a.id")
	if err != nil {
		return nil, err
	}
	rows, runs := []*screensv1.PageRow{}, v.runs()
	for _, x := range list {
		last := regional.Cell(day(x.Completed))
		r := regional.RowOf(regional.Link(x.Name, Root+"/teachers/"+x.Teacher+"?tab=progress"), schoolCell(x.School, x.SchoolID), regional.Cell(x.Course), regional.Cell(x.Cohort), regional.Cell(percent(x.Percent)), regional.Cell(score(x.Score)), regional.Cell(day(x.Active)), regional.Cell(day(x.Certified)), regional.Cell(day(x.AsOf)), last)
		if runs {
			desk.Act(r, desk.Menu("Record progress", Root+"/progress/"+x.ID))
			r.PickId, r.PickLabel = x.ID, "Select "+x.Name
		}
		rows = append(rows, r)
	}
	known := "No progress has been reported yet."
	if newest != nil {
		known = "The latest report is true on " + day(newest) + ". A teacher no current report names shows as having no recent data, never as inactive."
	}
	h := v.header("Learning Progress", known, v.find("Find a teacher", "registrations"))
	at := func(k string) string { return v.at("/registrations", "tab", "progress", "state", k) }
	out := answer(h, v.filters(in, state), sought, regional.Strip("", regional.MetricOf("Onboarded", regional.Count(n[0]), "", v.at("/registrations", "tab", "progress")), regional.MetricOf("Active", regional.Count(n[1]), "", at("active")), regional.MetricOf("Inactive", regional.Count(n[2]), "", at("inactive")), regional.MetricOf("No recent data", regional.Count(n[3]), "", at("unknown")), regional.MetricOf("Completed", regional.Count(n[4]), "", at("completed"))),
		tableOf("Learning progress", "Nobody here with these filters.", pager, total, cols("Teacher", "School", "Course", "Cohort", "#Progress", "#Assessment", "Last active", "Certified", "Reported on", "Completed"), rows))
	if runs {
		h.Actions = append(h.Actions, desk.Button("Upload progress", Root+"/uploads/new?kind=progress&cohort="+in.Value, true), desk.Button("Uploads", Root+"/uploads", false))
		out.Selection = picks("teachers selected", "Confirm completion", Root+"/progress/complete", "Schedule a follow-up", "/regional/meetings/plan?kind=followup")
		out.Selection.Actions[1].Param = "registrations"
	}
	return out, nil
}

func (s *Service) onboardingRoutes() []desk.Route {
	return []desk.Route{
		{Path: Root + "/onboarding/export", Drawer: s.exportForm, Save: s.saveExport},
		{Path: Root + "/onboarding/confirm", Drawer: s.confirmForm, Save: s.saveConfirm},
		{Path: Root + "/progress/complete", Drawer: s.completeForm, Save: s.saveComplete},
		{Path: Root + "/progress/" + uuidPart, Drawer: s.progressForm, Save: s.saveProgress},
	}
}

// exportColumns are what a list for TalentLMS can hold, by the headings
// TalentLMS's own import knows.
var exportColumns = desk.Choices{{"login", "Login"}, {"first", "First name"}, {"last", "Last name"}, {"email", "Email"}, {"phone", "Telephone"}, {"course", "Course"}, {"cohort", "Group"}, {"country", "Branch"}, {"school", "School"}, {"district", "District"}, {"reference", "Registration reference"}, {"number", "Teacher ID"}, {"language", "Language"}, {"account", "Existing TalentLMS reference"}}

func (s *Service) exportForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	picked := ticked(c)
	cohorts, err := openCohorts(c, m)
	if err != nil {
		return nil, err
	}
	out := []*desk.Item{hidden("ids", strings.Join(picked, ","))}
	if len(picked) == 0 {
		out = append(out, desk.Select("cohort", "Cohort", c.Query.Get("cohort"), false, cohorts.Options("Every cohort")), desk.Note("Everybody approved who is still waiting is in the list.", "info"))
	} else {
		out = append(out, desk.Line(regional.Plural(len(picked), "teacher is", "teachers are")+" ticked."))
	}
	return desk.Form("Export for TalentLMS", "", "Make the list", append(out, desk.Checks("columns", "Columns", []string{"login", "first", "last", "email", "course", "cohort", "country", "reference"}, exportColumns.Options("")),
		desk.Note("Making a list onboards nobody. Those waiting are marked as exported, and stay in this queue until somebody confirms their account.", "info"))...), nil
}

func (s *Service) saveExport(c *desk.Call) (desk.Answer, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return desk.Answer{}, err
	}
	columns := slices.DeleteFunc(c.Values.List("columns"), func(k string) bool { return !exportColumns.Has(k) })
	if len(columns) == 0 {
		return desk.Answer{}, desk.Refuse("Choose at least one column.")
	}
	picked, cohort := ticked(c), c.Values.Text("cohort")
	now := c.Now.Truncate(time.Microsecond)
	done, err := desk.Column[string](c, `UPDATE teacher_learning.application SET exported_at = $4, onboarding = CASE WHEN onboarding = 'awaiting' THEN 'exported' ELSE onboarding END, updated_at = $4
 WHERE country_id::text = ANY($1) AND status = 'approved' AND CASE WHEN cardinality($2::text[]) > 0 THEN id::text = ANY($2) ELSE onboarding IN ('awaiting', 'exported', 'correction') AND ($3 = '' OR cohort_id::text = $3) END RETURNING id::text`, ids(m), picked, cohort, now)
	if err != nil {
		return desk.Answer{}, err
	}
	if len(done) == 0 {
		return desk.Answer{}, desk.Refuse("Nobody approved is waiting there.")
	}
	if _, err := c.Exec(`INSERT INTO teacher_learning.application_event (application_id, what, by_user_id, at) SELECT x::uuid, 'on_exported', $2, $3 FROM unnest($1::text[]) x`, done, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: regional.Plural(len(done), "teacher is", "teachers are") + " in the list. Download it below.", Redirect: Root + "/registrations?tab=onboarding&step=all&exported=" + url.QueryEscape(now.UTC().Format(time.RFC3339Nano)) + "&columns=" + strings.Join(columns, ",")},
		c.Audit("teacher_learning.onboarding_exported", "TeacherApplication", done[0], map[string]any{"teachers": len(done), "columns": columns})
}

// Download answers the lists for TalentLMS and the files kept here.
func (s *Service) Download(target string) (detailpages.FileExport, bool) {
	kind, export := strings.CutPrefix(target, Root+"/onboarding/export.")
	if export && (kind == "xlsx" || kind == "csv") {
		return func(ctx context.Context, p auth.Principal, q url.Values) (string, []byte, bool, error) {
			return s.export(ctx, p, q, kind)
		}, true
	}
	if m := pageFile.FindStringSubmatch(target); m != nil {
		return func(ctx context.Context, p auth.Principal, q url.Values) (string, []byte, bool, error) {
			return s.pageExport(ctx, p, m[1], m[2], q)
		}, true
	}
	if target == Root+"/uploads/template" {
		return s.template, true
	}
	if id, ours := strings.CutPrefix(target, Root+"/uploads/file/"); ours {
		return s.sentFile(id), true
	}
	if id, ours := strings.CutPrefix(target, Root+"/resources/file/"); ours {
		return s.resourceFile(id), true
	}
	return nil, false
}

func (s *Service) export(ctx context.Context, p auth.Principal, q url.Values, kind string) (string, []byte, bool, error) {
	r, err := open(ctx, s.DB, p, s.today())
	if err != nil {
		return "", nil, true, err
	}
	at, wrong := time.Parse(time.RFC3339Nano, q.Get("at"))
	m := r.managed()
	if wrong != nil || len(m) == 0 {
		return "", nil, true, gone()
	}
	type line struct {
		Name, Email, Phone, Course, Cohort, Country, School, District, Reference, Number, Language, Account string
	}
	list, err := rowsOf[line](ctx, s.DB, "reading who was exported", `SELECT t.name, t.email, t.phone, k.name, h.name, (SELECT c.name FROM country_registry.country c WHERE c.id = a.country_id), COALESCE(s.name, p.name, ''), COALESCE(d.name, ''), a.reference, t.number, t.language, t.account_ref FROM `+from+` WHERE a.exported_at = $1 AND a.country_id::text = ANY($2) ORDER BY k.name, h.name, lower(t.name), a.id`, at, ids(m))
	if err != nil {
		return "", nil, true, err
	}
	sheet := workbook.Sheet{Title: "TalentLMS"}
	columns := []string{}
	for _, k := range strings.Split(q.Get("columns"), ",") {
		if exportColumns.Has(k) {
			columns = append(columns, k)
			sheet.Headers = append(sheet.Headers, exportColumns.Label(k))
		}
	}
	for _, x := range list {
		given, family, _ := strings.Cut(x.Name, " ")
		cells := map[string]string{"login": first(x.Account, x.Email, x.Phone), "first": given, "last": first(family, given), "email": x.Email, "phone": x.Phone, "course": x.Course, "cohort": x.Cohort, "country": x.Country, "school": x.School, "district": x.District, "reference": x.Reference, "number": x.Number, "language": x.Language, "account": x.Account}
		row := []workbook.Cell{}
		for _, k := range columns {
			row = append(row, workbook.Text(cells[k]))
		}
		sheet.Rows = append(sheet.Rows, row)
	}
	return sheetFile("talentlms-onboarding-"+at.Format(time.DateOnly), kind, sheet)
}

func sheetFile(stem, kind string, sheet workbook.Sheet) (string, []byte, bool, error) {
	if kind == "csv" {
		body, err := workbook.FirstSheetCSV([]workbook.Sheet{sheet})
		return stem + ".csv", body, true, err
	}
	var out strings.Builder
	err := workbook.Write(&out, []workbook.Sheet{sheet})
	return stem + ".xlsx", []byte(out.String()), true, err
}

func (s *Service) confirmForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	picked := ticked(c)
	type one struct{ Name, Ref, Step string }
	list, err := desk.Rows[one](c, `SELECT t.name, t.account_ref, a.onboarding FROM teacher_learning.application a JOIN teacher_learning.teacher t ON t.id = a.teacher_id WHERE a.id::text = ANY($1) AND a.country_id::text = ANY($2) AND a.status = 'approved' ORDER BY t.name`, picked, ids(m))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, desk.Refuse("Tick at least one approved teacher.")
	}
	names := []string{}
	for _, x := range list {
		names = append(names, x.Name)
	}
	d := desk.Day("on", "On", c.Today().Format(time.DateOnly), true, "")
	d.GetField().MaxDate = c.Today().Format(time.DateOnly)
	out := []*desk.Item{hidden("ids", strings.Join(picked, ",")), desk.Line(shortList(names)), desk.Select("step", "What was done in TalentLMS", "", true, confirmed.Options("Choose")), d}
	if len(list) == 1 {
		out = append(out, desk.Input("text", "ref", "TalentLMS reference or user name", list[0].Ref, false))
	}
	note := desk.Area("note", "What went wrong", "", false, 500, "")
	note.GetField().ShowWhen = []*screensv1.DrawerCondition{{Field: "step", Values: []string{"correction", "failed"}}}
	return desk.Form("Confirm a step", regional.Plural(len(list), "teacher", "teachers"), "Confirm", append(out, note)...), nil
}

func shortList(names []string) string {
	if len(names) > 8 {
		return strings.Join(names[:8], ", ") + " and " + regional.Plural(len(names)-8, "other", "others")
	}
	return strings.Join(names, ", ")
}

func (s *Service) saveConfirm(c *desk.Call) (desk.Answer, error) {
	who, of, err := s.picked(c, ticked(c))
	if err != nil {
		return desk.Answer{}, err
	}
	step, note := c.Values.Text("step"), cut(c.Values.Text("note"), 500)
	if !confirmed.Has(step) {
		return desk.Answer{}, desk.Refuse("Choose what was done.")
	}
	if (step == "correction" || step == "failed") && note == "" {
		return desk.Answer{}, desk.Refuse("Say what went wrong, so that somebody can put it right.")
	}
	on, ok := desk.ISODay(c.Values.Text("on"))
	if !ok || on.After(c.Today()) {
		return desk.Answer{}, desk.Refuse("Choose a day that is not in the future.")
	}
	ref := cut(c.Values.Text("ref"), 120)
	n := 0
	for _, a := range who {
		if a.Status != "approved" {
			continue
		}
		if err := s.step(c, a, of[a.Cohort], step, on, ref, note); err != nil {
			return desk.Answer{}, err
		}
		n++
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("None of these is approved.")
	}
	return desk.Answer{Message: regional.Plural(n, "teacher", "teachers") + ": " + strings.ToLower(onboardings.Label(step)) + "."}, c.Audit("teacher_learning.onboarding_confirmed", "TeacherApplication", who[0].ID, map[string]any{"step": step, "teachers": n})
}

// accountAfter is what a step says of the teacher's one account.
var accountAfter = map[string]string{"created": "created", "existing": "existing", "activated": "active", "enrolled": "created", "invited": "created"}

// step records what somebody did in TalentLMS for one approved teacher.
func (s *Service) step(c *desk.Call, a applied, h cohort, step string, on time.Time, ref, note string) error {
	if ref != "" {
		if taken, err := c.One(`SELECT true FROM teacher_learning.teacher WHERE account_ref = $1 AND country_id::text = $2 AND id::text <> $3 AND merged_into IS NULL`, []any{ref, a.Country, a.Teacher}, new(bool)); err != nil {
			return err
		} else if taken {
			return desk.Refuse("Another teacher has the TalentLMS reference %s.", ref)
		}
	}
	if _, err := c.Exec(`UPDATE teacher_learning.application SET onboarding = $2::text, note = $3, updated_at = $4, onboarded_on = CASE WHEN $2::text IN ('enrolled', 'invited', 'activated') THEN COALESCE(onboarded_on, $5::date) ELSE onboarded_on END, onboarded_by = CASE WHEN $2::text IN ('enrolled', 'invited', 'activated') THEN COALESCE(onboarded_by, $6) ELSE onboarded_by END WHERE id::text = $1`, a.ID, step, note, c.Now, on, c.Person.UserID); err != nil {
		return err
	}
	if account := accountAfter[step]; account != "" || ref != "" {
		if _, err := c.Exec(`UPDATE teacher_learning.teacher SET account = CASE WHEN $2::text = '' OR $3::text IN ('enrolled', 'invited') AND account NOT IN ('', 'stated') THEN account ELSE $2::text END, account_ref = CASE WHEN $4::text = '' THEN account_ref ELSE $4::text END, updated_at = $5 WHERE id::text = $1`, a.Teacher, account, step, ref, c.Now); err != nil {
			return err
		}
	}
	if err := event(c, a.ID, "on_"+step, strings.TrimSpace(note+" "+day(&on))); err != nil {
		return err
	}
	if step == "enrolled" || step == "invited" {
		return s.write(c, a.Teacher, "onboarded:"+a.ID, "You can start "+h.Course, "Your place on "+h.Course+", "+h.Name+", is ready in TalentLMS. Look for TalentLMS's own invitation, and sign in with the address you registered with.")
	}
	return nil
}

func (s *Service) completeForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	picked := ticked(c)
	names, err := desk.Column[string](c, `SELECT t.name FROM teacher_learning.application a JOIN teacher_learning.teacher t ON t.id = a.teacher_id WHERE a.id::text = ANY($1) AND a.country_id::text = ANY($2) AND a.status = 'approved' AND a.completed_on IS NULL ORDER BY t.name`, picked, ids(m))
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, desk.Refuse("Tick at least one teacher who has not completed the course.")
	}
	d := desk.Day("on", "Completed on", "", true, "The day TalentLMS gives.")
	d.GetField().MaxDate = c.Today().Format(time.DateOnly)
	return desk.Form("Confirm completion", regional.Plural(len(names), "teacher", "teachers"), "Confirm", hidden("ids", strings.Join(picked, ",")), desk.Line(shortList(names)), d, desk.Note("The officer of each one's school is asked to look at their teaching on a visit they make anyway. No new visit is planned.", "info")), nil
}

func (s *Service) saveComplete(c *desk.Call) (desk.Answer, error) {
	who, _, err := s.picked(c, ticked(c))
	if err != nil {
		return desk.Answer{}, err
	}
	on, ok := desk.ISODay(c.Values.Text("on"))
	if !ok || on.After(c.Today()) {
		return desk.Answer{}, desk.Refuse("Choose the day they completed it.")
	}
	list := []learnt{}
	for _, a := range who {
		if a.Status == "approved" {
			list = append(list, learnt{ID: a.ID, Completed: &on})
		}
	}
	n, err := s.learn(c, list, c.Today(), "")
	if err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: regional.Plural(n, "completion is", "completions are") + " confirmed."}, c.Audit("teacher_learning.completion_confirmed", "TeacherApplication", who[0].ID, map[string]any{"teachers": n, "on": on.Format(time.DateOnly)})
}

func (s *Service) progressForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	list, err := desk.Rows[listed](c, `SELECT `+listedColumns+` FROM `+from+` WHERE a.id::text = $1 AND a.country_id::text = ANY($2) AND a.status = 'approved'`, c.Args[0], ids(m))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, desk.Refuse("This teacher is not approved on the cohort.")
	}
	x := list[0]
	iso := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.Format(time.DateOnly)
	}
	most := c.Today().Format(time.DateOnly)
	past := func(name, label, value string, required bool, help string) *desk.Item {
		d := desk.Day(name, label, value, required, help)
		d.GetField().MaxDate = most
		return d
	}
	done, mark := "", ""
	if x.Percent != nil {
		done = strconv.Itoa(*x.Percent)
	}
	if x.Score != nil {
		mark = strconv.FormatFloat(*x.Score, 'f', -1, 64)
	}
	score := numberField("score", "Assessment, out of 100", mark, 0, 100)
	return desk.Form("Record progress", x.Name+", "+x.Course, "Save", past("as_of", "True on", most, true, "The day TalentLMS showed this."), numberField("percent", "Progress, percent", done, 0, 100), score, past("started", "Started on", iso(x.Started), false, ""), past("active", "Last active on", iso(x.Active), false, ""),
		past("completed", "Completed on", iso(x.Completed), false, ""), desk.Input("text", "certificate", "Certificate number", "", false), past("certified", "Certificate given on", iso(x.Certified), false, "")), nil
}

func (s *Service) saveProgress(c *desk.Call) (desk.Answer, error) {
	who, _, err := s.picked(c, []string{c.Args[0]})
	if err != nil {
		return desk.Answer{}, err
	}
	if who[0].Status != "approved" {
		return desk.Answer{}, desk.Refuse("This teacher is not approved on the cohort.")
	}
	x := learnt{ID: who[0].ID, Certificate: cut(c.Values.Text("certificate"), 80)}
	asOf, ok := desk.ISODay(c.Values.Text("as_of"))
	if !ok || asOf.After(c.Today()) {
		return desk.Answer{}, desk.Refuse("Choose the day this was true.")
	}
	for name, into := range map[string]**time.Time{"started": &x.Started, "active": &x.Active, "completed": &x.Completed, "certified": &x.Certified} {
		if text := c.Values.Text(name); text != "" {
			d, ok := desk.ISODay(text)
			if !ok || d.After(asOf) {
				return desk.Answer{}, desk.Refuse("No day can be later than the day this was true.")
			}
			*into = &d
		}
	}
	if text := c.Values.Text("percent"); text != "" {
		n, err := whole(c, "percent", 0, 100)
		if err != nil {
			return desk.Answer{}, err
		}
		x.Percent = &n
	}
	if text := c.Values.Text("score"); text != "" {
		n, wrong := strconv.ParseFloat(text, 64)
		if wrong != nil || n < 0 || n > 100 {
			return desk.Answer{}, desk.Refuse("An assessment is between 0 and 100.")
		}
		x.Score = &n
	}
	if x.empty() {
		return desk.Answer{}, desk.Refuse("Fill in what changed.")
	}
	if n, err := s.learn(c, []learnt{x}, asOf, ""); err != nil {
		return desk.Answer{}, err
	} else if n == 0 {
		return desk.Answer{Message: "Kept in the history. A newer report already says how things stand now."}, nil
	}
	return desk.Answer{Message: "Saved."}, c.Audit("teacher_learning.progress_recorded", "TeacherApplication", x.ID, map[string]any{"as_of": asOf.Format(time.DateOnly)})
}
