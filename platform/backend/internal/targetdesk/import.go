package targetdesk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"maps"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolimport"
)

// The country master's import (apps.hr.priority_import): a file is staged
// and checked row by row, then committed as a draft the Country Director
// confirms and publishes.

const (
	importPath   = masterPage + "/import"
	importRight  = "strategicPriorities.import"
	importKind   = "PriorityImportBatch"
	importLimit  = 5 << 20
	importRows   = 5000
	validated    = "validated"
	importDenied = "Only Impact Assessment may import the country priority master."
)

var (
	importHeads = []string{"group_code", "group_title", "priority_code", "priority_title", "milestone_code", "milestone_title", "target_value", "target_unit",
		"core_target", "client_target", "measurement_type", "metric_key", "allocation_method", "responsible_role", "needs_confirmation", "confirmation_note",
		"quality_gate", "counting_basis", "activity_codes"}
	importNeeds = []string{"allocation_method", "milestone_code", "milestone_title", "priority_code", "priority_title"}
	importAlso  = map[string]string{"priority_group": "group_title", "group": "group_title", "target": "target_value", "unit": "target_unit",
		"activity_code": "activity_codes"}
	importExample = []string{"P1", "School growth", "P1", "Strengthen school growth", "P1-M1", "Complete verified school support visits", "120", "visits", "80",
		"40", "count", "verified_activity_catalogue_progress", "field_cascade", "CCEO", "no", "", "IA verified", "distinct_activity", "STANDARD_SCHOOL_VISIT"}
)

func (s *Service) importRoutes() []desk.Route {
	return []desk.Route{
		{Path: importPath, Gate: masterPage, Drawer: importDrawer, Save: s.stage},
		{Path: importPath + "/([^/]+)/commit", Gate: masterPage, Drawer: commitDrawer, Save: commit},
	}
}

// Template answers the import's example file.
func Template(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	if target != importPath+"/template" {
		return nil, false
	}
	return func(_ context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
		if !rbac.Grants(p.ActiveRole, importRight) {
			return "", nil, true, pagegate.ErrNotAvailable
		}
		var b bytes.Buffer
		w := csv.NewWriter(&b)
		w.UseCRLF = true
		err := w.WriteAll([][]string{importHeads, importExample})
		return "edify-priority-import.csv", b.Bytes(), true, err
	}, true
}

func importDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.May(importRight) {
		return nil, desk.Refuse(importDenied)
	}
	return desk.Form("Import country priorities", "FY"+importYear(c), "Validate upload",
		desk.Line("Impact Assessment stages and validates; the Country Director still confirms and publishes."),
		desk.Field(&desk.F{Name: "priority_file", Kind: "file", Required: true, Label: "Priority source file · CSV or XLSX",
			Help: "Maximum 5 MB. The file is staged first; an upload never publishes or overwrites an approved master."})), nil
}

func importYear(c *desk.Call) string {
	if fy := strings.TrimSpace(c.Query.Get("fy")); fy != "" {
		return fy
	}
	return schooldirectory.OperationalFY(c.Now)
}

func header(s string) string {
	key := strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "-", " ")), "_")
	if also, ok := importAlso[key]; ok {
		return also
	}
	return key
}

// sourceRow is one row of the file by its column.
type sourceRow struct {
	line  int
	cells map[string]string
}

func readSource(name string, body []byte) (heads []string, rows []sourceRow, err error) {
	records, err := schoolimport.Records(name, body)
	if err != nil {
		var wrong schoolimport.ErrFile
		if !errors.As(err, &wrong) {
			return nil, nil, err
		}
		if strings.EqualFold(path.Ext(name), ".csv") {
			return nil, nil, desk.Refuse("The CSV must be a valid UTF-8 comma-separated file.")
		}
		return nil, nil, desk.Refuse("The spreadsheet could not be read. Check that it opens and is not password-protected.")
	}
	for n, record := range records {
		if n == 0 {
			for _, h := range record {
				heads = append(heads, header(h))
			}
			continue
		}
		row, filled := sourceRow{line: n + 1, cells: map[string]string{}}, false
		for i, v := range record {
			v = strings.TrimSpace(v)
			filled = filled || v != ""
			if i < len(heads) {
				row.cells[heads[i]] = v
			}
		}
		if filled {
			rows = append(rows, row)
		}
	}
	return heads, rows, nil
}

func codesOf(raw string) []string {
	out := []string{}
	for _, code := range strings.Split(strings.ReplaceAll(raw, ";", ","), ",") {
		if code = strings.TrimSpace(code); code != "" {
			out = append(out, code)
		}
	}
	return out
}

// checkRow is what is wrong with one row, with its three figures.
func checkRow(row map[string]string, metrics, activities []string, seen map[[2]string]bool) (wrong []string, given [3]*pydecimal.Decimal, repeats bool) {
	for _, need := range importNeeds {
		if row[need] == "" {
			wrong = append(wrong, need+" is required.")
		}
	}
	if m := row["allocation_method"]; m != "" && !methods.Has(m) {
		wrong = append(wrong, "allocation_method is not recognized.")
	}
	if !measures.Has(measureOf(row)) {
		wrong = append(wrong, "measurement_type is not recognized.")
	}
	if k := row["metric_key"]; k != "" && !slices.Contains(metrics, k) {
		wrong = append(wrong, "metric_key '"+k+"' is not configured.")
	}
	names := []string{"target_value", "core_target", "client_target"}
	for i, name := range names {
		if row[name] == "" {
			continue
		}
		d, err := pydecimal.Parse(strings.ReplaceAll(row[name], ",", ""))
		if err != nil {
			wrong = append(wrong, name+" must be a number.")
			continue
		}
		if d.Sign() < 0 {
			wrong = append(wrong, name+" cannot be negative.")
		}
		given[i] = &d
	}
	target, core, client := given[0], given[1], given[2]
	if row["allocation_method"] == fieldCascade && target == nil {
		wrong = append(wrong, "field_cascade rows require target_value.")
	}
	for i, part := range []*pydecimal.Decimal{core, client} {
		if target != nil && part != nil && part.Cmp(*target) > 0 {
			wrong = append(wrong, names[i+1]+" cannot exceed target_value.")
		}
	}
	if target != nil && core != nil && client != nil && core.Add(*client).Cmp(*target) > 0 {
		wrong = append(wrong, "core_target plus client_target cannot exceed target_value.")
	}
	unknown := []string{}
	for _, code := range codesOf(row["activity_codes"]) {
		if !slices.Contains(activities, code) && !slices.Contains(unknown, code) {
			unknown = append(unknown, code)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		wrong = append(wrong, "Unknown activity codes: "+strings.Join(unknown, ", ")+".")
	}
	key := [2]string{strings.ToLower(row["priority_code"]), strings.ToLower(row["milestone_code"])}
	if repeats = seen[key]; repeats {
		wrong = append(wrong, "Duplicate priority_code and milestone_code in this file.")
	}
	seen[key] = true
	return wrong, given, repeats
}

func measureOf(row map[string]string) string {
	if v := row["measurement_type"]; v != "" {
		return v
	}
	return "count"
}

func firstOf(list ...string) string {
	for _, v := range list {
		if v != "" {
			return v
		}
	}
	return ""
}

func decimalText(d *pydecimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

// stage is stage_priority_file.
func (s *Service) stage(c *desk.Call) (desk.Answer, error) {
	if !c.May(importRight) {
		return desk.Answer{}, desk.Refuse(importDenied)
	}
	fy := importYear(c)
	if len(fy) > 16 {
		return desk.Answer{}, desk.Refuse("Choose a valid financial year.")
	}
	sent := c.Values.Text("priority_file")
	if sent == "" {
		return desk.Answer{}, desk.Refuse("Choose a CSV or XLSX priority file.")
	}
	file, err := evidence.Take(c, c.Tx(), sent, c.Person.UserID, c.Now)
	if err != nil {
		var gone *evidence.Refusal
		if errors.As(err, &gone) {
			return desk.Answer{}, desk.Refuse("%s", gone.Message)
		}
		return desk.Answer{}, err
	}
	body, err := s.Files.Get(c, evidence.Namespace, file.Stored)
	if err != nil {
		return desk.Answer{}, err
	}
	c.AfterCommit(func(ctx context.Context) {
		if err := s.Files.Delete(ctx, evidence.Namespace, file.Stored); err != nil {
			c.Logger().WarnContext(ctx, "the staged copy of a file was not removed", "error", err.Error())
		}
	})
	name := clip(file.Name, mostFigures)
	switch ext := strings.ToLower(path.Ext(name)); {
	case len(body) == 0:
		return desk.Answer{}, desk.Refuse("Choose a non-empty CSV or XLSX file.")
	case len(body) > importLimit:
		return desk.Answer{}, desk.Refuse("Priority uploads may not exceed 5 MB.")
	case !desk.Among(ext, ".csv", ".xlsx", ".xlsm"):
		return desk.Answer{}, desk.Refuse("Upload a CSV or XLSX file.")
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	show := func(message, id string) desk.Answer {
		return desk.Answer{Message: message, Redirect: masterPage + "?fy=" + fy + "&import=" + id}
	}
	id := ""
	if found, err := c.One(`SELECT id FROM hr_priority_import_batch WHERE fy = $1 AND country_id = $2 AND file_sha256 = $3`, []any{fy, homeCountry, digest}, &id); err != nil || found {
		return show("This exact file was already staged; showing it now.", id), err
	}
	heads, rows, err := readSource(name, body)
	if err != nil {
		return desk.Answer{}, err
	}
	missing := slices.DeleteFunc(slices.Clone(importNeeds), func(h string) bool { return slices.Contains(heads, h) })
	switch {
	case len(missing) > 0:
		return desk.Answer{}, desk.Refuse("%s", "Missing required columns: "+strings.Join(missing, ", ")+".")
	case len(rows) == 0:
		return desk.Answer{}, desk.Refuse("The upload contains no priority rows.")
	case len(rows) > importRows:
		return desk.Answer{}, desk.Refuse("A priority upload may contain at most %d rows.", importRows)
	}
	metrics, err := desk.Column[string](c, `SELECT metric_key FROM hr_milestone_metric_definition`)
	if err != nil {
		return desk.Answer{}, err
	}
	activities, err := desk.Column[string](c, `SELECT stable_code FROM activity_catalogue_item WHERE stable_code IS NOT NULL`)
	if err != nil {
		return desk.Answer{}, err
	}
	id = cuid.New()
	counts, repeated, seen := map[string]int{"ready": 0, "review": 0, "blocked": 0}, 0, map[[2]string]bool{}
	if _, err := c.Exec(`INSERT INTO hr_priority_import_batch (created_at, updated_at, id, fy, country_id, original_file_name, file_sha256, uploaded_by, status,
  total_rows, valid_rows, invalid_rows, duplicate_rows, validation_summary) VALUES ($1, $1, $2, $3, $4, $5, $6, $7, 'validated', $8, 0, 0, 0, '{}')`,
		c.Now, id, fy, homeCountry, name, digest, c.Person.UserID, len(rows)); err != nil {
		return desk.Answer{}, err
	}
	for _, r := range rows {
		wrong, given, repeats := checkRow(r.cells, metrics, activities, seen)
		if repeats {
			repeated++
		}
		unsure := desk.Among(strings.ToLower(r.cells["needs_confirmation"]), "1", "true", "yes", "y")
		status := "ready"
		switch {
		case len(wrong) > 0:
			status = "blocked"
		case unsure:
			status = "review"
		}
		counts[status]++
		if wrong == nil {
			wrong = []string{}
		}
		x := r.cells
		if _, err := c.Exec(`INSERT INTO hr_priority_import_row (created_at, updated_at, id, batch_id, row_number, group_code, group_title, priority_code, priority_title,
  milestone_code, milestone_title, target_value, target_unit, core_target, client_target, measurement_type, metric_key, allocation_method, responsible_role,
  needs_confirmation, confirmation_note, quality_gate, counting_basis, activity_codes, status, validation_errors, raw_data)
 VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::numeric, $12, $13::numeric, $14::numeric, $15, $16, $17, $18, $19, $20, $21, $22,
  to_jsonb($23::text[]), $24, to_jsonb($25::text[]), $26)`, c.Now, cuid.New(), id, r.line, firstOf(x["group_code"], x["priority_code"]),
			firstOf(x["group_title"], x["priority_title"]), x["priority_code"], x["priority_title"], x["milestone_code"], x["milestone_title"],
			decimalText(given[0]), x["target_unit"], decimalText(given[1]), decimalText(given[2]), measureOf(x), x["metric_key"], x["allocation_method"],
			x["responsible_role"], unsure, x["confirmation_note"], x["quality_gate"], x["counting_basis"], codesOf(x["activity_codes"]), status, wrong, x); err != nil {
			return desk.Answer{}, err
		}
	}
	state, blocked := validated, counts["blocked"]
	if blocked > 0 {
		state = "needs_correction"
	}
	if _, err := c.Exec(`UPDATE hr_priority_import_batch SET status = $2, valid_rows = $3, invalid_rows = $4, duplicate_rows = $5, validation_summary = $6 WHERE id = $1`,
		id, state, len(rows)-blocked, blocked, repeated, counts); err != nil {
		return desk.Answer{}, err
	}
	message := "Validated " + strconv.Itoa(len(rows)) + " priority row(s). Review the preview, then commit them as a draft master."
	if blocked > 0 {
		message = "Upload staged with " + strconv.Itoa(blocked) + " blocked row(s). Correct the source file and upload it again."
	}
	return show(message, id), c.Audit("hr.priority_import_staged", importKind, id, map[string]any{"fy": fy, "countryId": homeCountry})
}

func commitDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.May(importRight) {
		return nil, desk.Refuse(importDenied)
	}
	return desk.Confirm("Commit draft master", "", "The checked rows become the year's draft master. The Country Director then confirms the figures and publishes it.", "Commit draft master")(c)
}

// importRow is a staged row as commit uses it.
type importRow struct {
	ID                                               string
	Line                                             int
	Group, Priority, PriorityTitle, Milestone, Title string
	Target, Core, Client                             *string
	Unit, Measure, Metric, Method, Role              string
	Unsure                                           bool
	Note, Gate, Basis                                string
	Codes                                            []string
}

// commit is commit_priority_batch.
func commit(c *desk.Call) (desk.Answer, error) {
	if !c.May(importRight) {
		return desk.Answer{}, desk.Refuse(importDenied)
	}
	id := c.Args[0]
	var fy, country, file, status string
	var blocked int
	found, err := c.One(`SELECT fy, country_id, original_file_name, status, invalid_rows FROM hr_priority_import_batch WHERE id = $1 FOR UPDATE`,
		[]any{id}, &fy, &country, &file, &status, &blocked)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse("Choose a valid priority import.")
	}
	done := desk.Answer{Message: "Priority master committed as a draft. The Country Director can now confirm source figures and publish it for distribution.",
		Redirect: masterPage + "?fy=" + fy + "&import=" + id}
	if status == "committed" {
		return done, nil
	}
	if blocked > 0 || status != validated {
		return desk.Answer{}, desk.Refuse("Correct every blocked row before committing this upload.")
	}
	rows, err := desk.Rows[importRow](c, `SELECT id, row_number, group_title, priority_code, priority_title, milestone_code, milestone_title, target_value::text,
  core_target::text, client_target::text, target_unit, measurement_type, metric_key, allocation_method, responsible_role, needs_confirmation, confirmation_note,
  quality_gate, counting_basis, ARRAY(SELECT jsonb_array_elements_text(activity_codes)) FROM hr_priority_import_row WHERE batch_id = $1 ORDER BY row_number`, id)
	if err != nil {
		return desk.Answer{}, err
	}
	codes := map[string]bool{}
	for _, r := range rows {
		codes[r.Priority] = true
	}
	out, err := desk.Column[string](c, `SELECT DISTINCT code FROM hr_strategic_priority WHERE fy = $1 AND country_id = $2 AND level = 'country' AND status = 'published'
  AND code = ANY($3) ORDER BY code`, fy, country, slices.Collect(maps.Keys(codes)))
	if err != nil {
		return desk.Answer{}, err
	}
	if len(out) > 0 {
		return desk.Answer{}, desk.Refuse("%s", "This upload includes already-published priorities: "+strings.Join(out, ", ")+
			". Archive or version them through the governed amendment flow first.")
	}
	if _, err := c.Exec(`INSERT INTO hr_strategic_priority_cycle (created_at, updated_at, id, financial_year, title, scope_type, country_id, status, version, created_by, updated_by)
 VALUES ($1, $1, $2, $3::varchar, '`+homecountry.Name+` Master Priority Plan FY' || $3::varchar, 'country', $4, 'draft', 1, $5, $5) ON CONFLICT (financial_year) DO NOTHING`,
		c.Now, cuid.New(), fy, country, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	cycle := ""
	if _, err := c.One(`SELECT id FROM hr_strategic_priority_cycle WHERE financial_year = $1`, []any{fy}, &cycle); err != nil {
		return desk.Answer{}, err
	}
	groups := map[string]string{}
	for _, r := range rows {
		group, ok := groups[r.Priority]
		if !ok {
			if group, err = commitPriority(c, r, id, fy, country, file, cycle, len(groups)+1); err != nil {
				return desk.Answer{}, err
			}
			groups[r.Priority] = group
		}
		if err := commitMilestone(c, r, group, file); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`UPDATE hr_priority_import_batch SET status = 'committed', committed_at = $2, committed_by = $3, updated_at = $2 WHERE id = $1`,
		id, c.Now, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	return done, c.Audit("hr.priority_import_committed", importKind, id, map[string]any{"fy": fy, "countryId": country})
}

func commitPriority(c *desk.Call, r importRow, batch, fy, country, file, cycle string, sequence int) (string, error) {
	var parent *string
	if _, err := c.One(`SELECT id FROM hr_strategic_priority WHERE fy = $1 AND level = 'regional' AND code = $2 AND status = 'published' ORDER BY id LIMIT 1`,
		[]any{fy, r.Priority}, &parent); err != nil {
		return "", err
	}
	args := []any{cycle, parent, r.PriorityTitle, r.Group, file, "Priority import " + batch, sequence, c.Person.UserID, c.Now}
	id := ""
	found, err := c.One(`UPDATE hr_strategic_priority SET cycle_id = $1, parent_id = $2, title = $3::varchar, source_title = $4, source_document = $5, source_reference = $6,
  strategic_purpose = $3::varchar, sequence = $7, author_id = $8, updated_at = $9
 WHERE fy = $10 AND level = 'country' AND country_id = $11 AND code = $12 AND status = 'draft' RETURNING id`, append(args, fy, country, r.Priority), &id)
	if err != nil || found {
		return id, err
	}
	id = cuid.New()
	_, err = c.Exec(`INSERT INTO hr_strategic_priority (cycle_id, parent_id, title, source_title, source_document, source_reference, strategic_purpose, sequence, author_id,
  created_at, updated_at, id, fy, level, country_id, code, status, weight_min, weight_max, is_mandatory, version)
 VALUES ($1, $2, $3::varchar, $4, $5, $6, $3::varchar, $7, $8, $9, $9, $10, $11, 'country', $12, $13, 'draft', 5, 40, true, 1)`, append(args, id, fy, country, r.Priority)...)
	return id, err
}

func commitMilestone(c *desk.Call, r importRow, group, file string) error {
	metric := ""
	if r.Metric != "" {
		if _, err := c.One(`SELECT id FROM hr_milestone_metric_definition WHERE metric_key = $1`, []any{r.Metric}, &metric); err != nil {
			return err
		}
	}
	source, status := firstOf(r.Metric, "manual_assessment"), defined
	var link *string
	if metric != "" {
		link = &metric
	} else {
		status = "needs_definition"
	}
	id := ""
	if _, err := c.One(`INSERT INTO hr_priority_milestone (created_at, updated_at, id, priority_id, code, title, source_text, description, milestone_type, measurement_type,
  progress_source, metric_definition_id, target_value, target_unit, target_source_text, core_target, client_target, allocation_method, responsible_role,
  needs_confirmation, confirmation_note, quality_gate, requires_definition, definition_status, active, source_order, denominator_definition, role_applicability,
  country_applicability, project_applicability, activity_catalogue_rules, weight, version, cap_at_100)
 VALUES ($1, $1, $2, $3, $4, $5::varchar, $5::varchar, '', 'output', $6, $7, $8, $9::numeric, $10, $11, $12::numeric, $13::numeric, $14, $15, $16, $17, $18, $19, $20, false, $21,
  '', '[]', '[]', '[]', '[]', 0, 1, false)
 ON CONFLICT (priority_id, code) DO UPDATE SET updated_at = EXCLUDED.updated_at, title = EXCLUDED.title, source_text = EXCLUDED.source_text,
  milestone_type = EXCLUDED.milestone_type, measurement_type = EXCLUDED.measurement_type, progress_source = EXCLUDED.progress_source,
  metric_definition_id = EXCLUDED.metric_definition_id, target_value = EXCLUDED.target_value, target_unit = EXCLUDED.target_unit,
  target_source_text = EXCLUDED.target_source_text, core_target = EXCLUDED.core_target, client_target = EXCLUDED.client_target,
  allocation_method = EXCLUDED.allocation_method, responsible_role = EXCLUDED.responsible_role, needs_confirmation = EXCLUDED.needs_confirmation,
  confirmation_note = EXCLUDED.confirmation_note, quality_gate = EXCLUDED.quality_gate, requires_definition = EXCLUDED.requires_definition,
  definition_status = EXCLUDED.definition_status, active = false, source_order = EXCLUDED.source_order RETURNING id`,
		[]any{c.Now, cuid.New(), group, r.Milestone, r.Title, r.Measure, source, link, r.Target, r.Unit, file + ", row " + strconv.Itoa(r.Line), r.Core, r.Client,
			r.Method, r.Role, r.Unsure, r.Note, r.Gate, link == nil, status, r.Line}, &id); err != nil {
		return err
	}
	basis := firstOf(r.Basis, "activity")
	for _, code := range r.Codes {
		item := ""
		if found, err := c.One(`SELECT id FROM activity_catalogue_item WHERE stable_code = $1`, []any{code}, &item); err != nil || !found {
			if err != nil {
				return err
			}
			continue
		}
		n, err := c.Exec(`UPDATE hr_milestone_activity_rule SET counting_basis = $3, active = true, updated_at = $4 WHERE milestone_id = $1 AND catalogue_item_id = $2 AND project_id IS NULL`,
			id, item, basis, c.Now)
		if err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if _, err := c.Exec(`INSERT INTO hr_milestone_activity_rule (created_at, updated_at, id, milestone_id, catalogue_item_id, counting_basis, required_delivery_method,
  required_executor_type, school_type, school_level, target_intervention, minimum_completion_state, weight, active)
 VALUES ($1, $1, $2, $3, $4, $5, '', '', '', '', '', 'ia_verified', 1, true)`, c.Now, cuid.New(), id, item, basis); err != nil {
			return err
		}
	}
	_, err := c.Exec(`UPDATE hr_priority_import_row SET imported_milestone_id = $2, status = 'imported', updated_at = $3 WHERE id = $1`, r.ID, id, c.Now)
	return err
}
