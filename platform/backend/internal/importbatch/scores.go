package importbatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssadesk"
)

// ScoresPath is the SSA upload (ssa_views.ssa_upload_center_view), whose page
// internal/iapages draws.
const ScoresPath = "/ssa/upload"

const (
	scoreForm = "form"
	scoreLot  = "ssa_import_batch"
	scoreRows = "ssa_import_row"

	yearTaken  = "SSA already exists"
	yearInFile = "Duplicate of row %d in this file"
	notASchool = "School ID does not exist in School Directory"
)

var (
	scorePreviewPath = regexp.MustCompile(`^/ssa/upload/([A-Za-z0-9]{1,30})/preview/?$`)
	scoreResultPath  = regexp.MustCompile(`^/ssa/upload/([A-Za-z0-9]{1,30})/result/?$`)

	// scoreHeads are SSA_HEADER_MAP.
	scoreHeads = func() map[string]string {
		out := map[string]string{"school id": "school_id", "schoolid": "school_id", "school name": "school_name", "schoolname": "school_name",
			"assessment date": "date", "ssa date": "date", "date of ssa": "date", "assessment ssa date": "date", "date": "date",
			"ssa year": "year", "fy": "year", "year": "year", "district": "district", "enrolment score": "enrolment", "enrollment score": "enrolment",
			"government requirements and compliance": "government_requirement", "government requirements compliance": "government_requirement",
			"teaching and learning": "teaching_environment"}
		for field, names := range map[string][]string{
			"christlike_behaviour":      {"christlike behaviour", "christlike behavior"},
			"exposure_to_word_of_god":   {"exposure to the word of god", "exposure to word of god"},
			"financial_health":          {"financial health"},
			"leadership":                {"leadership"},
			"learning_environment":      {"learning environment"},
			"government_requirement":    {"government requirement", "government requirements"},
			"teaching_environment":      {"teaching environment", "teacher's environment", "teachers environment"},
			ssadesk.Interventions[7][0]: {"enrolment", "enrollment"},
		} {
			for _, n := range names {
				out[n], out[n+" (0 10)"] = field, field
			}
		}
		return out
	}()
	// headcounts are pupil numbers, which this file does not take.
	headcounts = []string{"new enrolment", "new enrollment", "enrolment count", "enrollment count"}

	scoreTabs = [][2]string{{ready, "Ready to Import"}, {unmatched, "Unmatched School IDs"}, {blocked, "Blocked Rows"}, {duplicate, "Skipped: SSA Already Exists"}}
)

func mayUploadScores(p auth.Principal) bool {
	return iapages.MayUploadSSA(p.ActiveRole) && pageaccess.CanOpen(p.ActiveRole, false, ScoresPath+"/")
}

// ── Pages ───────────────────────────────────────────────────────────────────

const scoreRowSQL = `SELECT r.row_number, COALESCE(r.school_id, ''), COALESCE(r.date_of_ssa, ''), COALESCE(r.scores, '{}'), COALESCE(r.validation_errors, '[]') FROM ssa_import_row r`

func scoreRow(last func(scores map[string]any, notes string) []string) func(pgx.CollectableRow) (*screensv1.PageRow, error) {
	return func(r pgx.CollectableRow) (*screensv1.PageRow, error) {
		var line int
		var code, day string
		var given, wrong []byte
		if err := r.Scan(&line, &code, &day, &given, &wrong); err != nil {
			return nil, err
		}
		scores := map[string]any{}
		_ = json.Unmarshal(given, &scores)
		return pagedraw.Row(append([]string{strconv.Itoa(line), dash(code), dash(shown(day))}, last(scores, notes(wrong))...)...), nil
	}
}

func shown(day string) string {
	if at, err := time.Parse(time.DateOnly, day); err == nil {
		return at.Format("2 Jan 2006")
	}
	return day
}

func asText(v any) string {
	s, _ := v.(string)
	return s
}

func averageOf(scores map[string]any) (sum float64, n int) {
	for k, v := range scores {
		if x, ok := v.(float64); ok && !strings.HasPrefix(k, "_") {
			sum, n = sum+x, n+1
		}
	}
	return sum, n
}

func (s *Service) scorePreview(ctx context.Context, p auth.Principal, id string, query url.Values) (*screensv1.GetPageResponse, error) {
	b, err := readBatch(ctx, s.db, p, s.now(), scoreLot, id, "")
	if err != nil {
		return nil, err
	}
	counts, err := counted(ctx, s.db, scoreRows, b.id)
	if err != nil {
		return nil, err
	}
	about, err := s.about(ctx, b)
	if err != nil {
		return nil, err
	}
	open, tabs := tabbed(query, scoreTabs, counts)
	kind := map[string]struct {
		head, empty string
		last        func(map[string]any, string) []string
	}{
		ready: {"Average Score", "No ready rows in this file.", func(x map[string]any, _ string) []string {
			sum, n := averageOf(x)
			return []string{strconv.FormatFloat(sum/float64(max(n, 1)), 'f', 1, 64) + " / 10"}
		}},
		unmatched: {"What happens", "No unmatched rows in this file.", func(x map[string]any, _ string) []string {
			said := "Goes to the Unmatched SSA queue"
			if name := asText(x["_school_name_raw"]); name != "" {
				said += " (named " + name + ")"
			}
			return []string{said}
		}},
		blocked:   {"Errors", "No blocked rows in this file.", func(_ map[string]any, why string) []string { return []string{why} }},
		duplicate: {"Reason", "No skipped rows in this file.", func(_ map[string]any, why string) []string { return []string{why + ". The existing record is kept."} }},
	}[open]
	rows, err := s.listed(ctx, scoreRowSQL, b.id, []string{open}, counts[open], pagedraw.Table("", kind.empty, "Row", "School ID", "Date of SSA", kind.head), query, "page", scoreRow(kind.last))
	if err != nil {
		return nil, err
	}
	at := ScoresPath + "/" + b.id
	header := &screensv1.PageHeader{BackLabel: "Upload SSA Scores", BackHref: ScoresPath + "/", Eyebrow: "Quality & Insights", Title: "Upload Preview", Description: about}
	block := pagedraw.Card("Nothing is saved yet", "", pagedraw.Text("Confirming adds "+plural(counts[ready], "assessment", "assessments")+" to wait for a verifier other than you, and sends "+
		plural(counts[unmatched], "row", "rows")+" with an unknown School ID to the Unmatched SSA queue. Skipped and blocked rows are left out.", ""))
	if b.status != staged {
		header.Badges = []*screensv1.PageBadge{{Text: desk.Upper1(b.status)}}
		block = pagedraw.Card("This upload is "+b.status, "", pagedraw.Links("Open its result", at+"/result/", "Upload another file", ScoresPath+"/"))
	} else {
		if counts[ready]+counts[unmatched] > 0 {
			header.Actions = append(header.Actions, desk.Button(fmt.Sprintf("Confirm Import (%d ready)", counts[ready]), at+"/confirm", true))
		} else {
			block = pagedraw.Card("No row can be imported", "", pagedraw.Text("Every row is skipped or blocked. The reasons are below; correct the file and upload it again.", "caution"))
		}
		header.Actions = append(header.Actions, desk.Button("Cancel Upload", at+"/cancel", false))
	}
	page := pagedraw.Page(at+"/preview/", header, block, rows)
	page.Tabs = tabs
	return page, nil
}

func (s *Service) scoreResult(ctx context.Context, p auth.Principal, id string, query url.Values) (*screensv1.GetPageResponse, error) {
	b, err := readBatch(ctx, s.db, p, s.now(), scoreLot, id, "")
	if err != nil {
		return nil, err
	}
	at := ScoresPath + "/" + b.id
	if b.status == staged {
		return &screensv1.GetPageResponse{Redirect: at + "/preview/"}, nil
	}
	counts, err := counted(ctx, s.db, scoreRows, b.id)
	if err != nil {
		return nil, err
	}
	about, err := s.about(ctx, b)
	if err != nil {
		return nil, err
	}
	header := &screensv1.PageHeader{BackLabel: "Upload SSA Scores", BackHref: ScoresPath + "/", Eyebrow: "Quality & Insights", Title: "Import Result Summary", Description: about,
		Badges:  []*screensv1.PageBadge{{Text: desk.Upper1(b.status)}},
		Actions: []*screensv1.PageAction{{Key: "again", Label: "Upload Another File", Enabled: true, Href: ScoresPath + "/"}}}
	if b.status != imported {
		return pagedraw.Page(at+"/result/", header, pagedraw.Card("Nothing was imported", "",
			pagedraw.Text("This upload was "+b.status+" before its rows were saved.", ""))), nil
	}
	said := "Valid SSA assessments were linked to their matching School IDs. They count once a verifier other than you confirms them."
	if counts[ready] == 0 {
		said = "No SSA assessments were imported. The refused rows and their reasons are listed below."
	}
	blocks := []*screensv1.PageBlock{
		pagedraw.Strip("", pagedraw.Metric("Rows Processed", strconv.Itoa(b.total), ""), pagedraw.Metric("Imported", strconv.Itoa(counts[ready]), "good"),
			pagedraw.Metric("Skipped: Existing SSA", strconv.Itoa(counts[duplicate]), tone(counts[duplicate])),
			pagedraw.Metric("Unmatched School IDs", strconv.Itoa(counts[unmatched]), tone(counts[unmatched])),
			pagedraw.Metric("Errors", strconv.Itoa(counts[blocked]), tone(counts[blocked]))),
		pagedraw.Card("Next Action Steps", "", pagedraw.Text(said, ""),
			pagedraw.Links("SSA Verification Queue", "/ssa/verification/", "Unmatched SSA Queue", "/ssa/unmatched",
				"Open Collection Worklist", "/ia/dashboard/?view=collection", "SSA Upload History", "/ssa/upload/history/")),
	}
	for _, x := range []struct {
		status, title, param, head string
		last                       func(map[string]any, string) []string
	}{
		{blocked, "Rows not imported", "blocked_page", "Why it was refused", func(_ map[string]any, why string) []string { return []string{why} }},
		{duplicate, "Skipped: SSA already exists", "skipped_page", "Reason", func(g map[string]any, why string) []string {
			if fy := asText(g["_fy"]); fy != "" {
				why += " for FY " + fy
			}
			return []string{why}
		}},
	} {
		if counts[x.status] == 0 {
			continue
		}
		rows, err := s.listed(ctx, scoreRowSQL, b.id, []string{x.status}, counts[x.status],
			pagedraw.Table(x.title, "", "Row", "School ID", "Assessment date", x.head), query, x.param, scoreRow(x.last))
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, rows)
	}
	return pagedraw.Page(at+"/result/", header, blocks...), nil
}

// ── Saves ───────────────────────────────────────────────────────────────────

func (d *Desk) scoreRoutes() []desk.Route {
	of := func(r desk.Route) desk.Route {
		r.Gate, r.Roles, r.Denied = ScoresPath+"/", iapages.SSAUploadRoles(), "Only Impact Assessment and Admin can upload official SSA."
		return r
	}
	const id = ScoresPath + "/([A-Za-z0-9]{1,30})"
	return []desk.Route{
		of(desk.Route{Path: ScoresPath, Form: scoreForm, Save: d.stageScores}),
		of(desk.Route{Path: id + "/confirm", Drawer: confirmScoresDrawer, Save: confirmScores}),
		of(desk.Route{Path: id + "/cancel", Drawer: cancelDrawer(scoreLot), Save: cancel(scoreLot, ScoresPath+"/")}),
	}
}

type scoreLine struct {
	Line   int            `json:"row_number"`
	Code   string         `json:"school_id"`
	Day    string         `json:"date_of_ssa"`
	Scores map[string]any `json:"scores"`
	Status string         `json:"status"`
	Errors []string       `json:"validation_errors"`
}

// assessed is what the directory holds for a School ID in the file.
type assessed struct {
	id     string
	inside bool
	// held are the years with a live SSA; unsure that the year before this
	// one has an SSA and none of it is confirmed.
	held   []string
	unsure bool
}

// judgeScores checks every row (upload_ssa_file's row rules).
func judgeScores(s sheet, schools map[string]assessed, today time.Time) (lines []scoreLine, counts map[string]int) {
	counts = map[string]int{}
	thisYear := schooldirectory.OperationalFY(today)
	n, _ := strconv.Atoi(thisYear)
	lastYear := strconv.Itoa(n - 1)
	given, named := map[[2]string]int{}, map[[2]string]bool{}
	for _, r := range s.rows {
		x := scoreLine{Line: r.line, Code: clip(s.cell(r, "school_id"), 64), Day: clip(s.cell(r, "date"), 64), Scores: map[string]any{}, Status: ready, Errors: []string{}}
		stop := func(words string, args ...any) {
			x.Errors, x.Status = append(x.Errors, fmt.Sprintf(words, args...)), blocked
		}
		if x.Code == "" {
			stop("Missing School ID")
		}
		day, dated := Day(x.Day)
		switch {
		case x.Day == "":
			stop("Missing Assessment Date")
		case !dated:
			stop("Invalid date format")
		case day.After(today):
			stop("Assessment Date is in the future")
		}
		if dated {
			x.Day = day.Format(time.DateOnly)
		}
		for _, iv := range ssadesk.Interventions {
			raw := s.cell(r, iv[0])
			score, err := strconv.ParseFloat(raw, 64)
			switch {
			case raw == "":
				stop("Missing score for %s", iv[1])
			case err != nil || math.IsNaN(score):
				stop("Score for %s (%q) is not a number", iv[1], clip(raw, 40))
			case score < 0 || score > 10:
				stop("Score for %s (%s) is not between 0 and 10", iv[1], raw)
			default:
				x.Scores[iv[0]] = score
			}
		}
		if name := s.cell(r, "school_name"); name != "" {
			x.Scores["_school_name_raw"] = clip(name, 512)
		}
		if district := s.cell(r, "district"); district != "" {
			x.Scores["_district_raw"] = clip(district, 255)
		}
		if x.Status == ready {
			school, known := schools[x.Code]
			stored := schooldirectory.FYOfDay(day)
			means := stored
			switch year := key(s.cell(r, "year")); {
			case desk.Among(year, "last", "previous", "prev"):
				means = lastYear
			case desk.Among(year, "current", "this"):
				means = thisYear
			case year != "" && strings.Trim(year, "0123456789") == "":
				means = year
			}
			line, repeated := given[[2]string{school.id, stored}]
			switch {
			case !known:
				x.Status = unmatched
			case !school.inside:
				stop(outsideCountry)
			case slices.Contains(school.held, stored):
				x.Errors, x.Status = append(x.Errors, yearTaken), duplicate
			case repeated:
				x.Errors, x.Status = append(x.Errors, fmt.Sprintf(yearInFile, line)), duplicate
			case means == thisYear && school.unsure && !named[[2]string{school.id, lastYear}]:
				stop("Cannot upload current FY (%s) SSA: the previous FY (%s) SSA exists but is not confirmed. Verify it first.", thisYear, lastYear)
			default:
				given[[2]string{school.id, stored}], named[[2]string{school.id, means}] = x.Line, true
			}
			x.Scores["_fy"] = stored
		}
		counts[x.Status]++
		lines = append(lines, x)
	}
	return lines, counts
}

func (d *Desk) stageScores(c *desk.Call) (desk.Answer, error) {
	file, blank, err := d.taken(c, "file", scoreHeads)
	if err != nil {
		return desk.Answer{}, err
	}
	for _, h := range file.heads {
		if slices.Contains(headcounts, Heading(h)) {
			return desk.Answer{}, desk.Refuse("Pupil enrolment is not part of the SSA upload. In SSA, Enrolment is a score from 0 to 10. Update pupil headcount through the School Upload file or the School Profile.")
		}
	}
	missing := []string{}
	for _, need := range append([][2]string{{"school_id", "School ID"}, {"date", "Assessment Date"}}, ssadesk.Interventions...) {
		if _, ok := file.columns[need[0]]; !ok {
			missing = append(missing, need[1])
		}
	}
	if len(missing) > 0 {
		return desk.Answer{}, desk.Refuse("Missing required column(s): %s. Received headers: %s.", strings.Join(missing, ", "), clip(strings.Join(file.heads, ", "), 600))
	}
	if len(file.rows) == 0 {
		return desk.Answer{}, desk.Refuse("No data rows were found in the file.")
	}
	codes := []string{}
	for _, r := range file.rows {
		codes = append(codes, file.cell(r, "school_id"))
	}
	schools, err := assessedOf(c, codes)
	if err != nil {
		return desk.Answer{}, err
	}
	lines, counts := judgeScores(file, schools, c.Today())
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO ssa_import_batch (id, created_at, updated_at, file_name, uploaded_by, status, total_rows) VALUES ($1, $2, $2, $3, $4, 'staged', $5)`,
		id, c.Now, file.name, c.Person.UserID, len(lines)); err != nil {
		return desk.Answer{}, err
	}
	rows, err := texts(lines)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`INSERT INTO ssa_import_row (id, created_at, updated_at, batch_id, row_number, school_id, date_of_ssa, scores, status, validation_errors)
 SELECT x.id, $1, $1, $2, r.row_number, r.school_id, r.date_of_ssa, r.scores, r.status, r.validation_errors
 FROM unnest($3::text[], $4::text[]) AS x (id, r0), jsonb_to_record(x.r0::jsonb) AS r (row_number int, school_id text, date_of_ssa text, scores jsonb, status text,
  validation_errors jsonb)`, c.Now, id, ids(len(lines)), rows); err != nil {
		return desk.Answer{}, err
	}
	past := make([]historyRow, 0, len(lines))
	for _, x := range lines {
		h := historyRow{Line: x.Line, School: x.Code, Status: "failed", Error: strings.Join(x.Errors, "; "),
			Raw: map[string]any{"schoolId": x.Code, "dateOfSsa": x.Day, "scores": x.Scores}}
		switch x.Status {
		case ready:
			h.Status = "created"
		case duplicate:
			h.Status = "skipped"
		case unmatched:
			h.Error = "School not in directory"
		}
		past = append(past, h)
	}
	if err := keepHistory(c, id, file.name, history{kind: "ssa", total: len(lines), created: counts[ready], skipped: blank + counts[duplicate],
		failed: counts[blocked] + counts[unmatched], repeats: counts[duplicate]}, past, ids(len(past))); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Checked " + plural(len(lines), "row", "rows") + ". Review them, then confirm the import.", Redirect: ScoresPath + "/" + id + "/preview/"}, nil
}

// assessedOf reads the schools a file names, with the years they hold.
func assessedOf(c *desk.Call, codes []string) (map[string]assessed, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Q, c.Person, c.Now)
	if err != nil {
		return nil, err
	}
	n, _ := strconv.Atoi(schooldirectory.OperationalFY(c.Now))
	here, args := reach(scope, []any{codes, strconv.Itoa(n - 1)})
	type found struct {
		Code, ID string
		Inside   bool
		Held     []string
		Unsure   bool
	}
	list, err := desk.Rows[found](c, `SELECT s.school_id, s.id, `+here+`,
  ARRAY(SELECT DISTINCT r.fy::text FROM ssa_record r WHERE r.school_id = s.id AND r.deleted_at IS NULL AND r.verification_status IN ('pending', 'confirmed')),
  COALESCE((SELECT NOT bool_or(r.verification_status = 'confirmed') FROM ssa_record r WHERE r.school_id = s.id AND r.deleted_at IS NULL AND r.fy = $2), false)
 FROM school s WHERE s.school_id = ANY ($1) AND s.deleted_at IS NULL`, args...)
	if err != nil {
		return nil, err
	}
	out := make(map[string]assessed, len(list))
	for _, f := range list {
		out[f.Code] = assessed{id: f.ID, inside: f.Inside, held: f.Held, unsure: f.Unsure}
	}
	return out, nil
}

func confirmScoresDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	b, err := waiting(c, scoreLot)
	if err != nil {
		return nil, err
	}
	n, err := counted(c, c.Q, scoreRows, b.id)
	if err != nil {
		return nil, err
	}
	return desk.Form("Import these assessments?", b.file, "Confirm import",
		desk.Facts("Assessments imported", strconv.Itoa(n[ready]), "Sent to the Unmatched SSA queue", strconv.Itoa(n[unmatched]), "Rows left out", strconv.Itoa(n[duplicate]+n[blocked])),
		desk.Line("They count once a verifier other than you confirms them.")), nil
}

// assessment is one school's scores for a day.
type assessment struct {
	Row, School string
	Day         time.Time
	Scores      map[string]float64
}

type entry struct {
	Row, Code, Day, Status string
	Scores                 map[string]any
}

func confirmScores(c *desk.Call) (desk.Answer, error) {
	b, err := waiting(c, scoreLot)
	if err != nil {
		return desk.Answer{}, err
	}
	fail := func(err error) (desk.Answer, error) { return desk.Answer{}, err }
	rows, err := desk.Rows[entry](c, `SELECT id, COALESCE(school_id, ''), COALESCE(date_of_ssa, ''), status, COALESCE(scores, '{}')
 FROM ssa_import_row WHERE batch_id = $1 AND status IN ('ready', 'unmatched') ORDER BY row_number`, b.id)
	if err != nil {
		return fail(err)
	}
	if len(rows) == 0 {
		return fail(desk.Refuse("No row of this file can be imported."))
	}
	codes := make([]string, len(rows))
	for i, r := range rows {
		codes[i] = r.Code
	}
	// The schools are held first, so no other save can take a year between
	// this reading of them and the insert.
	if _, err := c.Exec(`SELECT gateway_desk.hold_school(h.id) FROM (SELECT id FROM school WHERE school_id = ANY ($1) AND deleted_at IS NULL ORDER BY id) h`, codes); err != nil {
		return fail(err)
	}
	schools, err := assessedOf(c, codes)
	if err != nil {
		return fail(err)
	}
	var writes []assessment
	var parked []entry
	taken := map[[2]string]bool{}
	late := map[string][]string{}
	for _, r := range rows {
		school, known := schools[r.Code]
		if !known {
			parked = append(parked, r)
			if r.Status != unmatched {
				late[unmatched] = append(late[unmatched], r.Row)
			}
			continue
		}
		day, _ := Day(r.Day)
		fy := schooldirectory.FYOfDay(day)
		switch {
		case !school.inside:
			late[blocked] = append(late[blocked], r.Row)
			continue
		case slices.Contains(school.held, fy) || taken[[2]string{school.id, fy}]:
			late[duplicate] = append(late[duplicate], r.Row)
			continue
		}
		taken[[2]string{school.id, fy}] = true
		if r.Status == unmatched {
			// The school was added while the file waited.
			late[ready] = append(late[ready], r.Row)
		}
		a := assessment{Row: r.Row, School: school.id, Day: day, Scores: map[string]float64{}}
		for k, v := range r.Scores {
			if x, ok := v.(float64); ok && !strings.HasPrefix(k, "_") {
				a.Scores[k] = x
			}
		}
		writes = append(writes, a)
	}
	why := map[string][]string{duplicate: {yearTaken}, blocked: {outsideCountry}, ready: {}, unmatched: {}}
	for status, list := range late {
		if _, err := c.Exec(`UPDATE ssa_import_row SET status = $2, validation_errors = to_jsonb($3::text[]), updated_at = $4 WHERE id = ANY ($1)`,
			list, status, why[status], c.Now); err != nil {
			return fail(err)
		}
	}
	collector := "staff"
	if c.Is("ImpactAssessment") {
		collector = "ia"
	}
	if err := writeScores(c, writes, c.Person.UserID, collector, b.id); err != nil {
		return fail(err)
	}
	if err := park(c, parked, b.id); err != nil {
		return fail(err)
	}
	if err := b.close(c, scoreLot, imported, imported, ""); err != nil {
		return fail(err)
	}
	n, err := counted(c, c.Q, scoreRows, b.id)
	if err != nil {
		return fail(err)
	}
	if len(late) > 0 {
		if _, err := c.Exec(`UPDATE upload_batch SET created_rows = $2, duplicate_rows = $3, failed_rows = $4 WHERE id = $1`, b.id, n[ready], n[duplicate], n[blocked]+n[unmatched]); err != nil {
			return fail(err)
		}
	}
	if err := c.Audit("ssa_upload", "UploadBatch", b.id, map[string]any{"file": b.file, "importBatchId": b.id, "rowsReceived": b.total, "imported": n[ready],
		"skippedExisting": n[duplicate], "errors": n[blocked], "unmatched": n[unmatched]}); err != nil {
		return fail(err)
	}
	said := fmt.Sprintf("Rows received: %d. Imported: %d. Skipped, existing SSA: %d. Errors: %d.", b.total, n[ready], n[duplicate], n[blocked])
	if n[unmatched] > 0 {
		said += fmt.Sprintf(" Unmatched School IDs queued: %d.", n[unmatched])
	}
	return desk.Answer{Message: said, Redirect: ScoresPath + "/" + b.id + "/result/"}, nil
}

// writeScores keeps assessments as pending records, reads their schools'
// status again and marks the collector's ledger. The caller holds the
// schools.
func writeScores(c *desk.Call, list []assessment, by, collector, batch string) error {
	if len(list) == 0 {
		return nil
	}
	records := make([]map[string]any, len(list))
	scores := []map[string]any{}
	made := ids(len(list))
	years, schools := []string{}, map[string]string{}
	for i, a := range list {
		total := 0.0
		for _, iv := range ssadesk.Interventions {
			total += a.Scores[iv[0]]
			scores = append(scores, map[string]any{"record": made[i], "intervention": iv[0], "score": a.Scores[iv[0]]})
		}
		average, _ := strconv.ParseFloat(strconv.FormatFloat(total/float64(len(ssadesk.Interventions)), 'f', 1, 64), 64)
		fy := schooldirectory.FYOfDay(a.Day)
		records[i] = map[string]any{"school": a.School, "at": time.Date(a.Day.Year(), a.Day.Month(), a.Day.Day(), 0, 0, 0, 0, c.Zone), "fy": fy,
			"quarter": ssadesk.QuarterOf(a.Day), "average": average}
		if !slices.Contains(years, fy) {
			years = append(years, fy)
		}
		schools[a.School] = fy
	}
	kept, err := texts(records)
	if err != nil {
		return err
	}
	if _, err := c.Exec(`INSERT INTO ssa_record (id, created_at, updated_at, school_id, date_of_ssa, fy, quarter, average_score, uploaded_by, collector_type,
  collected_by_user_id, verification_status, verification_source, return_reason, environment, source)
 SELECT x.id, $1, $1, r.school, r.at, r.fy, r.quarter, r.average, $2, $3, $2, 'pending', 'file_import', '', 'production', 'manual_upload'
 FROM unnest($4::text[], $5::text[]) AS x (id, r0), jsonb_to_record(x.r0::jsonb) AS r (school text, at timestamptz, fy text, quarter text, average float8)`,
		c.Now, by, collector, made, kept); err != nil {
		return err
	}
	if kept, err = texts(scores); err != nil {
		return err
	}
	if _, err := c.Exec(`INSERT INTO ssa_score (id, created_at, updated_at, intervention, score, ssa_record_id)
 SELECT x.id, $1, $1, r.intervention, r.score, r.record
 FROM unnest($2::text[], $3::text[]) AS x (id, r0), jsonb_to_record(x.r0::jsonb) AS r (record text, intervention text, score float8)`, c.Now, ids(len(scores)), kept); err != nil {
		return err
	}
	for _, fy := range years {
		if _, err := c.Exec(`SELECT gateway_pl_review.mark_ledger($1, $2, $3)`, by, fy, c.Now); err != nil {
			return err
		}
	}
	who, when := make([]string, 0, len(schools)), make([]string, 0, len(schools))
	for id := range schools {
		who = append(who, id)
	}
	slices.Sort(who)
	for _, id := range who {
		when = append(when, schools[id])
	}
	if _, err := c.Exec(`SELECT gateway_desk.settle_ssa(x.school::varchar, x.fy::varchar, $1, false, $2) FROM unnest($3::text[], $4::text[]) AS x (school, fy)`,
		schooldirectory.OperationalFY(c.Now), c.Now, who, when); err != nil {
		return err
	}
	if batch == "" {
		return nil
	}
	_, err = c.Exec(`SELECT gateway_pl_review.enqueue_event(x.id::varchar, 'projects.baselines.capture', jsonb_build_object('schoolId', x.school),
  ('projects.baselines.capture:' || x.school || ':batch:' || $1::text)::varchar, $2) FROM unnest($3::text[], $4::text[]) AS x (id, school)`,
		batch, c.Now, ids(len(who)), who)
	return err
}

// park sends rows whose School ID the directory does not hold to the
// Unmatched SSA queue, each with the school its name is most like
// (unmatched_service.compute_suggested_match). A row already waiting there
// is not sent twice.
func park(c *desk.Call, rows []entry, batch string) error {
	if len(rows) == 0 {
		return nil
	}
	list := make([]map[string]any, 0, len(rows))
	seen := map[[2]string]bool{}
	for _, r := range rows {
		if seen[[2]string{r.Code, r.Day}] {
			continue
		}
		seen[[2]string{r.Code, r.Day}] = true
		scores := map[string]any{}
		for k, v := range r.Scores {
			if _, ok := v.(float64); ok && !strings.HasPrefix(k, "_") {
				scores[k] = v
			}
		}
		list = append(list, map[string]any{"code": r.Code, "day": r.Day, "scores": scores, "name": orNil(asText(r.Scores["_school_name_raw"])),
			"district": orNil(asText(r.Scores["_district_raw"]))})
	}
	kept, err := texts(list)
	if err != nil {
		return err
	}
	_, err = c.Exec(`INSERT INTO unmatched_ssa_record (id, created_at, updated_at, batch_id, school_id, school_name_raw, district_raw, date_of_ssa, scores, reason, status,
  suggested_school_id, match_confidence)
 SELECT x.id, $1, $1, $2, r.code, r.name, r.district, r.day, r.scores, $3, 'pending', m.id, round(m.near::numeric, 3)::float8
 FROM unnest($4::text[], $5::text[]) AS x (id, r0) CROSS JOIN LATERAL jsonb_to_record(x.r0::jsonb) AS r (code text, day text, name text, district text, scores jsonb)
 CROSS JOIN LATERAL (SELECT ARRAY(SELECT d.id FROM district d WHERE r.district IS NOT NULL AND position(lower(r.district) IN lower(d.name)) > 0) AS ids) g
 LEFT JOIN LATERAL (SELECT s.id, similarity(s.name, r.name) AS near FROM school s WHERE r.name IS NOT NULL AND s.deleted_at IS NULL
   AND (cardinality(g.ids) = 0 OR s.district_id = ANY (g.ids)) AND similarity(s.name, r.name) > 0.15 ORDER BY 2 DESC, s.id LIMIT 1) m ON true
 WHERE NOT EXISTS (SELECT 1 FROM unmatched_ssa_record u WHERE u.school_id = r.code AND u.date_of_ssa = r.day AND u.status = 'pending')`,
		c.Now, batch, notASchool, ids(len(kept)), kept)
	return err
}

// refile files the parked SSA rows whose School ID one of these new schools
// now has, in the name of whoever uploaded them, and says how many
// (unmatched_service.refile_known). A row that cannot be filed stays in the
// queue.
func refile(c *desk.Call, codes []string) (int, error) {
	if len(codes) == 0 {
		return 0, nil
	}
	type waitingRow struct {
		ID, School, Day, By, Role string
		Scores                    map[string]any
	}
	rows, err := desk.Rows[waitingRow](c, `SELECT u.id, s.id, COALESCE(u.date_of_ssa, ''), p.id, p.active_role, COALESCE(u.scores, '{}')
 FROM unmatched_ssa_record u JOIN school s ON s.school_id = btrim(u.school_id) AND s.deleted_at IS NULL JOIN ssa_import_batch b ON b.id = u.batch_id
 JOIN "user" p ON p.id = b.uploaded_by AND p.is_active WHERE u.status IN ('pending', 'hold') AND s.school_id = ANY ($1) ORDER BY u.created_at, u.id`, codes)
	if err != nil {
		return 0, err
	}
	filed := 0
	for _, r := range rows {
		day, ok := Day(r.Day)
		if !ok {
			continue
		}
		a := assessment{School: r.School, Day: day, Scores: map[string]float64{}}
		for _, iv := range ssadesk.Interventions {
			if x, given := r.Scores[iv[0]].(float64); given && x >= 0 && x <= 10 {
				a.Scores[iv[0]] = x
			}
		}
		if len(a.Scores) != len(ssadesk.Interventions) {
			continue
		}
		collector := "staff"
		if r.Role == "ImpactAssessment" {
			collector = "ia"
		}
		err := c.Try(func() error {
			if err := ssadesk.YearFree(c, r.School, schooldirectory.FYOfDay(day)); err != nil {
				return err
			}
			if err := writeScores(c, []assessment{a}, r.By, collector, ""); err != nil {
				return err
			}
			_, err := c.Exec(`UPDATE unmatched_ssa_record SET status = 'matched', updated_at = $2 WHERE id = $1`, r.ID, c.Now)
			return err
		})
		var no *desk.Refused
		switch {
		case errors.As(err, &no):
		case err != nil:
			return filed, err
		default:
			filed++
		}
	}
	return filed, nil
}
