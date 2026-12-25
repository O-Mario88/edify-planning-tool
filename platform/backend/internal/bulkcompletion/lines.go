package bulkcompletion

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/importbatch"
)

// line is one uploaded line: its cells, then what is made of it.
type line struct {
	Number     int               `json:"row_number"`
	Status     string            `json:"status"`
	Message    string            `json:"message"`
	Activity   string            `json:"activity_id"`
	School     string            `json:"school_code"`
	Salesforce string            `json:"salesforce_id"`
	Day        *string           `json:"completed_on"`
	Teachers   *int              `json:"teachers_attended"`
	Leaders    *int              `json:"leaders_attended"`
	Schools    []string          `json:"participating_school_codes"`
	Missing    map[string]string `json:"missing_ids"`
	Raw        map[string]string `json:"raw"`
}

func (l *line) mark(status, words string, args ...any) {
	l.Status, l.Message = status, fmt.Sprintf(words, args...)
}

// refuse keeps the first thing wrong with a line.
func (l *line) refuse(words string, args ...any) {
	if l.Status == "" {
		l.mark(invalid, words, args...)
	}
}

// blanks are what a spreadsheet writes for nothing: the Planning Oversight
// export fills an open activity's Completed Date with a dash.
var blanks = []string{"", "—", "–", "-"}

// readFile reads the file's lines, or says why it is not one this upload
// takes.
func (k *kind) readFile(records [][]string, today time.Time) ([]*line, error) {
	if len(records) == 0 || strings.TrimSpace(strings.Join(records[0], "")) == "" {
		return nil, desk.Refuse("The file is empty: no heading row was found.")
	}
	heads := records[0]
	at := map[string][]int{}
	for i, h := range heads {
		if field := k.fieldOf(h); field != "" {
			at[field] = append(at[field], i)
		}
	}
	var missing []string
	for _, c := range k.columns {
		if at[c.field] == nil {
			missing = append(missing, c.heading)
		}
	}
	switch {
	case at[k.own.field] == nil && at[k.other.field] != nil:
		return nil, desk.Refuse("This file has %s and no %s: it belongs in the %s upload.", k.other.heading, k.own.heading, k.otherKind().tab)
	case missing != nil:
		return nil, desk.Refuse("Missing column(s): %s. The file needs these columns (any others are ignored): %s.",
			strings.Join(missing, ", "), strings.Join(k.headings(), ", "))
	}
	var out []*line
	for i, record := range records[1:] {
		if strings.TrimSpace(strings.Join(record, "")) == "" {
			continue
		}
		l := &line{Number: i + 2, Raw: map[string]string{}, Schools: []string{}, Missing: map[string]string{}}
		for j, h := range heads {
			if h = strings.TrimSpace(strings.TrimPrefix(h, "\uFEFF")); h != "" && j < len(record) {
				l.Raw[h] = record[j]
			} else if h != "" {
				l.Raw[h] = ""
			}
		}
		k.parse(l, func(field string) string {
			for _, j := range at[field] {
				if j < len(record) {
					if v := strings.TrimSpace(record[j]); !slices.Contains(blanks, v) {
						return v
					}
				}
			}
			return ""
		}, today)
		out = append(out, l)
	}
	switch {
	case len(out) == 0:
		return nil, desk.Refuse("The file has headings but no lines to complete.")
	case len(out) > mostRows:
		return nil, desk.Refuse("The file has %d lines; upload at most %d at a time by splitting it into smaller files.", len(out), mostRows)
	}
	return out, nil
}

func (k *kind) fieldOf(heading string) string {
	h := importbatch.Heading(heading)
	for _, c := range append(slices.Clone(k.columns), k.other) {
		for _, name := range append([]string{c.heading}, c.also...) {
			if h != "" && h == importbatch.Heading(name) {
				return c.field
			}
		}
	}
	return ""
}

func (k *kind) parse(l *line, cell func(string) string, today time.Time) {
	l.Activity, l.School = clip(cell("activity_id"), 30), clip(cell("school_code"), 64)
	if l.Activity != "" && cell(k.other.field) == "" && !slices.ContainsFunc(k.fill, func(f string) bool { return cell(f) != "" }) {
		l.mark(notFilled, "Left blank — skipped.")
		return
	}
	if l.Activity == "" {
		l.refuse("%s is missing.", activityID.heading)
	}
	if l.School == "" {
		l.refuse("%s is missing.", schoolID.heading)
	}
	k.parseID(l, cell(k.own.field), cell(k.other.field))
	if raw := cell("completed_on"); raw == "" {
		l.refuse("%s is missing.", completedDate.heading)
	} else if day, ok := importbatch.Day(raw); !ok {
		l.refuse("%s is not a date (use YYYY-MM-DD).", completedDate.heading)
	} else {
		text := day.Format(time.DateOnly)
		if l.Day = &text; day.After(today) {
			l.refuse("%s is in the future: give the day the work was done.", completedDate.heading)
		}
	}
	if k == trainings {
		l.Teachers, l.Leaders = head(l, cell("teachers"), teachers.heading), head(l, cell("leaders"), leaders.heading)
		if l.School != "" {
			l.Schools = []string{l.School}
		}
	}
}

func (k *kind) parseID(l *line, own, other string) {
	if other != "" {
		l.refuse("This line is a %s (%s). Upload it with the %s upload.", k.otherKind().record, k.other.heading, k.otherKind().tab)
		return
	}
	if own == "" {
		l.refuse("%s is missing.", k.own.heading)
		return
	}
	id, err := activities.EntrySalesforceID(own, k.record)
	if err == nil {
		l.Salesforce = id
		return
	}
	l.Salesforce = clip(strings.ToUpper(strings.Join(strings.Fields(own), "")), 128)
	form := "SV-… or SVE-…"
	if k == trainings {
		form = "TS-…"
	}
	l.refuse("%s: enter the Salesforce ID as %s, or the record's own Salesforce ID.", k.own.heading, form)
}

func head(l *line, raw, heading string) *int {
	if raw == "" {
		l.refuse("%s is missing.", heading)
		return nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	switch {
	case err != nil || v != math.Trunc(v) || v > 1_000_000:
		l.refuse("%s must be a whole number.", heading)
	case v < 0:
		l.refuse("%s cannot be negative.", heading)
	default:
		n := int(v)
		return &n
	}
	return nil
}

func clip(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most])
	}
	return s
}

// ── What becomes of each line ───────────────────────────────────────────────

// target is an activity a file refers to.
type target struct {
	ID, Kind, Status, Delivery, Verification, FY string
	School, Cluster, Salesforce, Pair, Owner     string
	SchoolName                                   string
	Planned                                      *time.Time
	Gone, SSA, Here                              bool
}

// found is everything the lines refer to, read once for the whole file.
type found struct {
	works map[string]*target
	// holders are the activities holding the file's Salesforce IDs.
	holders map[string]*target
	// schools says whether a School ID is in the uploader's country; one the
	// directory does not hold is absent.
	schools map[string]bool
	// partner is why the uploader may not confirm this partner work, or "".
	partner func(*target) string
	fy      string
	label   func(kind string) string
	state   func(status string) string
}

var (
	doneStatuses    = []string{"ia_verified", "closed", "accountant_confirmed", "completed"}
	handedIn        = []string{"submitted_to_pl", "awaiting_ia_verification"}
	calledOff       = []string{"cancelled", "rejected", "deferred", "not_planned", "awaiting_owner_approval"}
	openForStaff    = []string{"scheduled", "in_progress", "partner_scheduled", "assigned_to_partner", "rescheduled", "completion_started", "evidence_uploaded", "evidence_accepted", "salesforce_id_required", "returned", "returned_by_pl", "returned_by_ia", "completed"}
	waitsForPartner = "awaiting_ia_verification"
)

func (t *target) partner() bool { return t.Delivery == "partner" }

// done is work handed in, verified or closed.
func (t *target) done() bool {
	switch {
	case slices.Contains(doneStatuses, t.Status):
		return true
	case slices.Contains(handedIn, t.Status):
		return !(t.partner() && t.Status == waitsForPartner)
	}
	return t.Verification == "confirmed"
}

func (t *target) off() bool { return t.Gone || slices.Contains(calledOff, t.Status) }

func (t *target) open() bool {
	if t.partner() {
		return t.Status == waitsForPartner
	}
	return slices.Contains(openForStaff, t.Status)
}

// judge says what each line does.
func (k *kind) judge(lines []*line, f found) {
	for _, l := range lines {
		if l.Status == notFilled {
			continue
		}
		missing := f.missing(l) // a refused line's unknown IDs still reach the report
		if l.Status != "" {
			continue
		}
		if missing != "" {
			l.mark(invalid, "%s", missing)
			continue
		}
		k.place(l, f.works[l.Activity], f)
	}
	k.join(lines, f)
}

// missing notes the line's IDs Edify does not hold in the uploader's country.
func (f found) missing(l *line) string {
	var out []string
	if w := f.works[l.Activity]; l.Activity != "" && (w == nil || w.Gone || !w.Here) {
		l.Missing["planned_activity_id"] = l.Activity
		out = append(out, fmt.Sprintf("%s %s is not a planned activity in your country.", activityID.heading, l.Activity))
	}
	if here, known := f.schools[l.School]; l.School != "" && !here {
		l.Missing["school_id"] = l.School
		where := "is not in the School Directory"
		if known {
			where = "is outside your country"
		}
		out = append(out, fmt.Sprintf("%s %s %s.", schoolID.heading, l.School, where))
	}
	return strings.Join(out, " ")
}

func (k *kind) place(l *line, w *target, f found) {
	if h := f.holders[l.Salesforce]; h != nil && !h.off() && h.ID != w.ID {
		if !h.Here {
			l.mark(review, "This Salesforce ID already belongs to an activity outside your country.")
			return
		}
		l.mark(review, "This Salesforce ID already belongs to another activity (%s).", f.describe(h))
		return
	}
	switch {
	case w.School != "" && w.School != l.School:
		l.mark(review, "%s %s is not this activity's school (%s).", schoolID.heading, l.School, w.School)
	case !slices.Contains(k.types, w.Kind):
		l.mark(invalid, "This activity is a %s; complete it with the %s upload.", f.label(w.Kind), k.otherKind().tab)
	case w.done():
		note := ""
		if w.Salesforce != "" {
			note = " with Salesforce ID " + w.Salesforce
		}
		l.mark(already, "Already completed%s.", note)
	case w.off():
		l.mark(invalid, "This activity is %s.", strings.ToLower(f.state(w.Status)))
	case !w.open() && w.partner():
		l.mark(review, "Partner work is completed once the partner has uploaded its form; it has not been handed in yet.")
	case !w.open():
		l.mark(review, "This activity is not scheduled yet.")
	case w.FY > f.fy:
		l.mark(review, "This activity is in FY %s, which has not started.", w.FY)
	case w.partner() && f.partner(w) != "":
		l.mark(review, "%s", f.partner(w))
	default:
		l.Status = ready
	}
}

func (f found) describe(w *target) string {
	where := w.SchoolName
	if where == "" {
		where = w.Cluster
	}
	if where == "" {
		where = "no school"
	}
	when := ""
	if w.Planned != nil {
		when = " on " + w.Planned.Format("02 Jan 2006")
	}
	return f.label(w.Kind) + " at " + where + when
}

// join applies the rules for lines naming one ID or one activity twice, then
// the head count a training needs.
func (k *kind) join(lines []*line, f found) {
	given := map[string]*line{}
	for _, l := range lines {
		if l.Status != ready {
			continue
		}
		if first := given[l.Salesforce]; first == nil {
			given[l.Salesforce] = l
		} else if first.Activity != l.Activity {
			l.mark(review, "Row %d gives this Salesforce ID to another activity.", first.Number)
		}
	}
	named := map[string]*line{}
	for _, l := range lines {
		if l.Status != ready && l.Status != already {
			continue
		}
		if first := named[l.Activity]; first == nil {
			named[l.Activity] = l
		} else {
			k.again(l, first)
		}
	}
	if k != trainings {
		return
	}
	for _, l := range named {
		w := f.works[l.Activity]
		switch {
		case l.Status != ready || w.partner():
		case deref(l.Teachers)+deref(l.Leaders) <= 0:
			l.mark(review, "%s and %s add up to 0: a training is completed with who attended.", teachers.heading, leaders.heading)
		case w.Pair != "":
			l.Message = "Its paired school visit is completed with the school visit upload."
		}
	}
	for _, l := range lines {
		if first := named[l.Activity]; l.Status == merged && first.Status != ready {
			l.mark(first.Status, "Row %d, which this line joins: %s", first.Number, first.Message)
		}
	}
}

// again is a later line naming an activity an earlier line named.
func (k *kind) again(l, first *line) {
	switch {
	case first.Status == already:
		l.mark(duplicate, "Same activity as row %d.", first.Number)
		return
	case l.Salesforce != first.Salesforce:
		l.mark(review, "Row %d gives this activity Salesforce ID %s; this line gives %s.", first.Number, first.Salesforce, l.Salesforce)
		return
	case k != trainings:
		l.mark(duplicate, "Same activity as row %d.", first.Number)
		return
	case *l.Day != *first.Day:
		l.mark(review, "Row %d gives this training another completed date (%s).", first.Number, *first.Day)
		return
	case slices.Contains(first.Schools, l.School):
		l.mark(duplicate, "This school is already listed for row %d's training.", first.Number)
		return
	}
	first.Schools = append(first.Schools, l.School)
	t, d := deref(first.Teachers)+deref(l.Teachers), deref(first.Leaders)+deref(l.Leaders)
	first.Teachers, first.Leaders = &t, &d
	l.mark(merged, "Joined to row %d's training.", first.Number)
}

func deref(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}
