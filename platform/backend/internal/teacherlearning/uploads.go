package teacherlearning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/detailpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/importbatch"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// A field is something a column of a sent file can hold: heads are the
// headings read as it, in small letters and without marks.
type field struct {
	Key, Label string
	Heads      []string
}

var fields = []field{
	{"number", "Teacher ID", []string{"teacher id", "teacher number", "edify id"}},
	{"reference", "Registration reference", []string{"registration reference", "reference", "registration number"}},
	{"account", "TalentLMS reference", []string{"login", "username", "user name", "user id", "userid", "talentlms reference", "talentlms id", "lms id"}},
	{"email", "Email", []string{"email", "e mail", "email address", "mail"}},
	{"phone", "Telephone", []string{"telephone", "phone", "phone number", "telephone number", "mobile", "mobile number", "contact"}},
	{"name", "Full name", []string{"full name", "name", "teacher", "teacher name", "user", "participant", "participant name"}},
	{"first", "First name", []string{"first name", "firstname", "given name"}},
	{"last", "Last name", []string{"last name", "lastname", "surname", "family name"}},
	{"school_code", "School code", []string{"school code", "school id", "edify school id"}},
	{"school", "School name", []string{"school", "school name"}},
	{"district", "District", []string{"district", "district name"}},
	{"subjects", "Subjects", []string{"subjects", "subject"}},
	{"language", "Language", []string{"language", "preferred language"}},
	{"step", "Onboarding status", []string{"onboarding status", "onboarding", "account status", "status"}},
	{"on", "Date", []string{"date", "confirmed on", "created", "registration date"}},
	{"percent", "Progress, percent", []string{"progress", "progress percent", "percent", "completion percentage", "completion percent", "percentage complete", "course progress"}},
	{"score", "Assessment", []string{"assessment", "assessment score", "score", "average score", "grade", "mark", "test score"}},
	{"started", "Started on", []string{"started", "started on", "start date", "enrolled on", "enrollment date", "date started"}},
	{"active", "Last active on", []string{"last active", "last active on", "last login", "last activity", "last accessed", "last access"}},
	{"completed", "Completed on", []string{"completed", "completed on", "completion date", "date completed"}},
	{"certificate", "Certificate number", []string{"certificate number", "certificate no", "certificate id", "certificate"}},
	{"certified", "Certificate given on", []string{"certified on", "certificate date", "issue date", "issued on", "date issued"}},
	{"attendance", "Attendance", []string{"attendance", "attended", "present"}},
}

func fieldLabel(key string) string {
	for _, f := range fields {
		if f.Key == key {
			return f.Label
		}
	}
	return key
}

// who are the fields that say which teacher a row is about.
var whoFields = []string{"number", "reference", "account", "email", "phone", "name", "first", "last"}

// kindOf is one kind of file: what it holds beside who it is about, and what
// it must.
type kindOf struct {
	Key, Label, About string
	Has               []string
	Needs             []string
	// Any is whether one of Has is enough.
	Any bool
}

var uploadKinds = []kindOf{
	{"registrations", "Teacher registrations", "Teachers who registered on paper or elsewhere. Each becomes a registration that waits for approval.", []string{"school_code", "school", "district", "subjects", "language"}, []string{"name"}, false},
	{"onboarding", "TalentLMS onboarding", "Who has an account or a place on the course.", []string{"step", "on"}, nil, false},
	{"progress", "Course progress", "How far each teacher is.", []string{"percent", "score", "started", "active", "completed"}, []string{"percent"}, false},
	{"completion", "Course completion", "Who finished, and when.", []string{"completed", "percent", "score"}, []string{"completed"}, false},
	{"assessment", "Assessment results", "Marks out of 100.", []string{"score"}, []string{"score"}, false},
	{"certificates", "Certificates", "Certificates given.", []string{"certificate", "certified", "completed"}, []string{"certified"}, false},
	{"activity", "Learning activity", "When each teacher last learned.", []string{"active", "started", "percent"}, []string{"active"}, false},
	{"attendance", "Meeting or orientation attendance", "Who came to a meeting.", []string{"attendance"}, nil, false},
}

func kindNamed(key string) (kindOf, bool) {
	i := slices.IndexFunc(uploadKinds, func(k kindOf) bool { return k.Key == key })
	if i < 0 {
		return kindOf{}, false
	}
	return uploadKinds[i], true
}

func kindChoices() desk.Choices {
	out := desk.Choices{}
	for _, k := range uploadKinds {
		out = append(out, [2]string{k.Key, k.Label})
	}
	return out
}

var notWord = regexp.MustCompile(`[^a-z0-9]+`)

func plainHead(s string) string {
	return strings.TrimSpace(notWord.ReplaceAllString(strings.ToLower(s), " "))
}

// guess matches a file's headings to the fields of its kind.
func (k kindOf) guess(headers []string) map[string]int {
	out, taken := map[string]int{}, map[int]bool{}
	for _, f := range fields {
		if !slices.Contains(whoFields, f.Key) && !slices.Contains(k.Has, f.Key) {
			continue
		}
		for _, head := range f.Heads {
			if i := slices.IndexFunc(headers, func(h string) bool { return plainHead(h) == head }); i >= 0 && !taken[i] {
				out[f.Key], taken[i] = i, true
				break
			}
		}
	}
	return out
}

// lacks says what a file's columns still need, or nothing.
func (k kindOf) lacks(m map[string]int) string {
	has := func(key string) bool { _, ok := m[key]; return ok }
	if !slices.ContainsFunc(whoFields, has) {
		return "Say which column tells who each teacher is."
	}
	if k.Key == "registrations" {
		if !has("name") && !(has("first") && has("last")) {
			return "Say which column holds the teacher's name."
		}
		if !has("email") && !has("phone") {
			return "Say which column holds the email address or telephone number."
		}
		return ""
	}
	for _, n := range k.Needs {
		if !has(n) {
			return "Say which column holds: " + fieldLabel(n) + "."
		}
	}
	return ""
}

// line is a file's row, read.
type line struct {
	Values     map[string]string
	Problem    string
	Said       learnt
	Step       string
	On         *time.Time
	Attendance string
}

func (l line) fullName() string {
	return strings.Join(strings.Fields(first(l.Values["name"], l.Values["first"]+" "+l.Values["last"])), " ")
}

var dayForms = []string{"2006-01-02", "2/1/2006", "2-1-2006", "2.1.2006", "2 Jan 2006", "2-Jan-2006", "2 January 2006", "Jan 2, 2006", "January 2, 2006", "2/1/06"}

// dayFrom reads a day as spreadsheets write it. A day written in numbers is
// day first, then month.
func dayFrom(text string) (time.Time, bool) {
	text = strings.TrimSpace(text)
	if n, err := strconv.ParseFloat(text, 64); err == nil && n > 20000 && n < 80000 {
		return time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(n)), true
	}
	for _, try := range []string{text, strings.TrimRight(strings.SplitN(text, "T", 2)[0], ","), beforeClock(text)} {
		for _, form := range dayForms {
			if d, err := time.Parse(form, try); err == nil {
				return d, true
			}
		}
	}
	return time.Time{}, false
}

var clockTail = regexp.MustCompile(`[,\s]+\d{1,2}:\d{2}.*$`)

func beforeClock(s string) string { return clockTail.ReplaceAllString(s, "") }

// stepWord reads an onboarding status in the words people write.
func stepWord(text string) string {
	t := plainHead(text)
	for _, x := range confirmed {
		if t == x[0] || t == plainHead(x[1]) {
			return x[0]
		}
	}
	switch t {
	case "active", "activated", "yes", "signed in", "logged in":
		return "activated"
	case "enrolled", "course enrolled":
		return "enrolled"
	case "created", "account created", "inactive", "new":
		return "created"
	case "existing", "existing account", "already has an account":
		return "existing"
	case "invited", "invitation sent", "pending":
		return "invited"
	case "failed", "error", "unsuccessful":
		return "failed"
	}
	return ""
}

// read reads a row by its mapping. parts is whether the file writes percents
// as parts of one.
func (k kindOf) read(m map[string]int, cells []string, asOf time.Time, always string, parts bool) line {
	l := line{Values: map[string]string{}}
	for key, i := range m {
		if i < len(cells) {
			l.Values[key] = strings.TrimSpace(cells[i])
		}
	}
	wrong := func(format string, args ...any) {
		if l.Problem == "" {
			l.Problem = cut(fmt.Sprintf(format, args...), 300)
		}
	}
	past := func(key string) *time.Time {
		text := l.Values[key]
		if text == "" || !slices.Contains(k.Has, key) {
			return nil
		}
		d, ok := dayFrom(text)
		if !ok {
			wrong("%s: “%s” is not a day.", fieldLabel(key), cut(text, 40))
			return nil
		}
		if d.After(asOf) {
			wrong("%s is later than the day the file was true.", fieldLabel(key))
			return nil
		}
		return &d
	}
	number := func(key string) *float64 {
		text := strings.TrimSpace(strings.TrimSuffix(l.Values[key], "%"))
		if text == "" || text == "-" || !slices.Contains(k.Has, key) {
			return nil
		}
		n, err := strconv.ParseFloat(strings.ReplaceAll(text, ",", "."), 64)
		if err != nil {
			wrong("%s: “%s” is not a number.", fieldLabel(key), cut(text, 40))
			return nil
		}
		if parts && key == "percent" {
			n *= 100
		}
		if n < 0 || n > 100 {
			wrong("%s is not between 0 and 100.", fieldLabel(key))
			return nil
		}
		return &n
	}
	l.Said.Started, l.Said.Active, l.Said.Completed, l.Said.Certified = past("started"), past("active"), past("completed"), past("certified")
	if n := number("percent"); n != nil {
		whole := int(*n + 0.5)
		l.Said.Percent = &whole
	}
	l.Said.Score = number("score")
	if slices.Contains(k.Has, "certificate") {
		l.Said.Certificate = cut(l.Values["certificate"], 80)
	}
	for _, n := range k.Needs {
		if k.Key != "registrations" && l.Values[n] == "" {
			wrong("%s is empty.", fieldLabel(n))
		}
	}
	switch k.Key {
	case "onboarding":
		l.On = past("on")
		if l.Step = always; l.Step == "" {
			if l.Step = stepWord(l.Values["step"]); l.Step == "" {
				wrong("The onboarding status “%s” is not one Edify knows.", cut(l.Values["step"], 40))
			}
		}
	case "attendance":
		switch plainHead(l.Values["attendance"]) {
		case "", "yes", "present", "attended", "1", "true", "p":
			l.Attendance = "present"
		case "partial", "part", "part of it", "late":
			l.Attendance = "partial"
		case "no", "absent", "0", "false", "did not attend", "a":
			l.Attendance = "absent"
		default:
			wrong("The attendance “%s” is not one Edify knows.", cut(l.Values["attendance"], 40))
		}
	case "registrations":
		if len([]rune(l.fullName())) < 3 {
			wrong("The teacher's name is missing.")
		}
		if l.Values["email"] == "" && l.Values["phone"] == "" {
			wrong("Give an email address or a telephone number.")
		}
	}
	return l
}

// partsOfOne is whether a column of percents is written as parts of one, as
// a spreadsheet keeps them.
func partsOfOne(m map[string]int, rows [][]string) bool {
	i, ok := m["percent"]
	if !ok {
		return false
	}
	some := false
	for _, r := range rows {
		if i >= len(r) {
			continue
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(r[i]), 64)
		if err != nil {
			continue
		}
		if n > 1 {
			return false
		}
		some = some || n > 0 && n < 1
	}
	return some
}

type upload struct {
	ID, Kind, Country, CountryName, Code  string
	Cohort, CohortName, Meeting, MeetName string
	AsOf                                  time.Time
	File, Stored                          string
	Headers                               []string
	Mapping                               json.RawMessage
	State, By                             string
	At                                    time.Time
	AppliedBy                             string
	AppliedAt                             *time.Time
}

const uploadSQL = `SELECT u.id::text, u.kind, u.country_id::text, c.name, c.code, COALESCE(u.cohort_id::text, ''), COALESCE(k.name || ', ' || h.name, ''), COALESCE(u.meeting_id::text, ''), COALESCE(m.title, ''), u.as_of, u.file_name, u.stored_name, u.headers, u.mapping, u.state, COALESCE((SELECT x.name FROM "user" x WHERE x.id = u.by_user_id), ''), u.at, COALESCE((SELECT x.name FROM "user" x WHERE x.id = u.applied_by), ''), u.applied_at
 FROM teacher_learning.upload u JOIN country_registry.country c ON c.id = u.country_id LEFT JOIN teacher_learning.cohort h ON h.id = u.cohort_id LEFT JOIN teacher_learning.course k ON k.id = h.course_id LEFT JOIN org_structure.online_session m ON m.id = u.meeting_id WHERE `

// mapped is a file's columns, and a word said once for every row.
type mapped struct {
	Columns map[string]int `json:"columns"`
	Always  string         `json:"always,omitempty"`
}

func (u upload) mapped() mapped {
	out := mapped{Columns: map[string]int{}}
	// It was written by this package; one that reads as nothing is asked for
	// again.
	if json.Unmarshal(u.Mapping, &out) != nil || out.Columns == nil {
		out.Columns = map[string]int{}
	}
	return out
}

func (u upload) kind() kindOf { k, _ := kindNamed(u.Kind); return k }

var (
	uploadStates = map[string][2]string{"mapping": {"Columns to match", "warning"}, "checking": {"To check and apply", "warning"}, "applied": {"Applied", "success"}, "discarded": {"Discarded", "neutral"}}
	rowStates    = desk.Choices{{"matched", "Matched"}, {"new", "New registration"}, {"unsure", "Who is this?"}, {"unmatched", "Not found"}, {"repeated", "Repeated"}, {"wrong", "Something is wrong"}, {"left", "Left out"}, {"applied", "Applied"}, {"older", "Older than what is known"}}
	rowTones     = map[string]string{"matched": "success", "new": "success", "applied": "success", "unsure": "warning", "unmatched": "warning", "repeated": "neutral", "left": "neutral", "older": "neutral", "wrong": "danger"}
)

func (v *view) uploadsPage(rest []string) (*screensv1.GetPageResponse, error) {
	if !v.runs() {
		return nil, gone()
	}
	if len(rest) == 1 {
		return v.upload(rest[0])
	}
	kind := v.filter("kind", "Kind", "Every kind", kindChoices())
	w := where{}
	w.and("u.country_id::text = ANY(%s)", ids(v.places))
	if kind.Value != "" {
		w.and("u.kind = %s", kind.Value)
	}
	type item struct {
		ID, Kind, Country, For, File, State, By string
		AsOf, At                                time.Time
		Rows, Applied                           int
	}
	list, pager, total, err := window[item](v, "reading the uploads", "uploads_page", `u.id::text, u.kind, c.name, COALESCE(k.name || ', ' || h.name, m.title, ''), u.file_name, u.state, COALESCE((SELECT x.name FROM "user" x WHERE x.id = u.by_user_id), ''), u.as_of, u.at, (SELECT count(*) FROM teacher_learning.upload_row r WHERE r.upload_id = u.id)::int, (SELECT count(*) FROM teacher_learning.upload_row r WHERE r.upload_id = u.id AND r.state = 'applied')::int`,
		`teacher_learning.upload u JOIN country_registry.country c ON c.id = u.country_id LEFT JOIN teacher_learning.cohort h ON h.id = u.cohort_id LEFT JOIN teacher_learning.course k ON k.id = h.course_id LEFT JOIN org_structure.online_session m ON m.id = u.meeting_id`, w, "u.at DESC, u.id")
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		k, _ := kindNamed(x.Kind)
		st := uploadStates[x.State]
		rows = append(rows, regional.RowOf(regional.Link(x.File, Root+"/uploads/"+x.ID), regional.Cell(k.Label), regional.Cell(x.Country), regional.Cell(regional.OrNone(x.For)), regional.Cell(day(&x.AsOf)), regional.Cell(regional.When(&x.At)), regional.Cell(x.By), regional.Cell(regional.Count(x.Rows)), regional.Cell(regional.Count(x.Applied)), regional.Badge(st[0], st[1])))
	}
	templates := []*screensv1.PageLink{}
	for _, k := range uploadKinds {
		templates = append(templates, &screensv1.PageLink{Text: k.Label, Href: Root + "/uploads/template?kind=" + k.Key})
	}
	h := v.header("Learning Uploads", "Registrations, TalentLMS onboarding, progress, results and attendance from a file. Nothing changes until you check the file and apply it.", desk.Button("Upload a file", Root+"/uploads/new", true))
	h.BackLabel, h.BackHref = "Learning Progress", v.at("/registrations", "tab", "progress")
	return answer(h, v.filters(kind), tableOf("Files sent", "No file has been sent.", pager, total, cols("File", "Kind", "Country", "For", "True on", "Sent", "By", "#Rows", "#Applied", "State"), rows),
		&screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "Templates", Subtitle: "A file from TalentLMS works too: you say which column is which.", Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: templates}}}}}}}), nil
}

func (v *view) upload(id string) (*screensv1.GetPageResponse, error) {
	list, err := rowsOf[upload](v.ctx, v.s.DB, "reading an upload", uploadSQL+`u.id::text = $1 AND u.country_id::text = ANY($2)`, id, ids(v.places))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, gone()
	}
	u := list[0]
	k, m := u.kind(), u.mapped()
	type line struct {
		State string
		N     int
	}
	tallied, err := rowsOf[line](v.ctx, v.s.DB, "counting an upload's rows", `SELECT state, count(*)::int FROM teacher_learning.upload_row WHERE upload_id::text = $1 GROUP BY 1`, u.ID)
	if err != nil {
		return nil, err
	}
	n, all := map[string]int{}, 0
	for _, x := range tallied {
		n[x.State], all = x.N, all+x.N
	}
	base := Root + "/uploads/" + u.ID
	h := v.header(k.Label+": "+u.File, "")
	h.BackLabel, h.BackHref = "Learning Uploads", v.at("/uploads")
	st := uploadStates[u.State]
	h.Badges = []*screensv1.PageBadge{{Text: st[0], Tone: st[1]}}
	open := u.State == "mapping" || u.State == "checking"
	good := n["matched"] + n["new"]
	switch u.State {
	case "mapping":
		h.Description = "Say which column is which. Nothing has changed yet."
	case "checking":
		h.Description = "Check the rows, put right what you can, then apply. Nothing has changed yet."
		if good > 0 {
			h.Actions = append(h.Actions, desk.Button("Apply "+regional.Plural(good, "row", "rows"), base+"/apply", true))
		}
	case "applied":
		h.Description = "What this file changed, and what it could not."
	}
	if open {
		h.Actions = append(h.Actions, desk.Button("Match the columns", base+"/columns", u.State == "mapping"), desk.Button("Discard", base+"/discard", false))
	}
	about := facts("The file", "Country", u.CountryName, "Cohort", u.CohortName, "Meeting", u.MeetName, "True on", day(&u.AsOf), "Sent", regional.When(&u.At)+" by "+u.By, "Applied", func() string {
		if u.AppliedAt == nil {
			return ""
		}
		return regional.When(u.AppliedAt) + " by " + u.AppliedBy
	}())
	files := &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: "Download the file as it was sent", Href: Root + "/uploads/file/" + u.ID}}}}}}}}}
	matched := []*screensv1.PageRow{}
	for i, head := range u.Headers {
		for key, at := range m.Columns {
			if at == i {
				matched = append(matched, regional.RowOf(regional.Cell(head), regional.Cell(fieldLabel(key))))
			}
		}
	}
	at := func(state string) string { return base + "?state=" + state }
	strip := regional.Strip("", regional.MetricOf("Rows", regional.Count(all), "", base), regional.MetricOf("Ready", regional.Count(good), "", at("matched")), regional.MetricOf("Need you", regional.Count(n["unsure"]+n["unmatched"]+n["wrong"]), "", at("need")), regional.MetricOf("Repeated or left out", regional.Count(n["repeated"]+n["left"]), "", at("repeated")))
	if u.State == "applied" {
		strip = regional.Strip("Reconciliation", regional.MetricOf("Rows", regional.Count(all), "", base), regional.MetricOf("Applied", regional.Count(n["applied"]), "", at("applied")), regional.MetricOf("Older than what was known", regional.Count(n["older"]), "Kept in the history only", at("older")), regional.MetricOf("Not found or not clear", regional.Count(n["unsure"]+n["unmatched"]), "", at("need")), regional.MetricOf("Wrong", regional.Count(n["wrong"]), "", at("wrong")), regional.MetricOf("Repeated or left out", regional.Count(n["repeated"]+n["left"]), "", at("repeated")))
	}
	state := v.filter("state", "Rows", "Every row", append(desk.Choices{{"need", "Need you"}}, rowStates...))
	w := where{}
	w.and("r.upload_id::text = %s", u.ID)
	switch state.Value {
	case "":
	case "need":
		w.and("r.state IN ('unsure', 'unmatched', 'wrong')")
	default:
		w.and("r.state = %s", state.Value)
	}
	type row struct {
		Line                                  int
		Cells                                 []string
		State, Problem, Teacher, Name, Number string
	}
	shown, pager, total, err := window[row](v, "reading an upload's rows", "rows_page", `r.line, r.cells, r.state, r.problem, COALESCE(t.id::text, ''), COALESCE(t.name, ''), COALESCE(t.number, '')`, `teacher_learning.upload_row r LEFT JOIN teacher_learning.teacher t ON t.id = r.teacher_id`, w, "r.line")
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	heads := []string{"#Line", "Who the file says", "Who it is in Edify"}
	keys := []string{}
	for _, key := range k.Has {
		if _, there := m.Columns[key]; there {
			keys, heads = append(keys, key), append(heads, fieldLabel(key))
		}
	}
	heads = append(heads, "Problem", "State")
	for _, x := range shown {
		value := func(key string) string {
			if i, there := m.Columns[key]; there && i < len(x.Cells) {
				return strings.TrimSpace(x.Cells[i])
			}
			return ""
		}
		said := []string{}
		for _, p := range []string{first(value("name"), strings.TrimSpace(value("first")+" "+value("last"))), value("email"), value("phone"), value("account"), value("number"), value("reference")} {
			if p != "" && !slices.Contains(said, p) {
				said = append(said, p)
			}
		}
		if len(said) == 0 {
			said = x.Cells
		}
		is := regional.Cell(regional.None)
		if x.Teacher != "" {
			is = regional.Link(x.Name+" ("+x.Number+")", Root+"/teachers/"+x.Teacher)
		}
		cells := []*screensv1.PageCell{regional.Cell(strconv.Itoa(x.Line)), regional.Cell(cut(strings.Join(said, ", "), 160)), is}
		for _, key := range keys {
			cells = append(cells, regional.Cell(regional.OrNone(cut(value(key), 80))))
		}
		label := rowStates.Label(x.State)
		if x.State == "waiting" {
			label = "Waiting"
		}
		r := regional.RowOf(append(cells, regional.Cell(regional.OrNone(x.Problem)), regional.Badge(label, first(rowTones[x.State], "neutral")))...)
		if u.State == "checking" && x.State != "repeated" {
			desk.Act(r, desk.Menu("Put right", base+"/rows/"+strconv.Itoa(x.Line)))
		}
		rows = append(rows, r)
	}
	var missing *screensv1.PageBlock
	if u.State == "applied" && u.Cohort != "" && u.Kind != "registrations" {
		if missing, err = v.unnamed(u); err != nil {
			return nil, err
		}
	}
	return answer(h, strip, v.filters(state), tableOf("Rows", "No row here.", pager, total, cols(heads...), rows), missing, about, regional.Table("Columns", "No column is matched yet.", cols("In the file", "Read as"), matched), files), nil
}

// unnamed are the teachers of the cohort the file said nothing about.
func (v *view) unnamed(u upload) (*screensv1.PageBlock, error) {
	type person struct {
		ID, Name, Number string
		AsOf             *time.Time
	}
	list, err := rowsOf[person](v.ctx, v.s.DB, "reading who a file left out", `SELECT t.id::text, t.name, t.number, a.progress_as_of::timestamptz FROM teacher_learning.application a JOIN teacher_learning.teacher t ON t.id = a.teacher_id WHERE a.cohort_id::text = $1 AND a.country_id::text = $2 AND a.status = 'approved' AND NOT EXISTS (SELECT 1 FROM teacher_learning.upload_row r WHERE r.upload_id::text = $3 AND r.teacher_id = t.id AND r.state IN ('applied', 'older')) ORDER BY lower(t.name), t.id`, u.Cohort, u.Country, u.ID)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Link(x.Name, Root+"/teachers/"+x.ID), regional.Cell(x.Number), regional.Cell(day(x.AsOf))))
	}
	return regional.Paged("On the cohort, not in the file", "The file names everybody on the cohort.", cols("Teacher", "Teacher ID", "Last progress report"), rows, v.query, "missing_page"), nil
}

func (s *Service) uploadRoutes() []desk.Route {
	u := Root + "/uploads/" + uuidPart
	return []desk.Route{
		{Path: Root + "/uploads/new", Drawer: s.newUploadForm, Save: s.saveNewUpload},
		{Path: u + "/columns", Drawer: s.columnsForm, Save: s.saveColumns},
		{Path: u + `/rows/(\d{1,6})`, Drawer: s.rowForm, Save: s.saveRow},
		{Path: u + "/apply", Drawer: s.applyForm, Save: s.saveApply},
		{Path: u + "/discard", Drawer: desk.Confirm("Discard this file", "", "Nothing of it is applied. The file stays in the list as discarded.", "Discard"), Save: s.saveDiscard},
	}
}

func (s *Service) newUploadForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	kind := c.Query.Get("kind")
	if _, known := kindNamed(kind); !known {
		kind = ""
	}
	if s.Files == nil {
		return nil, desk.Refuse("Files cannot be kept here yet.")
	}
	d := desk.Day("as_of", "True on", c.Today().Format(time.DateOnly), true, "The day TalentLMS, or the list, showed this. It is kept apart from the day you upload it.")
	d.GetField().MaxDate = c.Today().Format(time.DateOnly)
	out := []*desk.Item{}
	if meeting := c.Query.Get("meeting"); meeting != "" && s.Meetings != nil {
		x, _, err := s.Meetings.Open(c, meeting, false)
		if err != nil {
			return nil, err
		}
		kind = "attendance"
		out = append(out, hidden("kind", kind), hidden("meeting", x.ID), desk.Facts("Meeting", x.Title))
	} else {
		sort := slices.DeleteFunc(kindChoices(), func(k [2]string) bool { return k[0] == "attendance" })
		out = append(out, desk.Select("kind", "What the file holds", kind, true, sort.Options("Choose")), desk.Note("Attendance is uploaded from the meeting's own page.", "info"))
	}
	country := m[0].ID
	for _, p := range m {
		if p.Code == strings.ToUpper(c.Query.Get("country")) {
			country = p.ID
		}
	}
	out = append(out, desk.Select("country", "Country", country, true, named(m).Options("")))
	if kind != "attendance" {
		cohorts, err := openCohorts(c, m)
		if err != nil {
			return nil, err
		}
		out = append(out, desk.Select("cohort", "Course and cohort", c.Query.Get("cohort"), true, cohorts.Options("Choose a cohort")))
		always := desk.Select("always", "What the file confirms", "", false, confirmed.Options("As its status column says"))
		always.GetField().ShowWhen = []*screensv1.DrawerCondition{{Field: "kind", Values: []string{"onboarding"}}}
		out = append(out, always)
	}
	out = append(out, d, desk.Field(&desk.F{Kind: "file", Name: "file", Label: "File", Required: true, Help: "Excel (.xlsx) or CSV with a heading row, up to " + strconv.Itoa(mostLines) + " rows. A day written in numbers is read day first."}))
	if kind != "" {
		out = append(out, desk.Link("Download the template", Root+"/uploads/template?kind="+kind))
	}
	return desk.Form("Upload a file", "", "Upload and check", out...), nil
}

const mostLines = 5000

func (s *Service) saveNewUpload(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	_, m, err := s.runner(c)
	if err != nil {
		return none, err
	}
	v := c.Values
	k, known := kindNamed(v.Text("kind"))
	country := v.Text("country")
	if !known || !in(m, country) {
		return none, desk.Refuse("Choose what the file holds, and its country.")
	}
	asOf, ok := desk.ISODay(v.Text("as_of"))
	if !ok || asOf.After(c.Today()) {
		return none, desk.Refuse("Choose the day the file was true.")
	}
	if s.Files == nil {
		return none, desk.Refuse("Files cannot be kept here yet.")
	}
	var cohort, meeting *string
	if k.Key == "attendance" {
		if s.Meetings == nil {
			return none, desk.Refuse("Meetings are not open here.")
		}
		x, countries, err := s.Meetings.Open(c, v.Text("meeting"), false)
		if err != nil {
			return none, err
		}
		if !slices.Contains(orgstructure.IDs(countries), country) {
			return none, desk.Refuse("The meeting is not for that country.")
		}
		meeting = &x.ID
	} else {
		cohorts, err := openCohorts(c, []place{{Country: countryRef(country)}})
		if err != nil {
			return none, err
		}
		id := v.Text("cohort")
		if !cohorts.Has(id) {
			return none, desk.Refuse("Choose a cohort of that country.")
		}
		cohort = &id
	}
	always := v.Text("always")
	if always != "" && (k.Key != "onboarding" || !confirmed.Has(always)) {
		return none, desk.Refuse("Choose what the file confirms from the list.")
	}
	file, err := importbatch.Read(c, s.Files, "file", "Choose the file to upload.")
	if err != nil {
		return none, err
	}
	var headers []string
	type held struct {
		Line  int      `json:"line"`
		Cells []string `json:"cells"`
	}
	rows := []held{}
	for i, r := range file.Records {
		cells := make([]string, len(r))
		blank := true
		for j, x := range r {
			cells[j] = cut(strings.ToValidUTF8(strings.ReplaceAll(strings.TrimSpace(x), "\x00", ""), ""), 500)
			blank = blank && cells[j] == ""
		}
		switch {
		case blank:
		case headers == nil:
			headers = cells
		default:
			rows = append(rows, held{i + 1, cells})
		}
	}
	if len(rows) == 0 {
		return none, desk.Refuse("The file holds no rows under a heading row.")
	}
	if len(rows) > mostLines {
		return none, desk.Refuse("The file has more than %d rows. Split it and upload each part.", mostLines)
	}
	sum := sha256.Sum256(file.Body)
	digest := hex.EncodeToString(sum[:])
	if was, err := c.One(`SELECT true FROM teacher_learning.upload WHERE kind = $1 AND country_id::text = $2 AND digest = $3 AND as_of = $4 AND state = 'applied'`, []any{k.Key, country, digest, asOf}, new(bool)); err != nil {
		return none, err
	} else if was {
		return none, desk.Refuse("This very file was applied already.")
	}
	columns := k.guess(headers)
	if always != "" {
		delete(columns, "step")
	}
	mapping, err := json.Marshal(mapped{Columns: columns, Always: always})
	if err != nil {
		return none, err
	}
	stored := digest[:32] + "-" + strconv.FormatInt(c.Now.UnixNano(), 36) + strings.ToLower(path.Ext(file.Name))
	if err := s.Files.Put(c, FileNamespace, stored, file.Body, "application/octet-stream"); err != nil {
		return none, fail("keeping a sent file", err)
	}
	c.IfUndone(func(ctx context.Context) {
		if err := s.Files.Delete(ctx, FileNamespace, stored); err != nil {
			c.Logger().WarnContext(ctx, "a sent file was not removed", "error", err.Error())
		}
	})
	var id string
	if _, err := c.One(`INSERT INTO teacher_learning.upload (kind, country_id, cohort_id, meeting_id, as_of, file_name, stored_name, digest, headers, mapping, by_user_id, at) VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id::text`,
		[]any{k.Key, country, cohort, meeting, asOf, cut(file.Name, 255), stored, digest, headers, mapping, c.Person.UserID, c.Now}, &id); err != nil {
		return none, err
	}
	body, err := json.Marshal(rows)
	if err != nil {
		return none, err
	}
	if _, err := c.Exec(`INSERT INTO teacher_learning.upload_row (upload_id, line, cells) SELECT $1::uuid, x.line, ARRAY(SELECT jsonb_array_elements_text(x.cells)) FROM jsonb_to_recordset($2::jsonb) AS x(line int, cells jsonb)`, id, body); err != nil {
		return none, err
	}
	if err := c.Audit("teacher_learning.file_uploaded", "TeacherUpload", id, map[string]any{"kind": k.Key, "file": file.Name, "rows": len(rows), "digest": digest}); err != nil {
		return none, err
	}
	message := "The file is read. Check it, then apply it."
	if words := k.lacks(columns); words != "" {
		message = "The file is read. " + words
	} else if err := s.match(c, id); err != nil {
		return none, err
	}
	return desk.Answer{Message: message, Redirect: Root + "/uploads/" + id}, nil
}

// oneUpload is a file of a country the person runs that is not applied yet.
func (s *Service) oneUpload(c *desk.Call, id string, lock bool) (upload, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return upload{}, err
	}
	sql := uploadSQL + `u.id::text = $1 AND u.country_id::text = ANY($2)`
	if lock {
		sql += ` FOR UPDATE OF u`
	}
	list, err := desk.Rows[upload](c, sql, id, ids(m))
	if err != nil {
		return upload{}, err
	}
	if len(list) == 0 || list[0].State != "mapping" && list[0].State != "checking" {
		return upload{}, desk.Refuse("This file is applied or discarded already.")
	}
	return list[0], nil
}

func (s *Service) columnsForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	u, err := s.oneUpload(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	var sample []string
	if _, err := c.One(`SELECT cells FROM teacher_learning.upload_row WHERE upload_id = $1::uuid ORDER BY line LIMIT 1`, []any{u.ID}, &sample); err != nil {
		return nil, err
	}
	columns := desk.Choices{}
	for i, h := range u.Headers {
		label := first(h, "Column "+strconv.Itoa(i+1))
		if i < len(sample) && sample[i] != "" {
			label += " (such as " + cut(sample[i], 30) + ")"
		}
		columns = append(columns, [2]string{strconv.Itoa(i), label})
	}
	k, m := u.kind(), u.mapped()
	out := []*desk.Item{desk.Heading("Who the row is about")}
	ask := func(key string) {
		now := ""
		if i, there := m.Columns[key]; there {
			now = strconv.Itoa(i)
		}
		out = append(out, desk.Select("c_"+key, fieldLabel(key), now, slices.Contains(k.Needs, key) && key != "name", columns.Options("Not in the file")))
	}
	for _, key := range whoFields {
		if k.Key != "registrations" || !slices.Contains([]string{"number", "reference"}, key) {
			ask(key)
		}
	}
	if len(k.Has) > 0 {
		out = append(out, desk.Heading("What it says"))
		for _, key := range k.Has {
			ask(key)
		}
	}
	return desk.Form("Match the columns", u.File, "Match", append(out, desk.Note("A name alone never matches a teacher: Edify offers who it may be, and you choose.", "info"))...), nil
}

func (s *Service) saveColumns(c *desk.Call) (desk.Answer, error) {
	u, err := s.oneUpload(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	k, m := u.kind(), u.mapped()
	m.Columns = map[string]int{}
	for _, f := range fields {
		if i, err := strconv.Atoi(c.Values.Text("c_" + f.Key)); err == nil && i >= 0 && i < len(u.Headers) {
			for other, at := range m.Columns {
				if at == i {
					return desk.Answer{}, desk.Refuse("One column cannot be both %s and %s.", fieldLabel(other), f.Label)
				}
			}
			m.Columns[f.Key] = i
		}
	}
	if words := k.lacks(m.Columns); words != "" {
		return desk.Answer{}, desk.Refuse("%s", words)
	}
	if k.Key == "onboarding" && m.Always == "" {
		if _, there := m.Columns["step"]; !there {
			return desk.Answer{}, desk.Refuse("Say which column holds: %s.", fieldLabel("step"))
		}
	}
	mapping, err := json.Marshal(m)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE teacher_learning.upload SET mapping = $2 WHERE id = $1::uuid`, u.ID, mapping); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Matched. Check the rows, then apply."}, s.match(c, u.ID)
}

// known is a teacher a file's row may be about.
type known struct {
	ID, Number, Name, Email, Phone, Whatsapp, Account string
	Application, Reference, Status, Onboarding        string
	Completed                                         bool
	AsOf                                              *time.Time
}

// people indexes a country's teachers by everything that is theirs alone.
type people struct {
	by    map[string][]known
	names map[string][]known
}

func (p *people) add(k known) {
	for kind, value := range map[string]string{"number": strings.ToLower(k.Number), "reference": strings.ToLower(k.Reference), "account": strings.ToLower(k.Account), "email": k.Email, "phone": k.Phone, "phone ": k.Whatsapp} {
		if value != "" && !(kind == "phone " && k.Whatsapp == k.Phone) {
			key := strings.TrimSpace(kind) + ":" + value
			p.by[key] = append(p.by[key], k)
		}
	}
	name := nameKey(k.Name)
	p.names[name] = append(p.names[name], k)
}

// nameKey is a name's words in order, so that "Okello Grace" may be Grace
// Okello.
func nameKey(name string) string {
	words := strings.Fields(plainHead(name))
	slices.Sort(words)
	return strings.Join(words, " ")
}

// find says who a row is about, or who it may be. Anything that is a
// teacher's alone settles it; two that disagree, or a name, never do.
func (p people) find(l line, dial string) (known, []known, string) {
	var found *known
	for _, key := range []string{"number", "reference", "account", "email", "phone"} {
		value := strings.ToLower(l.Values[key])
		if value == "" {
			continue
		}
		if key == "phone" {
			clean, ok := meetings.Phone(value, dial)
			if !ok {
				continue
			}
			value = clean
		}
		hits := p.by[key+":"+value]
		if key == "account" && len(hits) == 0 {
			// TalentLMS signs many people in by their email address.
			hits = p.by["email:"+value]
		}
		if len(hits) > 1 && found == nil {
			return known{}, hits, "More than one teacher has this " + strings.ToLower(fieldLabel(key)) + "."
		}
		if len(hits) == 0 {
			continue
		}
		if found != nil && !slices.ContainsFunc(hits, func(k known) bool { return k.ID == found.ID }) {
			return known{}, append([]known{*found}, hits...), "The row's details belong to different teachers."
		}
		if found == nil {
			found = &hits[0]
		}
	}
	if found != nil {
		return *found, nil, ""
	}
	if alike := p.names[nameKey(l.fullName())]; l.fullName() != "" && len(alike) > 0 {
		return known{}, alike, "Only the name is the same."
	}
	return known{}, nil, ""
}

// match reads every row again and says who each is about. What somebody
// settled by hand stays as they settled it.
func (s *Service) match(c *desk.Call, id string) error {
	list, err := desk.Rows[upload](c, uploadSQL+`u.id::text = $1`, id)
	if err != nil || len(list) == 0 {
		return err
	}
	u := list[0]
	k, m := u.kind(), u.mapped()
	type row struct {
		Line                    int
		Cells                   []string
		State, Teacher, Settled string
	}
	rows, err := desk.Rows[row](c, `SELECT line, cells, state, COALESCE(teacher_id::text, ''), COALESCE(settled_by, '') FROM teacher_learning.upload_row WHERE upload_id = $1::uuid ORDER BY line`, u.ID)
	if err != nil {
		return err
	}
	all, err := desk.Rows[known](c, `SELECT t.id::text, t.number, t.name, t.email, t.phone, t.whatsapp, t.account_ref, COALESCE(a.id::text, ''), COALESCE(a.reference, ''), COALESCE(a.status, ''), COALESCE(a.onboarding, ''), a.completed_on IS NOT NULL, a.progress_as_of::timestamptz FROM teacher_learning.teacher t LEFT JOIN teacher_learning.application a ON a.teacher_id = t.id AND a.cohort_id::text = $2 WHERE t.country_id::text = $1 AND t.merged_into IS NULL ORDER BY t.id`, u.Country, u.Cohort)
	if err != nil {
		return err
	}
	p, one := people{map[string][]known{}, map[string][]known{}}, map[string]known{}
	for _, x := range all {
		p.add(x)
		one[x.ID] = x
	}
	cells := make([][]string, len(rows))
	for i, r := range rows {
		cells[i] = r.Cells
	}
	parts, dial := partsOfOne(m.Columns, cells), dialOf(u.Code)
	type said struct {
		Line        int      `json:"line"`
		State       string   `json:"state"`
		Problem     string   `json:"problem"`
		Teacher     *string  `json:"teacher"`
		Application *string  `json:"application"`
		Likely      []string `json:"likely"`
	}
	out, seen := make([]said, 0, len(rows)), map[string]int{}
	for _, r := range rows {
		l := k.read(m.Columns, r.Cells, u.AsOf, m.Always, parts)
		x := said{Line: r.Line, State: "matched", Likely: []string{}}
		who, likely, doubt := p.find(l, dial)
		switch {
		case r.State == "left" && r.Settled != "":
			x.State, x.Problem = "left", "Left out."
			out = append(out, x)
			continue
		case r.Settled != "" && r.Teacher != "":
			who, likely = one[r.Teacher], nil
		}
		key := who.ID
		switch {
		case l.Problem != "":
			x.State, x.Problem = "wrong", l.Problem
		case len(likely) > 0 && !(k.Key == "registrations" && doubt == "Only the name is the same."):
			x.State, x.Problem = "unsure", doubt
			for _, y := range likely {
				if len(x.Likely) < 10 && !slices.Contains(x.Likely, y.ID) {
					x.Likely = append(x.Likely, y.ID)
				}
			}
		case who.ID == "" && k.Key == "registrations":
			x.State = "new"
			key = strings.ToLower(first(l.Values["email"], l.Values["phone"]))
			if l.Values["school_code"] == "" && l.Values["district"] == "" {
				x.State, x.Problem = "wrong", "Give the school's code, or its district."
			}
		case who.ID == "":
			x.State, x.Problem = "unmatched", "No teacher of "+u.CountryName+" has these details."
		case k.Key == "registrations":
			if who.Application != "" {
				x.State, x.Problem = "repeated", "Registered on this cohort already."
			} else {
				x.State = "new"
			}
		case k.Key == "attendance":
		case who.Application == "":
			x.State, x.Problem = "unmatched", "Not on this cohort."
		case who.Status != "approved":
			x.State, x.Problem = "wrong", "Their registration is not approved: "+strings.ToLower(statuses.Label(who.Status))+"."
		case l.Said.Certified != nil && l.Said.Completed == nil && !who.Completed:
			x.State, x.Problem = "wrong", "A certificate needs the day the course was completed."
		}
		if who.ID != "" && x.State != "unsure" {
			x.Teacher = &who.ID
			if who.Application != "" {
				x.Application = &who.Application
			}
		}
		if x.State == "matched" || x.State == "new" {
			if at, twice := seen[key]; twice {
				x.State, x.Problem = "repeated", "The same teacher is on line "+strconv.Itoa(at)+"."
			} else {
				seen[key] = r.Line
			}
		}
		out = append(out, x)
	}
	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	if _, err := c.Exec(`UPDATE teacher_learning.upload_row r SET state = x.state, problem = x.problem, teacher_id = x.teacher, application_id = x.application, likely = ARRAY(SELECT jsonb_array_elements_text(x.likely)::uuid) FROM jsonb_to_recordset($2::jsonb) AS x(line int, state text, problem text, teacher uuid, application uuid, likely jsonb) WHERE r.upload_id = $1::uuid AND r.line = x.line`, u.ID, body); err != nil {
		return err
	}
	_, err = c.Exec(`UPDATE teacher_learning.upload SET state = 'checking' WHERE id = $1::uuid`, u.ID)
	return err
}

func (s *Service) rowForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	u, err := s.oneUpload(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	var cells, likely []string
	var problem, teacher string
	if found, err := c.One(`SELECT cells, likely::text[], problem, COALESCE(teacher_id::text, '') FROM teacher_learning.upload_row WHERE upload_id = $1::uuid AND line = $2::int`, []any{u.ID, c.Args[1]}, &cells, &likely, &problem, &teacher); err != nil {
		return nil, err
	} else if !found {
		return nil, desk.Refuse("This row is not here any more.")
	}
	k, m := u.kind(), u.mapped()
	who := desk.Choices{}
	if len(likely) > 0 || teacher != "" {
		if who, err = c.Pairs(`SELECT t.id::text, t.name || ' (' || t.number || ')' || COALESCE(', ' || COALESCE(s.name, p.name), '') || CASE WHEN t.email <> '' THEN ', ' || t.email ELSE '' END FROM `+teacherFrom+` WHERE t.id::text = ANY($1) ORDER BY t.name`, append(likely, teacher)); err != nil {
			return nil, err
		}
	}
	out := []*desk.Item{}
	if problem != "" {
		out = append(out, desk.Note(problem, "warning"))
	}
	if len(who) > 0 {
		out = append(out, desk.Select("teacher", "This is", teacher, false, who.Options("Somebody else")))
	}
	if k.Key != "registrations" {
		out = append(out, helped(desk.Input("text", "number", "Or their teacher ID", "", false), "From the teacher directory, such as UG-000123."))
	}
	out = append(out, desk.Heading("What the row says"))
	for _, f := range fields {
		if i, there := m.Columns[f.Key]; there {
			value := ""
			if i < len(cells) {
				value = cells[i]
			}
			out = append(out, desk.Input("text", "v_"+f.Key, f.Label, value, false))
		}
	}
	return desk.Form("Put right", "Line "+c.Args[1], "Save", append(out, desk.Tick("left", "Leave this row out", false, ""), desk.Note("The file as it was sent is kept beside this.", "info"))...), nil
}

func (s *Service) saveRow(c *desk.Call) (desk.Answer, error) {
	u, err := s.oneUpload(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	var cells []string
	if found, err := c.One(`SELECT cells FROM teacher_learning.upload_row WHERE upload_id = $1::uuid AND line = $2::int`, []any{u.ID, c.Args[1]}, &cells); err != nil {
		return desk.Answer{}, err
	} else if !found {
		return desk.Answer{}, desk.Refuse("This row is not here any more.")
	}
	for key, i := range u.mapped().Columns {
		if _, sent := c.Values["v_"+key]; !sent {
			continue
		}
		for len(cells) <= i {
			cells = append(cells, "")
		}
		cells[i] = cut(c.Values.Text("v_"+key), 500)
	}
	state, teacher := "waiting", c.Values.Text("teacher")
	if number := c.Values.Text("number"); number != "" {
		if found, err := c.One(`SELECT id::text FROM teacher_learning.teacher WHERE upper(number) = upper($1) AND country_id::text = $2 AND merged_into IS NULL`, []any{number, u.Country}, &teacher); err != nil {
			return desk.Answer{}, err
		} else if !found {
			return desk.Answer{}, desk.Refuse("No teacher of %s has the ID %s.", u.CountryName, cut(number, 30))
		}
	} else if teacher != "" {
		if found, err := c.One(`SELECT true FROM teacher_learning.teacher WHERE id::text = $1 AND country_id::text = $2 AND merged_into IS NULL`, []any{teacher, u.Country}, new(bool)); err != nil {
			return desk.Answer{}, err
		} else if !found {
			return desk.Answer{}, desk.Refuse("Choose the teacher from the list.")
		}
	}
	var who, by *string
	if teacher != "" {
		who, by = &teacher, &c.Person.UserID
	}
	if c.Values.On("left") {
		state, by = "left", &c.Person.UserID
	}
	if _, err := c.Exec(`UPDATE teacher_learning.upload_row SET cells = $3, state = $4, teacher_id = $5::uuid, settled_by = $6 WHERE upload_id = $1::uuid AND line = $2::int`, u.ID, c.Args[1], cells, state, who, by); err != nil {
		return desk.Answer{}, err
	}
	if err := s.match(c, u.ID); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Saved."}, c.Audit("teacher_learning.upload_row_settled", "TeacherUpload", u.ID, map[string]any{"line": c.Args[1], "left": state == "left"})
}

func (s *Service) applyForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	u, err := s.oneUpload(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	var good, rest int
	if _, err := c.One(`SELECT (count(*) FILTER (WHERE state IN ('matched', 'new')))::int, (count(*) FILTER (WHERE state IN ('unsure', 'unmatched', 'wrong')))::int FROM teacher_learning.upload_row WHERE upload_id = $1::uuid`, []any{u.ID}, &good, &rest); err != nil {
		return nil, err
	}
	if good == 0 {
		return nil, desk.Refuse("No row is ready to apply.")
	}
	out := []*desk.Item{desk.Facts("Rows to apply", strconv.Itoa(good), "True on", day(&u.AsOf))}
	if rest > 0 {
		out = append(out, desk.Note(regional.Plural(rest, "row still needs", "rows still need")+" you, and will not be applied. Put them right first, or upload them again later.", "warning"))
	}
	words := map[string]string{"registrations": "Each becomes a registration that waits for approval.", "completion": "The officer of each school is asked to look at the teaching on a visit they make anyway."}[u.Kind]
	if words != "" {
		out = append(out, desk.Note(words, "info"))
	}
	return desk.Form("Apply the file", u.File, "Apply", out...), nil
}

func (s *Service) saveApply(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	u, err := s.oneUpload(c, c.Args[0], true)
	if err != nil {
		return none, err
	}
	if u.State != "checking" {
		return none, desk.Refuse("Match the columns first.")
	}
	// Somebody may have approved, moved or joined teachers since it was read.
	if err := s.match(c, u.ID); err != nil {
		return none, err
	}
	k, m := u.kind(), u.mapped()
	type row struct {
		Line                 int
		Cells                []string
		State                string
		Teacher, Application string
	}
	rows, err := desk.Rows[row](c, `SELECT line, cells, state, COALESCE(teacher_id::text, ''), COALESCE(application_id::text, '') FROM teacher_learning.upload_row WHERE upload_id = $1::uuid ORDER BY line`, u.ID)
	if err != nil {
		return none, err
	}
	cells := make([][]string, len(rows))
	for i, r := range rows {
		cells[i] = r.Cells
	}
	parts := partsOfOne(m.Columns, cells)
	lines := map[int]line{}
	ready := slices.DeleteFunc(rows, func(r row) bool { return r.State != "matched" && r.State != "new" })
	for _, r := range ready {
		lines[r.Line] = k.read(m.Columns, r.Cells, u.AsOf, m.Always, parts)
	}
	if len(ready) == 0 {
		return none, desk.Refuse("No row is ready to apply.")
	}
	older := map[string]bool{}
	failed := map[int]string{}
	switch k.Key {
	case "registrations":
		districts, err := districtsOf(c, []place{{Country: countryRef(u.Country)}})
		if err != nil {
			return none, err
		}
		for _, r := range ready {
			err := c.Try(func() error { return s.registerLine(c, u, lines[r.Line], r.Teacher, districts) })
			if words, said := desk.Said(err); said {
				failed[r.Line] = words
			} else if err != nil {
				return none, err
			}
		}
	case "onboarding":
		list := []string{}
		of := map[string]line{}
		for _, r := range ready {
			list = append(list, r.Application)
			of[r.Application] = lines[r.Line]
		}
		who, cohorts, err := s.picked(c, list)
		if err != nil {
			return none, err
		}
		for _, a := range who {
			l := of[a.ID]
			// A file that knows less than somebody confirmed changes nothing.
			if stepRank[a.Onboarding] >= stepRank[l.Step] && l.Step != "correction" && l.Step != "failed" {
				older[a.ID] = true
				continue
			}
			on := u.AsOf
			if l.On != nil {
				on = *l.On
			}
			ref := cut(l.Values["account"], 120)
			err := c.Try(func() error { return s.step(c, a, cohorts[a.Cohort], l.Step, on, ref, "") })
			if words, said := desk.Said(err); said {
				for _, r := range ready {
					if r.Application == a.ID {
						failed[r.Line] = words
					}
				}
			} else if err != nil {
				return none, err
			}
		}
	case "attendance":
		if s.Meetings == nil {
			return none, desk.Refuse("Meetings are not open here.")
		}
		if err := s.attend(c, u, func(yield func(string, string)) {
			for _, r := range ready {
				yield(r.Teacher, lines[r.Line].Attendance)
			}
		}); err != nil {
			return none, err
		}
	default:
		list := []learnt{}
		for _, r := range ready {
			x := lines[r.Line].Said
			x.ID = r.Application
			list = append(list, x)
		}
		stale, err := desk.Column[string](c, `SELECT id::text FROM teacher_learning.application WHERE cohort_id::text = $1 AND country_id::text = $2 AND progress_as_of > $3`, u.Cohort, u.Country, u.AsOf)
		if err != nil {
			return none, err
		}
		for _, id := range stale {
			older[id] = true
		}
		if _, err := s.learn(c, list, u.AsOf, u.ID); err != nil {
			return none, err
		}
	}
	type ended struct {
		Line    int    `json:"line"`
		State   string `json:"state"`
		Problem string `json:"problem"`
	}
	ends, n := []ended{}, 0
	for _, r := range ready {
		switch {
		case failed[r.Line] != "":
			ends = append(ends, ended{r.Line, "wrong", cut(failed[r.Line], 300)})
		case older[r.Application]:
			ends = append(ends, ended{r.Line, "older", ""})
		default:
			ends = append(ends, ended{r.Line, "applied", ""})
			n++
		}
	}
	body, err := json.Marshal(ends)
	if err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE teacher_learning.upload_row r SET state = x.state, problem = x.problem FROM jsonb_to_recordset($2::jsonb) AS x(line int, state text, problem text) WHERE r.upload_id = $1::uuid AND r.line = x.line`, u.ID, body); err != nil {
		return none, err
	}
	if n == 0 && len(failed) == len(ready) {
		return none, desk.Refuse("No row could be applied: %s", ends[0].Problem)
	}
	if _, err := c.Exec(`UPDATE teacher_learning.upload SET state = 'applied', applied_by = $2, applied_at = $3 WHERE id = $1::uuid`, u.ID, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: regional.Plural(n, "row is", "rows are") + " applied. The report below says what became of each."}, c.Audit("teacher_learning.file_applied", "TeacherUpload", u.ID, map[string]any{"kind": u.Kind, "applied": n, "failed": len(failed), "older": len(ready) - n - len(failed), "as_of": u.AsOf.Format(time.DateOnly)})
}

// stepRank is how far each onboarding step is.
var stepRank = map[string]int{"awaiting": 0, "exported": 1, "correction": 1, "failed": 1, "created": 2, "existing": 2, "enrolled": 3, "invited": 4, "activated": 5}

func (s *Service) registerLine(c *desk.Call, u upload, l line, teacher string, districts desk.Choices) error {
	e := Entry{Cohort: u.Cohort, Country: u.Country, Source: "upload", Name: l.fullName(), Email: l.Values["email"], Phone: l.Values["phone"], Subjects: strings.FieldsFunc(l.Values["subjects"], func(r rune) bool { return r == ',' || r == ';' }), Language: l.Values["language"]}
	for _, d := range districts {
		if strings.EqualFold(d[1], l.Values["district"]) {
			e.District = d[0]
		}
	}
	if code := l.Values["school_code"]; code != "" {
		if found, err := c.One(`SELECT id FROM school WHERE school_id = $1 AND deleted_at IS NULL`, []any{code}, &e.School); err != nil {
			return err
		} else if !found {
			return desk.Refuse("No school has the code %s.", cut(code, 40))
		}
	} else if e.District == "" {
		return desk.Refuse("“%s” is not a district of %s.", cut(l.Values["district"], 60), u.CountryName)
	} else if name := l.Values["school"]; name != "" {
		e.Unlisted = &Unlisted{Name: name}
	}
	r, err := s.Register(c, e)
	if err == nil && r.Repeat {
		return desk.Refuse("Registered on this cohort already.")
	}
	return err
}

// attend marks a meeting's people from a file. Whoever came without an
// invitation is added; nobody is put on a course by coming.
func (s *Service) attend(c *desk.Call, u upload, each func(func(teacher, attendance string))) error {
	_, countries, err := s.Meetings.Open(c, u.Meeting, true)
	if err != nil {
		return err
	}
	here := slices.DeleteFunc(slices.Clone(countries), func(x orgstructure.Country) bool { return x.ID != u.Country })
	came, by := []string{}, map[string][]string{}
	each(func(teacher, attendance string) {
		if attendance != "absent" {
			came = append(came, teacher)
		}
		by[attendance] = append(by[attendance], teacher)
	})
	if err := s.Meetings.Came(c, u.Meeting, here, came); err != nil {
		return err
	}
	for _, state := range []string{"partial", "absent"} {
		if len(by[state]) == 0 {
			continue
		}
		people, err := desk.Column[string](c, `SELECT id::text FROM org_structure.meeting_person WHERE session_id = $1::uuid AND teacher_id::text = ANY($2) AND removed_at IS NULL`, u.Meeting, by[state])
		if err != nil {
			return err
		}
		if len(people) > 0 {
			if _, err := s.Meetings.Attend(c, u.Meeting, people, state); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) saveDiscard(c *desk.Call) (desk.Answer, error) {
	u, err := s.oneUpload(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE teacher_learning.upload SET state = 'discarded' WHERE id = $1::uuid`, u.ID); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Discarded.", Redirect: Root + "/uploads"}, c.Audit("teacher_learning.file_discarded", "TeacherUpload", u.ID, nil)
}

// template is an empty file of a kind, with its headings.
func (s *Service) template(ctx context.Context, p auth.Principal, q url.Values) (string, []byte, bool, error) {
	r, err := open(ctx, s.DB, p, s.today())
	if err != nil {
		return "", nil, true, err
	}
	k, known := kindNamed(q.Get("kind"))
	if len(r.managed()) == 0 || !known {
		return "", nil, true, gone()
	}
	sheet := workbook.Sheet{Title: k.Label}
	who := []string{"number", "reference", "email", "phone", "name"}
	if k.Key == "registrations" {
		who = []string{"name", "email", "phone"}
	}
	if k.Key == "onboarding" {
		who = append(who, "account")
	}
	for _, key := range append(who, k.Has...) {
		sheet.Headers = append(sheet.Headers, fieldLabel(key))
	}
	return sheetFile("template-"+k.Key, "xlsx", sheet)
}

// sentFile is a file as it was sent.
func (s *Service) sentFile(id string) detailpages.FileExport {
	return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
		r, err := open(ctx, s.DB, p, s.today())
		if err != nil {
			return "", nil, true, err
		}
		var name, stored string
		err = s.DB.QueryRow(ctx, `SELECT file_name, stored_name FROM teacher_learning.upload WHERE id::text = $1 AND country_id::text = ANY($2)`, id, ids(r.managed())).Scan(&name, &stored)
		if none(err) || err == nil && s.Files == nil {
			return "", nil, true, gone()
		}
		if err != nil {
			return "", nil, true, fail("reading a sent file", err)
		}
		body, err := s.Files.Get(ctx, FileNamespace, stored)
		return name, body, true, err
	}
}
