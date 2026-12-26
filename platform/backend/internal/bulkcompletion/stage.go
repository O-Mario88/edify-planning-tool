package bulkcompletion

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreschools"
	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iadesk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/importbatch"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
)

const (
	fileForm = "file"
	dateForm = "dates"
)

// Desk keeps what the uploads save.
type Desk struct {
	Files    desk.Files
	Work     Completer
	Verifies Verifier
}

// Routes are the uploads' saves.
func (d *Desk) Routes() []desk.Route {
	of := func(r desk.Route) desk.Route {
		r.Gate, r.Roles, r.Denied = Path+"/visit", []string{"Admin", "ImpactAssessment"}, denied
		return r
	}
	const one = Path + "/batch/" + idPart
	return []desk.Route{
		of(desk.Route{Path: Path + "/(visit|training)", Form: fileForm, Save: d.stage}),
		of(desk.Route{Path: Path + "/(visit|training)", Form: dateForm, Save: chooseDates}),
		of(desk.Route{Path: one + "/confirm", Drawer: confirmDrawer, Save: d.confirm, Own: true}),
		of(desk.Route{Path: one + "/cancel", Drawer: cancelDrawer, Save: cancel}),
	}
}

// chooseDates opens the page on a date range.
func chooseDates(c *desk.Call) (desk.Answer, error) {
	query := c.Query
	query.Set("period", "range")
	query.Set("start", c.Values.Text("start"))
	query.Set("end", c.Values.Text("end"))
	if _, err := readPeriod(query, c.Today()); err != nil {
		return desk.Answer{}, desk.Refuse("%s", err.Error())
	}
	return desk.Answer{Redirect: Path + "/" + c.Args[0] + "?" + query.Encode()}, nil
}

func (d *Desk) stage(c *desk.Call) (desk.Answer, error) {
	k := kindOf(c.Args[0])
	file, err := importbatch.Read(c, d.Files, fileForm, "Choose the completed template to upload.")
	if err != nil {
		return desk.Answer{}, err
	}
	lines, err := k.readFile(file.Records, c.Today())
	if err != nil {
		return desk.Answer{}, err
	}
	f, err := look(c, lines)
	if err != nil {
		return desk.Answer{}, err
	}
	k.judge(lines, f)
	sum := sha256.Sum256(file.Body)
	b := batch{id: cuid.New(), kind: k, file: clip(file.Name, 512), sha: hex.EncodeToString(sum[:]), total: len(lines)}
	if _, err := c.Exec(`INSERT INTO bulk_completion_batch (id, created_at, updated_at, kind, file_name, file_sha256, uploaded_by, uploaded_by_role, status,
  total_rows, applied_by, outcome_counts) VALUES ($1, $2, $2, $3, $4, $5, $6, $7, 'staged', $8, '', '{}')`,
		b.id, c.Now, k.key, b.file, b.sha, c.Person.UserID, clip(c.Person.ActiveRole, 48), b.total); err != nil {
		return desk.Answer{}, err
	}
	ids := make([]string, len(lines))
	for i := range ids {
		ids[i] = cuid.New()
	}
	rows, err := json.Marshal(lines)
	if err != nil {
		return desk.Answer{}, fmt.Errorf("bulkcompletion: keeping lines: %w", err)
	}
	if _, err := c.Exec(`INSERT INTO bulk_completion_row (id, created_at, updated_at, batch_id, row_number, status, message, activity_id, school_code, salesforce_id,
  completed_on, teachers_attended, leaders_attended, participating_school_codes, missing_ids, raw)
SELECT ($4::varchar[])[x.n], $1, $1, $2, r.row_number, r.status, r.message, r.activity_id, r.school_code, r.salesforce_id, r.completed_on, r.teachers_attended,
  r.leaders_attended, r.participating_school_codes, r.missing_ids, r.raw
 FROM jsonb_array_elements($3::jsonb) WITH ORDINALITY AS x (item, n), jsonb_to_record(x.item) AS r (row_number int, status text, message text, activity_id text,
  school_code text, salesforce_id text, completed_on date, teachers_attended int, leaders_attended int, participating_school_codes jsonb, missing_ids jsonb, raw jsonb)`,
		c.Now, b.id, string(rows), ids); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "File checked. Nothing is completed until you confirm.", Redirect: b.path()}, b.audit(c, "bulk_completion.uploaded", nil)
}

func (b batch) audit(c *desk.Call, action string, more map[string]any) error {
	payload := map[string]any{"kind": b.kind.key, "file": b.file, "sha256": b.sha, "rows": b.total}
	for k, v := range more {
		payload[k] = v
	}
	return c.Audit(action, "BulkCompletionBatch", b.id, payload)
}

// look reads what the lines refer to.
func look(c *desk.Call, lines []*line) (found, error) {
	f := found{works: map[string]*target{}, holders: map[string]*target{}, schools: map[string]bool{}, fy: schooldirectory.FYOfDay(c.Today()),
		label: myplan.TypeLabel, state: coreschools.ActivityStatusLabel}
	f.partner = func(w *target) string {
		switch {
		case w.SSA:
			return "SSA Support is completed from its Complete drawer, which records the scores with the Salesforce ID."
		case !iadesk.ConfirmsPartner(c, w.Owner):
			return "Impact Assessment or the monitoring staff member confirms partner work."
		}
		return ""
	}
	scope, err := schooldirectory.ResolveScope(c, c.Q, c.Person, c.Now)
	if err != nil {
		return f, err
	}
	var ids, codes, given []string
	for _, l := range lines {
		ids, codes, given = append(ids, l.Activity), append(codes, l.School), append(given, l.Salesforce)
	}
	works, err := targets(c, scope, ` WHERE a.id = ANY ($1)`, distinct(ids))
	if err != nil {
		return f, err
	}
	for i := range works {
		f.works[works[i].ID] = &works[i]
	}
	type held struct{ Value, ID string }
	refs, err := desk.Rows[held](c, `SELECT normalized_value, activity_id FROM activity_salesforce_reference WHERE normalized_value = ANY ($1)`, distinct(given))
	if err != nil {
		return f, err
	}
	var holding []string
	for _, r := range refs {
		holding = append(holding, r.ID)
	}
	works, err = targets(c, scope, ` WHERE a.id = ANY ($1)`, holding)
	if err != nil {
		return f, err
	}
	by := map[string]*target{}
	for i := range works {
		by[works[i].ID] = &works[i]
	}
	for _, r := range refs {
		f.holders[r.Value] = by[r.ID]
	}
	here, args := "true", []any{distinct(codes)}
	if bound(scope) {
		here, args = registry.SchoolHeldIn("s", "$2"), append(args, scope.CountryIDs())
	}
	type place struct {
		Code string
		Here bool
	}
	places, err := desk.Rows[place](c, `SELECT s.school_id, `+here+` FROM school s WHERE s.school_id = ANY ($1) AND s.deleted_at IS NULL`, args...)
	for _, p := range places {
		f.schools[p.Code] = p.Here
	}
	return f, err
}

func bound(scope schooldirectory.Scope) bool { return scope.CountryScope && scope.Country != "" }

var dayOf = `COALESCE(a.planned_date, (a.scheduled_date AT TIME ZONE '` + homecountry.ZoneName + `')::date)`

func targets(c *desk.Call, scope schooldirectory.Scope, where string, ids []string) ([]target, error) {
	here, args := "true", []any{ids}
	if bound(scope) {
		here, args = schoolprofile.ActivityInCountry(2), append(args, scope.CountryIDs())
	}
	return desk.Rows[target](c, `SELECT a.id, a.activity_type, a.status, COALESCE(a.delivery_type, ''), COALESCE(a.ia_verification_status, ''), COALESCE(a.fy, ''),
  COALESCE(s.school_id, ''), COALESCE(cl.name, ''), COALESCE(a.salesforce_activity_id, ''), COALESCE(a.paired_school_visit_id, ''), COALESCE(a.responsible_staff_id, ''),
  COALESCE(s.name, ''), `+dayOf+`::timestamp, a.deleted_at IS NOT NULL,
  a.school_id IS NOT NULL AND (a.ssa_collection_expected OR COALESCE(a.purpose_type, '') = 'ssa_support'
    OR a.activity_type IN ('ssa_activity', 'baseline_ssa_visit', 'school_visit_ssa_collection', 'partner_ssa_collection')), `+here+`
 FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id`+where, args...)
}

func distinct(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	out = slices.Compact(out)
	return slices.DeleteFunc(out, func(s string) bool { return s == "" })
}

// opened is the batch a drawer or a save names.
func opened(c *desk.Call) (batch, error) {
	b, err := readBatch(c, c.Q, c.Person, c.Now, c.Args[0])
	if err != nil {
		if words := refusal(err); words != "" {
			return b, desk.Refuse("%s", words)
		}
	}
	return b, err
}

func cancelDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	b, err := opened(c)
	if err != nil {
		return nil, err
	}
	if b.status != staged {
		return nil, desk.Refuse("This upload has already been confirmed or cancelled.")
	}
	return desk.Form("Cancel this upload?", b.file, "Cancel upload", desk.Line("Nothing is completed from it. Upload the file again to start over.")), nil
}

func cancel(c *desk.Call) (desk.Answer, error) {
	b, err := opened(c)
	if err != nil {
		return desk.Answer{}, err
	}
	n, err := c.Exec(`UPDATE bulk_completion_batch SET status = 'cancelled', updated_at = $2 WHERE id = $1 AND status = 'staged'`, b.id, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("This upload has already been confirmed or cancelled.")
	}
	return desk.Answer{Message: "Upload cancelled. Nothing was completed.", Redirect: Path + "/" + b.kind.key},
		b.audit(c, "bulk_completion.cancelled", map[string]any{"by": c.Person.UserID})
}

func confirmDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	b, err := opened(c)
	if err != nil {
		return nil, err
	}
	n, err := count(c, c.Q, b.id)
	if err != nil {
		return nil, err
	}
	switch {
	case b.status != staged && !b.stalled(c.Now):
		return nil, desk.Refuse("This upload has already been confirmed or cancelled.")
	case n.ready() == 0 && b.status == staged:
		return nil, desk.Refuse("No line of this file is ready to complete.")
	}
	work := strconv.Itoa(n.ready()) + " " + b.kind.noun
	if n.ready() == 1 {
		work = "1 " + map[*kind]string{visits: "school visit", trainings: "training line"}[b.kind]
	} else if b.kind == trainings {
		work = strconv.Itoa(n.ready()) + " training lines"
	}
	return desk.Form("Confirm bulk completion", b.file, "Complete "+work,
		desk.Line("Each one is completed as its own Complete drawer would complete it, and approved, because the file comes from Salesforce. Partner work is confirmed with its Salesforce ID."),
		desk.Line("The other lines stay as they are.")), nil
}

// stalled is a batch whose completing stopped before its last line: the
// server it ran on was restarted.
func (b batch) stalled(now time.Time) bool {
	return (b.status == applying || b.status == queued) && now.Sub(b.moved) > stopped
}
