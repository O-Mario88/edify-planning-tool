package projectprofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The page's drawers and saves (deploy/db/project_profile_roles.sql).

const (
	pathEdit         = "/edit"
	pathDelete       = "/delete"
	pathAdd          = "/schools/bulk-assign-drawer"
	pathWithdraw     = "/schools/bulk-withdraw"
	withdrawOnePath  = "/projects/capacity/withdraw"
	projectNotFound  = "Project not found."
	projectNotYours  = "You do not manage this project."
	configureRefusal = "Only a Special Project Coordinator, Impact Assessment, the Country Director, or Admin may create Projects and assign " +
		"them as staff priorities."
	noPage = "You do not have permission to open this."
)

// Refused is what the existing application refuses, in its words. Nothing
// was written.
type Refused struct{ Message string }

func (r *Refused) Error() string { return r.Message }

func refuse(format string, args ...any) error { return &Refused{fmt.Sprintf(format, args...)} }

func refusal(said, why string, err error) (string, error) {
	if err == nil && why != "" {
		err = &Refused{why}
	}
	return said, err
}

type saver struct{ pool *pgxpool.Pool }

// WithSaves lets the service save. Schools join and leave through places,
// Project Capacity's service with its own saves.
func (s *Service) WithSaves(pool *pgxpool.Pool, push activities.NoticePush, live activities.NoticePublisher, logger *slog.Logger) *Service {
	s.saves = &saver{pool: pool}
	s.places.WithSaves(pool, push, live, logger)
	return s
}

// Saves is whether a save at this path is this page's.
func Saves(path string) bool {
	_, _, ok := recordOf(path)
	return ok || strings.TrimSuffix(path, "/") == withdrawOnePath
}

// Drawer answers the page's drawers. Served is false for a path that is not
// one of them.
func (s *Service) Drawer(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.PageDrawer, bool, error) {
	id, rest, ok := recordOf(path)
	if !ok || !slices.Contains([]string{pathEdit, pathDelete, pathAdd, pathWithdraw}, rest) {
		return nil, false, nil
	}
	d, err := s.drawer(ctx, p, id, rest, query)
	return d, true, err
}

func (s *Service) drawer(ctx context.Context, p auth.Principal, id, which string, query url.Values) (*screensv1.PageDrawer, error) {
	switch which {
	case pathAdd:
		scope, err := s.readable(ctx, p, id)
		if err != nil {
			return nil, err
		}
		form, why, err := s.places.AddSchoolsForm(ctx, p, scope, id)
		if err != nil {
			return nil, err
		}
		if why != "" {
			return nil, &Refused{why}
		}
		return addDrawer(form), nil
	case pathWithdraw:
		pr, list, err := s.ticked(ctx, p, id, strings.Split(query.Get("school_ids"), ","))
		if err != nil {
			return nil, err
		}
		return withdrawDrawer(pr, list), nil
	}
	pr, err := s.owned(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if which == pathEdit {
		return s.editDrawer(ctx, pr)
	}
	work, err := readDelivery(ctx, s.db, pr)
	if err != nil {
		return nil, err
	}
	return deleteDrawer(pr, work.filed), nil
}

// Save makes the save a drawer or a form of the page sends: the message, or
// a Refused. Served is false for a save that is not this page's.
func (s *Service) Save(ctx context.Context, p auth.Principal, path string, query url.Values, form string, values map[string]string,
	origin activities.Origin) (said, redirect string, served bool, err error) {
	if s.saves == nil {
		return "", "", false, nil
	}
	if strings.TrimSuffix(path, "/") == withdrawOnePath && form == "" {
		if !rules.Roles[p.ActiveRole].Page {
			return "", "", true, &Refused{noPage}
		}
		said, err = refusal(s.places.WithdrawSchool(ctx, p, strings.TrimSpace(query.Get("enrolment")), strings.TrimSpace(values["reason_code"]),
			values["reason_other"], origin))
		return said, "", true, err
	}
	id, rest, ok := recordOf(path)
	if !ok {
		return "", "", false, nil
	}
	v := formValues{values}
	switch {
	case rest == "" && form == formStaff:
		said, err = s.assignStaff(ctx, p, id, v, origin)
	case rest == "" && form == formSchool:
		if _, err = s.readable(ctx, p, id); err == nil {
			said, err = refusal(s.places.AddSchool(ctx, p, id, v.text("schoolId"), v.text("reason"), origin))
		}
	case form != "":
		return "", "", false, nil
	case rest == pathEdit:
		said, err = s.edit(ctx, p, id, v, origin)
	case rest == pathDelete:
		said, err = s.remove(ctx, p, id, v.text("reason"), origin)
		redirect = "/projects"
	case rest == pathAdd:
		if _, err = s.readable(ctx, p, id); err == nil {
			said, err = refusal(s.places.AddSchools(ctx, p, id, v.list("school_ids"), v.text("reason"), origin))
		}
	case rest == pathWithdraw:
		var pr project
		var list []school
		if pr, list, err = s.ticked(ctx, p, id, strings.Split(query.Get("school_ids"), ",")); err == nil {
			said, err = refusal(s.places.WithdrawSchools(ctx, p, id, pr.name, enrolments(list), v.text("reason_code"), v.text("reason_other"), origin))
		}
	default:
		return "", "", false, nil
	}
	if err != nil {
		redirect = ""
	}
	return said, redirect, true, err
}

// formValues is a form's values by name; a checklist's are joined by commas.
type formValues struct{ values map[string]string }

func (v formValues) text(name string) string { return strings.TrimSpace(v.values[name]) }

func (v formValues) list(name string) []string {
	out := []string{}
	for _, x := range strings.Split(v.values[name], ",") {
		if x = strings.TrimSpace(x); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// readable is the page's door and get_scoped_project, as a save says them.
func (s *Service) readable(ctx context.Context, p auth.Principal, id string) (schooldirectory.Scope, error) {
	if !rules.Roles[p.ActiveRole].Page {
		return schooldirectory.Scope{}, &Refused{noPage}
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
	if err != nil {
		return scope, err
	}
	switch err := s.places.Readable(ctx, p, scope, id); {
	case errors.Is(err, projectcapacity.ErrNoProject):
		return scope, &Refused{projectNotFound}
	case errors.Is(err, projectcapacity.ErrNotManaged):
		return scope, &Refused{projectNotYours}
	case err != nil:
		return scope, err
	}
	return scope, nil
}

func (s *Service) project(ctx context.Context, p auth.Principal, id string) (project, error) {
	if !rules.Roles[p.ActiveRole].Page {
		return project{}, &Refused{noPage}
	}
	pr, err := readProject(ctx, s.db, id)
	if errors.Is(err, projectcapacity.ErrNoProject) {
		return pr, &Refused{projectNotFound}
	}
	return pr, err
}

// owned is _project_for_editing.
func (s *Service) owned(ctx context.Context, p auth.Principal, id string) (project, error) {
	pr, err := s.project(ctx, p, id)
	switch {
	case err != nil:
		return pr, err
	case !configures(p):
		return pr, &Refused{configureRefusal}
	case !owns(p, pr):
		return pr, refuse("'%s' is run by someone else. Its own coordinator edits it.", pr.name)
	}
	return pr, nil
}

// ticked is the project and the ticked schools in it, each marked. A reader
// who may not read the project sees none of its schools: the existing view
// lists them by name to anyone with the page.
func (s *Service) ticked(ctx context.Context, p auth.Principal, id string, ids []string) (project, []school, error) {
	if _, err := s.readable(ctx, p, id); err != nil {
		return project{}, nil, err
	}
	pr, err := s.project(ctx, p, id)
	if err != nil {
		return pr, nil, err
	}
	all, err := readSchools(ctx, s.db, id, schooldirectory.OperationalFY(s.now()))
	if err != nil {
		return pr, nil, err
	}
	list := ticked(all, ids)
	leaving, err := s.places.MarkLeaving(ctx, p, id, enrolments(list))
	if err != nil {
		return pr, nil, err
	}
	for i := range list {
		list[i].leaving = leaving[list[i].ID]
	}
	return pr, list, nil
}

// write runs one save with its audit rows, together or not at all.
func (s *Service) write(ctx context.Context, work func(pgx.Tx, time.Time) error) error {
	tx, err := s.saves.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return fmt.Errorf("projectprofile: opening the save: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := work(tx, s.now()); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("projectprofile: committing the save: %w", err)
	}
	return nil
}

func record(ctx context.Context, tx pgx.Tx, p auth.Principal, action, projectID, reason string, payload map[string]any, o activities.Origin, now time.Time) error {
	if _, err := audit.Append(ctx, tx, audit.Entry{
		Action: action, SubjectKind: audit.Text("Project"), SubjectID: audit.Text(projectID),
		ActorID: audit.Text(p.UserID), ActorRole: audit.Text(p.ActiveRole), Success: true, Reason: audit.Text(reason),
		IPAddress: audit.Text(o.IP), UserAgent: audit.Text(o.UserAgent), CorrelationID: audit.Text(o.CorrelationID),
		Payload: payload,
	}, now); err != nil {
		return fmt.Errorf("projectprofile: writing the audit row: %w", err)
	}
	return nil
}

func anys(list []string) []any {
	out := make([]any, len(list))
	for i, x := range list {
		out[i] = x
	}
	return out
}

// ── Staff priorities ────────────────────────────────────────────────────────

// assignStaff is services.assign_staff.
func (s *Service) assignStaff(ctx context.Context, p auth.Principal, id string, v formValues, o activities.Origin) (string, error) {
	if !rules.Roles[p.ActiveRole].Page {
		return "", &Refused{noPage}
	}
	if !configures(p) {
		return "", &Refused{configureRefusal}
	}
	if p.ActiveRole == roleCoordinator {
		if _, err := s.readable(ctx, p, id); err != nil {
			return "", err
		}
	}
	pr, err := s.project(ctx, p, id)
	if err != nil {
		return "", err
	}
	if pr.status == "paused" || pr.status == "closed" {
		return "", refuse("'%s' is %s — no new schools or activities can be assigned to it. Ask the RVP to reactivate it first.",
			pr.name, strings.ToLower(rules.Statuses.label(pr.status)))
	}
	groups, wanted := v.list("roleGroups"), v.list("staffIds")
	for _, g := range groups {
		if !roleGroups.has(g) {
			return "", &Refused{"Role groups may be CCEO or Program Lead."}
		}
	}
	staff, err := activeStaff(ctx, s.db)
	if err != nil {
		return "", err
	}
	chosen, rows := []string{}, []string{}
	for _, x := range staff {
		if slices.Contains(wanted, x.id) || slices.ContainsFunc(groups, func(g string) bool { return slices.Contains(x.roles, g) }) {
			chosen, rows = append(chosen, x.id), append(rows, cuid.New())
		}
	}
	if len(chosen) == 0 {
		return "", &Refused{"Select at least one staff member or role group."}
	}
	slices.Sort(chosen)
	responsibility := or(v.text("responsibility"), "execute")
	if !rules.Responsibilities.has(responsibility) {
		return "", &Refused{"Responsibility must be execute or supervise."}
	}
	var due any
	if raw := v.text("dueDate"); raw != "" {
		day, err := time.Parse(time.DateOnly, raw)
		if err != nil {
			return "", &Refused{"Enter the due date as a day, month and year."}
		}
		due = day
	}
	fy := or(pr.startFY, schooldirectory.OperationalFY(s.now()))
	err = s.write(ctx, func(tx pgx.Tx, now time.Time) error {
		if _, err := tx.Exec(ctx, `SELECT gateway_project_profile.assign_staff($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			id, rows, chosen, fy, responsibility, p.UserID, p.ActiveRole, due, now); err != nil {
			return fmt.Errorf("projectprofile: assigning the staff: %w", err)
		}
		return record(ctx, tx, p, "project.assign_staff_priorities", id, "",
			map[string]any{"staffIds": anys(chosen), "roleGroups": anys(groups), "responsibility": responsibility}, o, now)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Project assigned to %d staff member(s) as a priority.", len(chosen)), nil
}

// ── The project's details ───────────────────────────────────────────────────

// orNil is an empty text stored as null.
func orNil(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func ceilingValue(c *int64) any {
	if c == nil {
		return nil
	}
	return *c
}

// changed is update_project's reading of the form: the project as it would
// be saved, or the first refusal.
func changed(pr project, v formValues) (project, error) {
	next := pr
	if next.name = v.text("name"); next.name == "" {
		return pr, &Refused{"A project name is required."}
	}
	next.code = v.text("code")
	if next.category = v.text("category"); !rules.Categories.has(next.category) {
		names := []string{}
		for _, c := range rules.Categories {
			names = append(names, c[0])
		}
		slices.Sort(names)
		return pr, refuse("Category must be one of: %s.", strings.Join(names, ", "))
	}
	targets := v.list("targetInterventions")
	unknown := slices.DeleteFunc(slices.Clone(targets), rules.Interventions.has)
	if len(unknown) > 0 {
		return pr, refuse("Unknown target intervention(s): %s.", strings.Join(unknown, ", "))
	}
	if len(targets) == 0 {
		return pr, &Refused{"Choose at least one target intervention, or General when the project does not work on one SSA intervention."}
	}
	next.stored = targets
	// The one older column follows the targets: kept while still chosen,
	// else the first SSA intervention chosen, else none.
	ssa := slices.DeleteFunc(slices.Clone(targets), func(t string) bool { return !rules.SSAInterventions.has(t) })
	if !slices.Contains(ssa, pr.intervention) {
		next.intervention = ""
		if len(ssa) > 0 {
			next.intervention = ssa[0]
		}
	}
	next.startFY, next.endFY = v.text("measurementStartFy"), v.text("measurementEndFy")
	next.ceiling = nil
	if raw := v.text("budgetCeilingUgx"); raw != "" {
		ceiling, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return pr, &Refused{"Budget ceiling must be a whole number of " + homecountry.Currency + "."}
		}
		if ceiling < 0 {
			return pr, &Refused{"Budget ceiling cannot be negative."}
		}
		next.ceiling = &ceiling
	}
	if next.focus = v.text("schoolFocus"); !rules.SchoolFocuses.has(next.focus) {
		return pr, &Refused{"School focus must be all, client, or core."}
	}
	return next, nil
}

// changes is the audit row's {field: {from, to}}, for the fields that moved.
func changes(before, after project) map[string]any {
	out := map[string]any{}
	for _, f := range []struct {
		name     string
		from, to any
	}{
		{"name", before.name, after.name}, {"code", orNil(before.code), orNil(after.code)}, {"category", before.category, after.category},
		{"target_interventions", anys(before.stored), anys(after.stored)}, {"intervention", orNil(before.intervention), orNil(after.intervention)},
		{"measurement_start_fy", orNil(before.startFY), orNil(after.startFY)}, {"measurement_end_fy", orNil(before.endFY), orNil(after.endFY)},
		{"budget_ceiling_ugx", ceilingValue(before.ceiling), ceilingValue(after.ceiling)}, {"school_focus", before.focus, after.focus},
	} {
		if !reflect.DeepEqual(f.from, f.to) {
			out[f.name] = map[string]any{"from": f.from, "to": f.to}
		}
	}
	return out
}

// edit is services.update_project from the Edit Project drawer.
func (s *Service) edit(ctx context.Context, p auth.Principal, id string, v formValues, o activities.Origin) (string, error) {
	pr, err := s.owned(ctx, p, id)
	if err != nil {
		return "", err
	}
	next, err := changed(pr, v)
	if err != nil {
		return "", err
	}
	if next.code != "" && next.code != pr.code {
		var taken bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM project WHERE code = $1 AND id <> $2)`, next.code, id).Scan(&taken); err != nil {
			return "", fmt.Errorf("projectprofile: reading the project codes: %w", err)
		}
		if taken {
			return "", refuse("Project code '%s' is already in use.", next.code)
		}
	}
	added, removed, err := s.partnerChanges(ctx, id, v.list("partnerIds"))
	if err != nil {
		return "", err
	}
	moved := changes(pr, next)
	if len(moved) == 0 && len(added)+len(removed) == 0 {
		return "Nothing was changed.", nil
	}
	err = s.write(ctx, func(tx pgx.Tx, now time.Time) error {
		if len(added)+len(removed) > 0 {
			rows := make([]string, len(added))
			for i := range rows {
				rows[i] = cuid.New()
			}
			if _, err := tx.Exec(ctx, `SELECT gateway_project_profile.set_partners($1, $2, $3, $4, $5)`, id, rows, added, removed, now); err != nil {
				return fmt.Errorf("projectprofile: saving the partners: %w", err)
			}
			if err := record(ctx, tx, p, "project.partners_changed", id, "", map[string]any{"added": anys(added), "removed": anys(removed)}, o, now); err != nil {
				return err
			}
		}
		if len(moved) == 0 {
			return nil
		}
		targets, err := json.Marshal(next.stored)
		if err != nil {
			return err
		}
		var found bool
		err = tx.QueryRow(ctx, `SELECT gateway_project_profile.save_details($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, id, next.name,
			orNil(next.code), next.category, targets, orNil(next.intervention), orNil(next.startFY), orNil(next.endFY), next.ceiling, next.focus, now).Scan(&found)
		var pg *pgconn.PgError
		switch {
		case errors.As(err, &pg) && pg.Code == "23505":
			return refuse("Project code '%s' is already in use.", next.code)
		case errors.As(err, &pg) && pg.Code == "22001":
			return &Refused{"One of these is too long to save. Shorten the name, the code or the measurement years."}
		case err != nil:
			return fmt.Errorf("projectprofile: saving the project: %w", err)
		case !found:
			return &Refused{projectNotFound}
		}
		return record(ctx, tx, p, "project_update", id, "", moved, o, now)
	})
	if err != nil {
		return "", err
	}
	return "Project saved.", nil
}

// partnerChanges is set_partners' reading: the partners to link and unlink.
func (s *Service) partnerChanges(ctx context.Context, id string, wanted []string) (added, removed []string, err error) {
	var known, current []string
	if err := s.db.QueryRow(ctx, `SELECT ARRAY(SELECT id FROM partner WHERE id = ANY($2) AND deleted_at IS NULL ORDER BY id),
  ARRAY(SELECT partner_id FROM project_partner_assignment WHERE project_id = $1 ORDER BY partner_id)`, id, wanted).Scan(&known, &current); err != nil {
		return nil, nil, fmt.Errorf("projectprofile: reading the partners: %w", err)
	}
	if len(known) != len(wanted) {
		return nil, nil, &Refused{"One of the chosen partners no longer exists."}
	}
	added = slices.DeleteFunc(slices.Clone(known), func(x string) bool { return slices.Contains(current, x) })
	removed = slices.DeleteFunc(slices.Clone(current), func(x string) bool { return slices.Contains(known, x) })
	return added, removed, nil
}

// ── Deleting ────────────────────────────────────────────────────────────────

// remove is services.delete_project.
func (s *Service) remove(ctx context.Context, p auth.Principal, id, reason string, o activities.Origin) (string, error) {
	pr, err := s.owned(ctx, p, id)
	if err != nil {
		return "", err
	}
	released := []string{}
	err = s.write(ctx, func(tx pgx.Tx, now time.Time) error {
		var raw []byte
		if err := tx.QueryRow(ctx, `SELECT gateway_project_profile.remove($1, $2)`, id, now).Scan(&raw); err != nil {
			return fmt.Errorf("projectprofile: deleting the project: %w", err)
		}
		if raw == nil {
			return &Refused{projectNotFound}
		}
		var answer struct {
			Activities int      `json:"activities"`
			Released   []string `json:"released"`
		}
		if err := json.Unmarshal(raw, &answer); err != nil {
			return fmt.Errorf("projectprofile: reading the deletion's answer: %w", err)
		}
		if answer.Activities > 0 {
			return &Refused{deleteRefusal(pr.name, answer.Activities)}
		}
		released = answer.Released
		return record(ctx, tx, p, "project_delete", id, reason,
			map[string]any{"name": pr.name, "code": orNil(pr.code), "schoolsReleased": anys(released)}, o, now)
	})
	if err != nil {
		return "", err
	}
	said := "Deleted '" + pr.name + "'."
	if n := len(released); n > 0 {
		said += fmt.Sprintf(" %d school%s released back to their portfolio.", n, plural(n, "", "s"))
	}
	return said, nil
}
