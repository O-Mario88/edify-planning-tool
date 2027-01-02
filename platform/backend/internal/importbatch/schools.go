package importbatch

import (
	"context"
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
	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// SchoolsPath is the school upload (school_views.school_upload_view).
const SchoolsPath = "/schools/upload"

const (
	schoolForm = "upload"
	schoolLot  = "school_import_batch"
	schoolRows = "school_import_row"
)

var (
	schoolPreviewPath = regexp.MustCompile(`^/schools/upload/([A-Za-z0-9]{1,30})/preview/?$`)
	schoolResultPath  = regexp.MustCompile(`^/schools/uploads/([A-Za-z0-9]{1,30})/result/?$`)

	schoolUploaders = []string{"Admin", "ImpactAssessment"}

	// schoolHeads are SCHOOL_HEADER_MAP.
	schoolHeads = map[string]string{
		"school id": "school_id", "schoolid": "school_id", "school name": "name", "name": "name", "district": "district",
		"subcounty": "sub_county", "sub county": "sub_county", "updated subcounty": "sub_county", "updated sub county": "sub_county",
		"current partner type": "school_type", "partner type": "school_type", "school type": "school_type",
		"staff name": "owner", "staff": "owner", "ccoe": "owner", "pl": "owner", "account owner": "owner",
		"enrolment": "enrollment", "enrollment": "enrollment", "last date of enrolment": "enrolled_on", "last date of enrollment": "enrolled_on",
		"last enrolment date": "enrolled_on", "last enrollment date": "enrolled_on", "phone": "phone", "school phone": "phone",
		"primary contact": "contact", "primary contact name": "contact", "school shipping address": "address", "shipping address": "address", "address": "address",
		"country": "country", "country name": "country", "country code": "country", "billing country": "country", "shipping country": "country", "mailing country": "country",
	}
	// schoolColumns are the file's columns as the page lists them: heading,
	// whether it must be there, what it holds.
	schoolColumns = [][3]string{
		{"School ID", "Yes", "The official ID, exactly as assigned"}, {"School Name", "Yes", "The school's full name"},
		{"Country", "No", "The country the school is in. Any other country's name rejects the file"},
		{"District", "No", "Matched to the district list. A row with a district that is not on it is left out"}, {"Sub County", "No", "Places the school, and its district when that is left out"},
		{"Staff Name", "No", "The CCEO or Program Lead who holds the school"}, {"Current Partner Type", "No", "Client, Core, Core Trained, Core Graduate or Champion"},
		{"Enrolment", "No", "The number of pupils"}, {"Last Date of Enrolment", "No", "The day the pupils were counted"}, {"Phone", "No", "The school's phone"},
		{"Primary Contact", "No", "Who to ask for"}, {"School Shipping Address", "No", "Where the school is"},
	}
	schoolKinds = map[string]string{"champion": "champion", "client": "client", "core": "core", "core graduate": "core_graduate",
		"core trained": "core_trained", "potential core": "core_trained", "potential champion": "champion"}

	schoolTabs = [][2]string{{ready, "Ready to Import"}, {update, "Will Update"}, {duplicate, "Duplicate Risk"}, {blocked, "Blocked"}}
)

// ── Pages ───────────────────────────────────────────────────────────────────

// Build answers the uploads' pages; every other path is not its own.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	draw := func(open bool, page func() (*screensv1.GetPageResponse, error)) (*screensv1.GetPageResponse, bool, error) {
		if !open {
			return nil, true, pagegate.ErrNotAvailable
		}
		out, err := page()
		return out, true, err
	}
	schools := slices.Contains(schoolUploaders, p.ActiveRole) && pageaccess.CanOpen(p.RoleKey(), false, SchoolsPath)
	if strings.TrimSuffix(path, "/") == SchoolsPath {
		return draw(schools, func() (*screensv1.GetPageResponse, error) { return s.schoolUpload(ctx), nil })
	}
	if m := schoolPreviewPath.FindStringSubmatch(path); m != nil {
		return draw(schools, func() (*screensv1.GetPageResponse, error) { return s.schoolPreview(ctx, p, m[1], query) })
	}
	if m := schoolResultPath.FindStringSubmatch(path); m != nil {
		return draw(schools, func() (*screensv1.GetPageResponse, error) { return s.schoolResult(ctx, p, m[1], query) })
	}
	if m := scorePreviewPath.FindStringSubmatch(path); m != nil {
		return draw(mayUploadScores(p), func() (*screensv1.GetPageResponse, error) { return s.scorePreview(ctx, p, m[1], query) })
	}
	if m := scoreResultPath.FindStringSubmatch(path); m != nil {
		return draw(mayUploadScores(p), func() (*screensv1.GetPageResponse, error) { return s.scoreResult(ctx, p, m[1], query) })
	}
	return nil, false, nil
}

func (s *Service) schoolUpload(ctx context.Context) *screensv1.GetPageResponse {
	columns := pagedraw.Table("Columns", "", "Column Header", "Required", "What it holds")
	for _, x := range schoolColumns {
		row := pagedraw.Row(x[0], x[1], x[2])
		if x[1] == "Yes" {
			row.Cells[1].Tone, row.Cells[1].Badge = "primary", true
		}
		columns.Rows = append(columns.Rows, row)
	}
	return pagedraw.Page(SchoolsPath, &screensv1.PageHeader{Eyebrow: "Schools & Field", Title: "School Upload", BackLabel: "Back to Upload Center", BackHref: "/uploads",
		Description: "Add schools to the directory from a spreadsheet, or update the ones already in it. You see what each row will do before anything is saved.",
		Actions: []*screensv1.PageAction{
			{Key: "template", Label: "Download Template", Enabled: true, Download: true, Href: SchoolsPath + "/template"},
			{Key: "directory", Label: "School Directory", Enabled: true, Href: "/schools"},
		}},
		pagedraw.Form(&screensv1.PageForm{Title: "Upload a school file", Text: "CSV or XLSX, up to 5 MB, with the headings on the first row.", Key: schoolForm,
			SubmitLabel: "Upload and preview", Items: []*screensv1.PageFormItem{
				pagedraw.Field(s.countries.field(ctx)),
				pagedraw.Field(&screensv1.DrawerField{Name: "schools_file", Label: "School file", Kind: "file", Required: true, Help: "CSV or XLSX."}),
				pagedraw.Field(&screensv1.DrawerField{Name: "update_existing", Label: "Update existing school records", Kind: "checkbox",
					Help: "A row whose School ID is already in the directory updates that school. An empty cell never clears what the school has. Left unticked, those rows are skipped."}),
			}}),
		pagedraw.Block(columns))
}

const schoolRowSQL = `SELECT r.row_number, COALESCE(r.school_id, ''), COALESCE(r.name, ''), COALESCE(r.district_name, ''), COALESCE(r.sub_county_name, ''),
  COALESCE(r.contact_person, ''), COALESCE(r.phone, ''), COALESCE(r.account_owner_name, ''), COALESCE(r.validation_errors, '[]') FROM school_import_row r`

func schoolRow(clean string) func(pgx.CollectableRow) (*screensv1.PageRow, error) {
	return func(r pgx.CollectableRow) (*screensv1.PageRow, error) {
		var line int
		var code, name, district, sub, contact, phone, owner string
		var wrong []byte
		if err := r.Scan(&line, &code, &name, &district, &sub, &contact, &phone, &owner, &wrong); err != nil {
			return nil, err
		}
		gaps := notes(wrong)
		if gaps == "" {
			gaps = clean
		}
		return pagedraw.Row(strconv.Itoa(line), dash(code), dash(name), dash(both(district, " / ", sub)), dash(both(contact, " · ", phone)), dash(owner), gaps), nil
	}
}

func both(a, between, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + between + b
}

func dash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func (s *Service) schoolPreview(ctx context.Context, p auth.Principal, id string, query url.Values) (*screensv1.GetPageResponse, error) {
	b, err := readBatch(ctx, s.db, p, s.now(), schoolLot, id, "")
	if err != nil {
		return nil, err
	}
	counts, err := counted(ctx, s.db, schoolRows, b.id)
	if err != nil {
		return nil, err
	}
	about, err := s.about(ctx, b)
	if err != nil {
		return nil, err
	}
	open, tabs := tabbed(query, schoolTabs, counts)
	table := pagedraw.Table("", "No rows here.", "Row", "School ID", "School Name", "District / Sub-county", "Contact / Phone", "Staff Name", "Validation Gaps")
	rows, err := s.listed(ctx, schoolRowSQL, b.id, []string{open}, counts[open], table, query, "page", schoolRow("Clean Record"))
	if err != nil {
		return nil, err
	}
	at := SchoolsPath + "/" + b.id
	header := &screensv1.PageHeader{BackLabel: "School Upload", BackHref: SchoolsPath, Eyebrow: "Schools & Field", Title: "Upload Preview & Validate", Description: homecountry.Name + ". " + about}
	block := pagedraw.Card("Nothing is saved yet", "", pagedraw.Text("Confirming adds "+plural(counts[ready], "school", "schools")+" and updates "+strconv.Itoa(counts[update])+
		". Duplicates and blocked rows are left out.", ""))
	switch {
	case b.status != staged:
		header.Badges = []*screensv1.PageBadge{{Text: desk.Upper1(b.status)}}
		block = pagedraw.Card("This upload is "+b.status, "", pagedraw.Links("Open its result", "/schools/uploads/"+b.id+"/result", "Upload another file", SchoolsPath))
	default:
		if counts[ready]+counts[update] > 0 {
			header.Actions = append(header.Actions, desk.Button("Confirm & Import", at+"/confirm", true))
		} else {
			block = pagedraw.Card("No row can be imported", "", pagedraw.Text("Every row is already in the directory or is missing something it needs. The reasons are below.", "caution"))
		}
		header.Actions = append(header.Actions, desk.Button("Cancel Import", at+"/cancel", false))
	}
	page := pagedraw.Page(at+"/preview", header, block, rows)
	page.Tabs = tabs
	return page, nil
}

func (s *Service) schoolResult(ctx context.Context, p auth.Principal, id string, query url.Values) (*screensv1.GetPageResponse, error) {
	b, err := readBatch(ctx, s.db, p, s.now(), schoolLot, id, "")
	if err != nil {
		return nil, err
	}
	if b.status == staged {
		return &screensv1.GetPageResponse{Redirect: SchoolsPath + "/" + b.id + "/preview"}, nil
	}
	counts, err := counted(ctx, s.db, schoolRows, b.id)
	if err != nil {
		return nil, err
	}
	about, err := s.about(ctx, b)
	if err != nil {
		return nil, err
	}
	header := &screensv1.PageHeader{BackLabel: "School Upload", BackHref: SchoolsPath, Eyebrow: "Schools & Field", Title: "Import Summary", Description: about,
		Badges: []*screensv1.PageBadge{{Text: desk.Upper1(b.status)}}}
	left := counts[blocked] + counts[duplicate]
	if b.status != imported {
		return pagedraw.Page("/schools/uploads/"+b.id+"/result", header, pagedraw.Card("Nothing was imported", "",
			pagedraw.Text("This upload was "+b.status+" before its rows were saved.", ""), pagedraw.Links("Upload another file", SchoolsPath))), nil
	}
	var clean int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM school_import_row WHERE batch_id = $1 AND status IN ('ready', 'update')
 AND jsonb_array_length(COALESCE(validation_errors, '[]')) = 0`, b.id).Scan(&clean); err != nil {
		return nil, fmt.Errorf("importbatch: the clean rows: %w", err)
	}
	table := pagedraw.Table("Rows not imported", "Every row was imported.", "Row", "School ID", "School Name", "District / Sub-county", "Contact / Phone", "Staff Name", "Why")
	rows, err := s.listed(ctx, schoolRowSQL, b.id, []string{duplicate, blocked}, left, table, query, "page", schoolRow("The School ID is already in the directory"))
	if err != nil {
		return nil, err
	}
	return pagedraw.Page("/schools/uploads/"+b.id+"/result", header,
		pagedraw.Strip("", pagedraw.Metric("Created (New)", strconv.Itoa(counts[ready]), "good"), pagedraw.Metric("Updated (Upserts)", strconv.Itoa(counts[update]), ""),
			pagedraw.Metric("Clean Records", strconv.Itoa(clean), ""), pagedraw.Metric("Blocked / Ignored", strconv.Itoa(left), tone(left))),
		pagedraw.Card("Next", "", pagedraw.Links("Go to Directory", "/schools", "Resolve Data Quality Issues", "/admin-panel/data-quality-center", "Upload another file", SchoolsPath)),
		rows), nil
}

func tone(n int) string {
	if n > 0 {
		return "caution"
	}
	return ""
}

// ── Saves ───────────────────────────────────────────────────────────────────

func (d *Desk) schoolRoutes() []desk.Route {
	of := func(r desk.Route) desk.Route {
		r.Gate, r.Roles, r.Denied = SchoolsPath, schoolUploaders, "Access restricted: Insufficient permissions for data upload."
		return r
	}
	const id = SchoolsPath + "/([A-Za-z0-9]{1,30})"
	return []desk.Route{
		of(desk.Route{Path: SchoolsPath, Form: schoolForm, Save: d.stageSchools}),
		of(desk.Route{Path: id + "/confirm", Drawer: confirmSchoolsDrawer, Save: d.confirmSchools}),
		of(desk.Route{Path: id + "/cancel", Drawer: cancelDrawer(schoolLot), Save: cancel(schoolLot, SchoolsPath)}),
	}
}

func cancelDrawer(table string) func(*desk.Call) (*screensv1.PageDrawer, error) {
	return func(c *desk.Call) (*screensv1.PageDrawer, error) {
		b, err := waiting(c, table)
		if err != nil {
			return nil, err
		}
		return desk.Form("Cancel this import?", b.file, "Cancel import", desk.Line("None of its rows are saved. Upload the file again to start over.")), nil
	}
}

func cancel(table, back string) func(*desk.Call) (desk.Answer, error) {
	return func(c *desk.Call) (desk.Answer, error) {
		b, err := waiting(c, table)
		if err != nil {
			return desk.Answer{}, err
		}
		if err := b.close(c, table, cancelled, "rejected", "Cancelled at its preview."); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Import cancelled.", Redirect: back}, nil
	}
}

// schoolLine is a staged row.
type schoolLine struct {
	Line       int               `json:"row_number"`
	Code       string            `json:"school_id"`
	Name       string            `json:"name"`
	Kind       string            `json:"school_type"`
	District   string            `json:"district_name"`
	Sub        string            `json:"sub_county_name"`
	Enrollment *int              `json:"enrollment"`
	Phone      string            `json:"phone"`
	Contact    string            `json:"contact_person"`
	Address    string            `json:"address"`
	Owner      string            `json:"account_owner_name"`
	Status     string            `json:"status"`
	Errors     []string          `json:"validation_errors"`
	Raw        map[string]string `json:"raw_data"`
}

// known is what a file's rows are checked against.
type known struct {
	ground *ground
	// held are the School IDs already used.
	held  map[string]holding
	names map[string]bool
	// away is why a line's school is another country's.
	away map[int]string
}

// holding says whether the school with an ID is one the uploader may write
// to, and whether it was removed from the directory.
type holding struct{ here, removed bool }

// judgeSchools checks every row (upload_school_file's row rules).
func judgeSchools(s sheet, k known, updating bool) (lines []schoolLine, counts map[string]int) {
	counts = map[string]int{}
	seen := map[string]int{}
	for _, r := range s.rows {
		cell := func(field string) string { return s.cell(r, field) }
		x := schoolLine{Line: r.line, Code: cell("school_id"), Name: cell("name"), Kind: clip(cell("school_type"), 64), District: clip(cell("district"), 255),
			Sub: clip(cell("sub_county"), 255), Phone: clip(cell("phone"), 64), Contact: clip(cell("contact"), 255), Address: clip(cell("address"), 512),
			Owner: clip(cell("owner"), 255), Status: ready, Errors: []string{}, Raw: map[string]string{}}
		for field := range s.columns {
			x.Raw[field] = cell(field)
		}
		say := func(words string, args ...any) { x.Errors = append(x.Errors, fmt.Sprintf(words, args...)) }
		stop := func(words string, args ...any) { say(words, args...); x.Status = blocked }
		switch {
		case x.Code == "":
			stop("Missing School ID")
		case len([]rune(x.Code)) > 64:
			stop("School ID is longer than 64 characters")
			x.Code = clip(x.Code, 64)
		}
		switch {
		case x.Name == "":
			stop("Missing School Name")
		case len([]rune(x.Name)) > 512:
			stop("School Name is longer than 512 characters")
			x.Name = clip(x.Name, 512)
		}
		if why := k.away[r.line]; why != "" {
			stop("%s", why)
		}
		switch at, _, unsure := k.ground.find(x.District, x.Sub); {
		case x.District == "" && x.Sub == "":
			say("District not provided; complete it in the School Profile")
		case at != nil:
		case x.District != "":
			// whose has left it out.
		case len(unsure) > 0:
			say("Sub-county '%s' exists in multiple districts (%s); complete the location in the School Profile.", x.Sub, strings.Join(unsure, ", "))
		default:
			say("Sub-county '%s' could not be matched to any district; complete the location in the School Profile.", x.Sub)
		}
		if raw := strings.ReplaceAll(cell("enrollment"), ",", ""); raw != "" {
			if n, err := strconv.ParseFloat(raw, 64); err == nil && n >= 0 && n <= math.MaxInt32 {
				whole := int(n)
				x.Enrollment = &whole
			} else {
				say("Enrollment '%s' is not a number of pupils", cell("enrollment"))
			}
		}
		if raw := cell("enrolled_on"); raw != "" {
			if day, ok := Day(raw); ok {
				x.Raw["last_enrollment_date"] = day.Format(time.DateOnly)
			} else {
				say("Last Date of Enrolment '%s' is not a date", raw)
			}
		}
		if raw := x.Kind; raw != "" && schoolKinds[Heading(raw)] == "" {
			say("Current Partner Type '%s' was not recognised; Client is assumed", raw)
		}
		if x.Status != blocked {
			had, taken := k.held[x.Code]
			switch line, repeated := seen[x.Code]; {
			case repeated:
				x.Status = duplicate
				say("Duplicate School ID '%s' within this file: it is on row %d", x.Code, line)
			case taken && had.removed:
				stop("School ID '%s' belongs to a school removed from the directory", x.Code)
			case taken && !updating:
				x.Status = duplicate
				say("School ID '%s' is already in the directory", x.Code)
			case taken && !had.here:
				stop(outsideCountry)
			case taken:
				x.Status = update
			case k.names[key(x.Name)]:
				x.Status = duplicate
				say("Possible duplicate name: school with name '%s' already exists in database", x.Name)
			}
		}
		if x.Status != blocked {
			if x.Phone == "" {
				say("Missing phone number")
			}
			if x.Contact == "" {
				say("Missing contact person")
			}
			if cell("enrollment") == "" {
				say("Missing enrollment")
			}
		}
		if x.Status == ready || x.Status == update {
			seen[x.Code] = x.Line
		}
		counts[x.Status]++
		lines = append(lines, x)
	}
	return lines, counts
}

func (d *Desk) stageSchools(c *desk.Call) (desk.Answer, error) {
	if err := d.Countries.chosen(c, c.Values.Text(countryField)); err != nil {
		return desk.Answer{}, err
	}
	file, blank, err := d.taken(c, "schools_file", schoolHeads)
	if err != nil {
		return desk.Answer{}, err
	}
	missing := []string{}
	for _, need := range [][2]string{{"school_id", "School ID"}, {"name", "School Name"}} {
		if _, ok := file.columns[need[0]]; !ok {
			missing = append(missing, need[1])
		}
	}
	if len(missing) > 0 {
		return desk.Answer{}, desk.Refuse("Missing required column(s): %s. Received headers: %s.", strings.Join(missing, ", "), strings.Join(file.heads, ", "))
	}
	if len(file.rows) == 0 {
		return desk.Answer{}, desk.Refuse("No data rows were found in the file.")
	}
	k := known{held: map[string]holding{}, names: map[string]bool{}}
	if k.ground, err = readGround(c); err != nil {
		return desk.Answer{}, err
	}
	home, err := homeNames(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if k.away, err = abroad(file, k.ground, home); err != nil {
		return desk.Answer{}, err
	}
	codes := []string{}
	for _, r := range file.rows {
		codes = append(codes, file.cell(r, "school_id"))
	}
	scope, err := schooldirectory.ResolveScope(c, c.Q, c.Person, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	here, args := reach(scope, []any{codes})
	type used struct {
		Code          string
		Here, Removed bool
	}
	list, err := desk.Rows[used](c, `SELECT s.school_id, `+here+`, s.deleted_at IS NOT NULL FROM school s WHERE s.school_id = ANY ($1)`, args...)
	if err != nil {
		return desk.Answer{}, err
	}
	for _, u := range list {
		k.held[u.Code] = holding{here: u.Here, removed: u.Removed}
	}
	names, err := desk.Column[string](c, `SELECT DISTINCT lower(btrim(name)) FROM school WHERE deleted_at IS NULL`)
	if err != nil {
		return desk.Answer{}, err
	}
	for _, n := range names {
		k.names[n] = true
	}
	lines, counts := judgeSchools(file, k, c.Values.On("update_existing"))
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO school_import_batch (id, created_at, updated_at, file_name, uploaded_by, status, total_rows) VALUES ($1, $2, $2, $3, $4, 'staged', $5)`,
		id, c.Now, file.name, c.Person.UserID, len(lines)); err != nil {
		return desk.Answer{}, err
	}
	rows, err := texts(lines)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`INSERT INTO school_import_row (id, created_at, updated_at, batch_id, row_number, school_id, name, school_type, district_name, sub_county_name,
  enrollment, phone, contact_person, director_name, headteacher_name, address, account_owner_name, status, validation_errors, raw_data)
 SELECT x.id, $1, $1, $2, r.row_number, r.school_id, r.name, r.school_type, r.district_name, r.sub_county_name, r.enrollment, r.phone, r.contact_person, '', '',
  r.address, r.account_owner_name, r.status, r.validation_errors, r.raw_data
 FROM unnest($3::text[], $4::text[]) AS x (id, r0), jsonb_to_record(x.r0::jsonb) AS r (row_number int, school_id text, name text, school_type text,
  district_name text, sub_county_name text, enrollment int, phone text, contact_person text, address text, account_owner_name text, status text,
  validation_errors jsonb, raw_data jsonb)`, c.Now, id, ids(len(lines)), rows); err != nil {
		return desk.Answer{}, err
	}
	past := make([]historyRow, 0, len(lines))
	for _, x := range lines {
		status := map[string]string{ready: "created", update: "updated", blocked: "failed", duplicate: "skipped"}[x.Status]
		past = append(past, historyRow{Line: x.Line, School: x.Code, Status: status, Error: strings.Join(x.Errors, "; "), Raw: x.Raw})
	}
	if err := keepHistory(c, id, file.name, history{kind: "schools", total: len(lines), created: counts[ready], updated: counts[update], skipped: blank,
		failed: counts[blocked], repeats: counts[duplicate]}, past, ids(len(past))); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Checked " + plural(len(lines), "row", "rows") + ". Review them, then confirm the import.", Redirect: SchoolsPath + "/" + id + "/preview"}, nil
}

func ids(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = cuid.New()
	}
	return out
}

// reach is whether a school (s) is one this uploader may write to: their
// country's, or any for one the platform does not bound to a country
// (scoping.country_bound). args carries the statement's arguments.
func reach(scope schooldirectory.Scope, args []any) (string, []any) {
	if !scope.CountryScope || scope.Country == "" {
		return "true", args
	}
	args = append(args, scope.CountryIDs())
	return registry.SchoolHeldIn("s", "$"+strconv.Itoa(len(args))), args
}

func confirmSchoolsDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	b, err := waiting(c, schoolLot)
	if err != nil {
		return nil, err
	}
	n, err := counted(c, c.Q, schoolRows, b.id)
	if err != nil {
		return nil, err
	}
	return desk.Form("Import these schools?", b.file, "Confirm & import",
		desk.Facts("New schools", strconv.Itoa(n[ready]), "Schools updated", strconv.Itoa(n[update]), "Rows left out", strconv.Itoa(n[duplicate]+n[blocked])),
		desk.Line("A staff name nobody on the team has yet gets an account waiting to be invited, which holds those schools.")), nil
}

// importing is a row being imported.
type importing struct {
	ID, Code, Name, Kind, District, Sub, Phone, Contact, Address, Owner, Status, EnrolledOn string
	Enrollment                                                                              *int64
}

// standing is the school a row updates.
type standing struct {
	ID, Code, Name, Kind, Region, District, DistrictName, Sub, SubName, Phone, Contact, Address, OwnerName, OwnerID, OwnerStatus, EnrolledOn string
	Enrollment                                                                                                                               *int64
}

type change struct {
	School string `json:"school"`
	Field  string `json:"field"`
	Old    any    `json:"old"`
	New    string `json:"new"`
}

func (d *Desk) confirmSchools(c *desk.Call) (desk.Answer, error) {
	b, err := waiting(c, schoolLot)
	if err != nil {
		return desk.Answer{}, err
	}
	fail := func(err error) (desk.Answer, error) { return desk.Answer{}, err }
	rows, err := desk.Rows[importing](c, `SELECT id, COALESCE(school_id, ''), COALESCE(name, ''), COALESCE(school_type, ''), COALESCE(district_name, ''),
  COALESCE(sub_county_name, ''), COALESCE(phone, ''), COALESCE(contact_person, ''), COALESCE(address, ''), COALESCE(account_owner_name, ''), status,
  COALESCE(raw_data->>'last_enrollment_date', ''), enrollment FROM school_import_row WHERE batch_id = $1 AND status IN ('ready', 'update') ORDER BY row_number`, b.id)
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
	scope, err := schooldirectory.ResolveScope(c, c.Q, c.Person, c.Now)
	if err != nil {
		return fail(err)
	}
	here, args := reach(scope, []any{codes})
	have, err := desk.Rows[standing](c, `SELECT s.id, s.school_id, s.name, COALESCE(s.school_type, ''), COALESCE(s.region_id, ''), COALESCE(s.district_id, ''), COALESCE(d.name, ''),
  COALESCE(s.sub_county_id, ''), COALESCE(sc.name, ''), COALESCE(s.school_phone, ''), COALESCE(s.primary_contact_name, ''), COALESCE(s.shipping_address, ''),
  COALESCE(s.account_owner_name_raw, ''), COALESCE(s.account_owner_id, ''), COALESCE(s.account_owner_status, ''), COALESCE(s.last_enrollment_date::text, ''), s.enrollment
 FROM school s LEFT JOIN district d ON d.id = s.district_id LEFT JOIN sub_county sc ON sc.id = s.sub_county_id
 WHERE s.school_id = ANY ($1) AND s.deleted_at IS NULL AND `+here, args...)
	if err != nil {
		return fail(err)
	}
	standing := map[string]standing{}
	for _, x := range have {
		standing[x.Code] = x
	}
	used, err := desk.Column[string](c, `SELECT school_id FROM school WHERE school_id = ANY ($1)`, codes)
	if err != nil {
		return fail(err)
	}
	place, err := readGround(c)
	if err != nil {
		return fail(err)
	}
	holders, err := resolveOwners(c, rows)
	if err != nil {
		return fail(err)
	}
	var fresh []map[string]any
	var freshIDs, freshCodes []string
	var clusterOf [][2]string
	var changed []map[string]any
	var changedIDs []string
	var log []change
	var moved [][2]string
	held := map[string][]string{}
	setup := map[string][]string{}
	created, updated := 0, 0
	late := map[string][]string{}
	for _, r := range rows {
		district, sub, _ := place.find(r.District, r.Sub)
		owner := holders[person(r.Owner)]
		kind := schoolKinds[Heading(r.Kind)]
		if kind == "" {
			kind = "client"
		}
		was, exists := standing[r.Code]
		switch {
		case r.Status == ready && slices.Contains(used, r.Code):
			late[duplicate] = append(late[duplicate], r.ID)
			continue
		case r.Status == update && !exists:
			late[blocked] = append(late[blocked], r.ID)
			continue
		}
		school := was.ID
		if exists {
			set, notes := was.changes(r, district, sub, kind, owner)
			for i := range notes {
				notes[i].School = was.ID
			}
			log = append(log, notes...)
			if len(set) > 0 {
				changed, changedIDs = append(changed, set), append(changedIDs, was.ID)
			}
			if _, placed := set["district_id"]; placed || set["sub_county_id"] != nil {
				moved = append(moved, [2]string{was.ID, was.Sub})
			}
			updated++
		} else {
			school = cuid.New()
			x := map[string]any{"school_id": r.Code, "name": r.Name, "school_type": kind, "uploaded_district_text": orNil(r.District),
				"uploaded_sub_county_text": orNil(r.Sub), "enrollment": r.Enrollment, "last_enrollment_date": orNil(r.EnrolledOn), "school_phone": orNil(r.Phone),
				"primary_contact_name": orNil(r.Contact), "shipping_address": orNil(r.Address), "account_owner_name_raw": orNil(r.Owner),
				"account_owner_id": orNil(owner.id), "account_owner_status": owner.standing()}
			if district != nil {
				x["district_id"], x["region_id"] = district.ID, orNil(district.Region)
			}
			if sub != nil {
				x["sub_county_id"] = sub.ID
				clusterOf = append(clusterOf, [2]string{school, sub.ID})
			}
			fresh, freshIDs, freshCodes = append(fresh, x), append(freshIDs, school), append(freshCodes, r.Code)
			created++
		}
		if owner.id != "" {
			held[owner.id] = append(held[owner.id], school)
		}
		if owner.name != "" && (owner.id == "" || owner.pending) {
			setup[person(r.Owner)] = append(setup[person(r.Owner)], school)
		}
	}
	for status, list := range late {
		why := "School ID is already in the directory"
		if status == blocked {
			why = "The school is no longer one you can update"
		}
		if _, err := c.Exec(`UPDATE school_import_row SET status = $2, validation_errors = to_jsonb(ARRAY[$3::text]), updated_at = $4 WHERE id = ANY ($1)`,
			list, status, why, c.Now); err != nil {
			return fail(err)
		}
	}
	if len(fresh) > 0 {
		fields, err := texts(fresh)
		if err != nil {
			return fail(err)
		}
		if _, err := c.Exec(`SELECT gateway_desk.add_school(x.id::varchar, x.f::jsonb, $1) FROM unnest($2::text[], $3::text[]) AS x (id, f)`, c.Now, freshIDs, fields); err != nil {
			return fail(err)
		}
		if err := registry.PlaceSchools(c, c.Tx(), freshIDs, "import", c.Person.UserID); err != nil {
			return fail(err)
		}
		if err := cluster(c, clusterOf); err != nil {
			return fail(err)
		}
	}
	if len(changed) > 0 {
		fields, err := texts(changed)
		if err != nil {
			return fail(err)
		}
		if _, err := c.Exec(`SELECT gateway_desk.save_school(x.id::varchar, x.f::jsonb, true, $1) FROM unnest($2::text[], $3::text[]) AS x (id, f)`, c.Now, changedIDs, fields); err != nil {
			return fail(err)
		}
		logged, err := texts(log)
		if err != nil {
			return fail(err)
		}
		if _, err := c.Exec(`INSERT INTO school_change_log (id, created_at, updated_at, school_id, field_name, old_value, new_value, changed_by, changed_at)
 SELECT x.id, $1, $1, x.l::jsonb->>'school', x.l::jsonb->>'field', x.l::jsonb->>'old', x.l::jsonb->>'new', $2, $1 FROM unnest($3::text[], $4::text[]) AS x (id, l)`,
			c.Now, c.Person.UserID, ids(len(log)), logged); err != nil {
			return fail(err)
		}
		for _, m := range moved {
			if err := d.Places.Placed(c, m[0], m[1]); err != nil {
				return fail(err)
			}
		}
	}
	for staff, schools := range held {
		if _, err := c.Exec(`SELECT gateway_desk.hold_schools($1, $2, $3, $4)`, schools, ids(len(schools)), staff, c.Now); err != nil {
			return fail(err)
		}
	}
	if err := keepCandidates(c, holders, setup, b.id); err != nil {
		return fail(err)
	}
	filed, err := refile(c, freshCodes)
	if err != nil {
		return fail(err)
	}
	if err := b.close(c, schoolLot, imported, imported, ""); err != nil {
		return fail(err)
	}
	if len(late) > 0 {
		if _, err := c.Exec(`UPDATE upload_batch SET created_rows = $2, updated_rows = $3 WHERE id = $1`, b.id, created, updated); err != nil {
			return fail(err)
		}
	}
	if err := c.Audit("school_upload.imported", "SchoolImportBatch", b.id, map[string]any{"file": b.file, "rowsReceived": b.total, "created": created,
		"updated": updated, "parkedSsaFiled": filed}); err != nil {
		return fail(err)
	}
	return desk.Answer{Message: fmt.Sprintf("Upload complete: %d created, %d updated, %d not imported.", created, updated, b.total-created-updated),
		Redirect: "/schools/uploads/" + b.id + "/result"}, nil
}

// changes are what a row alters on the school it names. An empty cell never
// clears what the school has.
func (w standing) changes(r importing, district, sub *spot, kind string, owner holder) (map[string]any, []change) {
	set, log := map[string]any{}, []change{}
	put := func(field, was string, value any, now string) {
		if now == "" || now == was {
			return
		}
		set[field] = value
		log = append(log, change{Field: field, Old: orNil(was), New: now})
	}
	put("name", w.Name, r.Name, r.Name)
	if district != nil && district.ID != w.District {
		set["district_id"], set["region_id"] = district.ID, orNil(district.Region)
		log = append(log, change{Field: "district", Old: orNil(w.DistrictName), New: district.Name})
		if sub == nil && w.Sub != "" {
			// The old sub-county is not in the new district.
			set["sub_county_id"], set["parish_id"] = nil, nil
			log = append(log, change{Field: "sub_county", Old: w.SubName})
		}
	}
	if sub != nil && sub.ID != w.Sub {
		set["sub_county_id"], set["parish_id"] = sub.ID, nil
		log = append(log, change{Field: "sub_county", Old: orNil(w.SubName), New: sub.Name})
	}
	figure := func(n *int64) string {
		if n == nil {
			return ""
		}
		return strconv.FormatInt(*n, 10)
	}
	put("enrollment", figure(w.Enrollment), r.Enrollment, figure(r.Enrollment))
	put("last_enrollment_date", w.EnrolledOn, r.EnrolledOn, r.EnrolledOn)
	put("school_phone", w.Phone, r.Phone, r.Phone)
	put("primary_contact_name", w.Contact, r.Contact, r.Contact)
	put("shipping_address", w.Address, r.Address, r.Address)
	// A type or a name the file does not give is never reset.
	if schoolKinds[Heading(r.Kind)] != "" {
		put("school_type", w.Kind, kind, kind)
	}
	// A staff name that names nobody, or two people, leaves the holder as they
	// are: it goes to the Admin's list of names to set up.
	if owner.id != "" {
		put("account_owner_name_raw", w.OwnerName, r.Owner, r.Owner)
		put("account_owner_id", w.OwnerID, owner.id, owner.id)
		put("account_owner_status", w.OwnerStatus, owner.standing(), owner.standing())
	}
	return set, log
}

// cluster puts new schools into the first active cluster of their own
// district that covers their sub-county (_active_cluster_index).
func cluster(c *desk.Call, schools [][2]string) error {
	if len(schools) == 0 {
		return nil
	}
	var who, sub, a, b, d []string
	for _, x := range schools {
		who, sub = append(who, x[0]), append(sub, x[1])
	}
	a, b, d = ids(len(who)), ids(len(who)), ids(len(who))
	_, err := c.Exec(`SELECT gateway_desk.place_school(x.school::varchar, k.id, false, 'system_reassign', '', 'Cluster derived from the school''s district and sub-county.',
  ARRAY[x.a, x.b, x.d]::varchar[], $1, $2, $3)
 FROM unnest($4::text[], $5::text[], $6::text[], $7::text[], $8::text[]) AS x (school, sub, a, b, d) JOIN sub_county g ON g.id = x.sub
 CROSS JOIN LATERAL (SELECT c.id FROM cluster c WHERE c.deleted_at IS NULL AND c.status = 'active' AND c.district_id = g.district_id
   AND (c.sub_county_id = x.sub OR EXISTS (SELECT 1 FROM cluster_sub_county y WHERE y.cluster_id = c.id AND y.sub_county_id = x.sub)) ORDER BY c.name, c.id LIMIT 1) k`,
		c.Origin.CorrelationID, c.Today(), c.Now, who, sub, a, b, d)
	return err
}
