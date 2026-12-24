package partnerprofile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ccelead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnercapabilities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teams"
)

// The page's drawers and saves (deploy/db/partner_profile_roles.sql).

const (
	pathEdit      = "/edit-drawer"
	pathStatus    = "/status"
	pathAddMember = "/members/drawer"

	memberSchools    = "/schools"
	memberLogin      = "/login"
	memberActivate   = "/activate"
	memberDeactivate = "/deactivate"
	memberRemove     = "/remove"

	stepNew      = "/new"
	stepFollowUp = "/follow-up"
	stepShare    = "/share"

	noPage         = "You do not have permission to open this."
	partnerMissing = "Partner organisation not found."
	roleLoan       = "loan"
	// A notice's body and a subject are cut at these.
	noticeBodyMax = 500
	subjectMax    = 255
	lenderStemMax = 28
)

var (
	memberAddress     = regexp.MustCompile(`^/members/([^/]+)(/schools|/login|/activate|/deactivate|/remove)$`)
	engagementAddress = regexp.MustCompile(`^/partner-engagements/([^/]+)(/follow-up|/share)?$`)
	notCode           = regexp.MustCompile(`[^A-Z0-9]+`)
)

// Refused is what the existing application refuses, in its words. Nothing
// was written.
type Refused struct{ Message string }

func (r *Refused) Error() string { return r.Message }

func refuse(format string, args ...any) error { return &Refused{fmt.Sprintf(format, args...)} }

// said turns another service's refusal into this one's.
func said(err error) error {
	var team *teams.Refused
	var account *accounts.Refused
	switch {
	case errors.As(err, &team):
		return &Refused{team.Message}
	case errors.As(err, &account):
		return &Refused{account.Message}
	}
	return err
}

type saver struct {
	pool   *pgxpool.Pool
	push   activities.NoticePush
	live   activities.NoticePublisher
	logger *slog.Logger
}

// WithSaves lets the service save.
func (s *Service) WithSaves(pool *pgxpool.Pool, push activities.NoticePush, live activities.NoticePublisher, logger *slog.Logger) *Service {
	s.saves = &saver{pool: pool, push: push, live: live, logger: logger}
	return s
}

// target is what a drawer's or a save's path names.
type target struct {
	partner, member, step string // step is the path's last part
	engagement            string
}

// targetOf reads a path; adding is whether the roster's own form, which
// another package draws, counts.
func targetOf(path string, adding bool) (target, bool) {
	path = strings.TrimSuffix(path, "/")
	if m := engagementAddress.FindStringSubmatch(path); m != nil {
		if "/"+m[1] == stepNew {
			return target{step: stepNew}, m[2] == ""
		}
		return target{engagement: m[1], step: m[2]}, true
	}
	id, rest, ok := recordOf(path)
	if !ok {
		return target{}, false
	}
	if rest == pathEdit || rest == pathStatus || (adding && rest == pathAddMember) {
		return target{partner: id, step: rest}, true
	}
	if m := memberAddress.FindStringSubmatch(rest); m != nil {
		return target{partner: id, member: m[1], step: m[2]}, true
	}
	return target{}, false
}

// Saves is whether a save at this path is this page's.
func Saves(path string) bool {
	_, ok := targetOf(path, true)
	return ok
}

// Drawer answers the page's drawers. Served is false for a path that is not
// one of them.
func (s *Service) Drawer(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.PageDrawer, bool, error) {
	t, ok := targetOf(path, false)
	if !ok {
		return nil, false, nil
	}
	d, err := s.drawer(ctx, p, t, query)
	return d, true, err
}

func (s *Service) gate(ctx context.Context, p auth.Principal) error {
	open, err := s.opens(ctx, p)
	if err == nil && !open {
		err = &Refused{noPage}
	}
	return err
}

func (s *Service) drawer(ctx context.Context, p auth.Principal, t target, query url.Values) (*screensv1.PageDrawer, error) {
	if err := s.gate(ctx, p); err != nil {
		return nil, err
	}
	switch {
	case t.partner == "" && t.step == stepNew:
		return s.newEngagementDrawer(ctx, p, strings.TrimSpace(query.Get("partner")), strings.TrimSpace(query.Get("source")), strings.TrimSpace(query.Get("kind")))
	case t.partner == "" && t.step == "":
		e, err := s.engagement(ctx, p, t.engagement)
		if errors.Is(err, errNoEngagement) {
			return informs("Partner engagement", "Partnership record", note("This engagement is not one you can open.", "info")), nil
		}
		if err != nil {
			return nil, err
		}
		return s.engagementDrawer(ctx, p, e)
	case t.partner == "":
		e, err := s.ownEngagement(ctx, p, t.engagement)
		if err != nil {
			return nil, err
		}
		if t.step == stepFollowUp {
			return followUpDrawer(e), nil
		}
		return s.shareDrawer(e), nil
	case t.member != "":
		pt, who, m, err := s.member(ctx, p, t)
		if err != nil {
			return nil, err
		}
		switch t.step {
		case memberSchools:
			return memberSchoolsDrawer(pt, who.team, m), nil
		case memberLogin:
			return memberLoginDrawer(pt, m), nil
		}
		return confirmDrawer(t.step, m), nil
	case t.step == pathStatus:
		pt, err := s.managed(ctx, p, t.partner)
		if err != nil {
			return nil, err
		}
		return statusDrawer(pt), nil
	}
	pt, who, err := s.edited(ctx, p, t.partner)
	if err != nil {
		return nil, err
	}
	return s.editDrawer(ctx, pt, who.directory)
}

func (s *Service) partner(ctx context.Context, p auth.Principal, id string) (partner, reader, error) {
	pt, err := readPartner(ctx, s.db, id)
	if errors.Is(err, errNoPartner) {
		return pt, reader{}, &Refused{partnerMissing}
	}
	if err != nil {
		return pt, reader{}, err
	}
	who, err := s.reader(ctx, p, id)
	return pt, who, said(err)
}

// edited is the partner for someone who may edit it.
func (s *Service) edited(ctx context.Context, p auth.Principal, id string) (partner, reader, error) {
	pt, who, err := s.partner(ctx, p, id)
	if err == nil && !who.edits() {
		err = &Refused{"You may only edit your own partner organisation."}
	}
	return pt, who, err
}

// managed is the partner for someone who may activate it.
func (s *Service) managed(ctx context.Context, p auth.Principal, id string) (partner, error) {
	pt, who, err := s.partner(ctx, p, id)
	if err == nil && !who.status {
		err = &Refused{"Only an Admin or Country Director can manage partner organisations."}
	}
	return pt, err
}

// member is a person on the roster, for someone who may do what the path
// asks: removing them is the roster's managers', the rest the team lead's.
func (s *Service) member(ctx context.Context, p auth.Principal, t target) (partner, reader, teams.Member, error) {
	pt, who, err := s.partner(ctx, p, t.partner)
	if err != nil {
		return pt, who, teams.Member{}, err
	}
	switch {
	case t.step == memberRemove && !who.team.Roster:
		err = &Refused{"You may only manage the roster of a partner in your scope."}
	case t.step == memberSchools && !who.team.LeadsTeam:
		err = &Refused{"Only the organisation's Partner Admin or an Edify Admin assigns its schools to its team members."}
	case t.step != memberRemove && !who.team.LeadsTeam:
		err = &Refused{"Only the organisation's Partner Admin or an Edify Admin manages its team's logins."}
	}
	if err != nil {
		return pt, who, teams.Member{}, err
	}
	i := slices.IndexFunc(who.team.Members, func(m teams.Member) bool { return m.ID == t.member })
	if i < 0 {
		return pt, who, teams.Member{}, &Refused{"This person is not on the organisation's team."}
	}
	m := who.team.Members[i]
	if m.Login == nil && (t.step == memberActivate || t.step == memberDeactivate) {
		return pt, who, m, refuse("%s has no login yet.", m.Name)
	}
	return pt, who, m, nil
}

// values is a form's values by name; a checklist's are joined by commas.
type values map[string]string

func (v values) text(name string) string { return strings.TrimSpace(v[name]) }

func (v values) list(name string) []string {
	out := []string{}
	for _, x := range strings.Split(v[name], ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// Save makes the save one of the drawers sends: the message, or a Refused.
// Served is false for a save that is not this page's.
func (s *Service) Save(ctx context.Context, p auth.Principal, path string, query url.Values, form string, v map[string]string,
	origin activities.Origin) (message string, served bool, err error) {
	t, ok := targetOf(path, true)
	if !ok || form != "" || s.saves == nil {
		return "", false, nil
	}
	if err := s.gate(ctx, p); err != nil {
		return "", true, err
	}
	message, err = s.save(ctx, p, t, query, v, origin)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "22001" {
		err = &Refused{"One of these is too long to save. Shorten it and try again."}
	}
	return message, true, said(err)
}

func (s *Service) save(ctx context.Context, p auth.Principal, t target, query url.Values, v values, o activities.Origin) (string, error) {
	switch {
	case t.partner == "" && t.step == stepNew:
		return s.recordEngagement(ctx, p, v, o)
	case t.partner == "" && t.step == "":
		return s.updateEngagement(ctx, p, t.engagement, v, o)
	case t.partner == "" && t.step == stepFollowUp:
		return s.closeFollowUp(ctx, p, t.engagement, v.text("follow_up_note"), o)
	case t.partner == "":
		return s.share(ctx, p, t.engagement, o)
	case t.step == pathEdit:
		return s.edit(ctx, p, t.partner, v, o)
	case t.step == pathStatus:
		return s.setStatus(ctx, p, t.partner, query.Get("active") == "1", o)
	case t.step == pathAddMember:
		m, err := s.teams.AddMember(ctx, p, t.partner, teams.NewMember{Name: v["name"], Role: v["role"], Title: v["title"], Phone: v["phone"], Email: v["email"]})
		return m.Name + " added to the roster.", err
	}
	return s.changeMember(ctx, p, t, v)
}

func (s *Service) changeMember(ctx context.Context, p auth.Principal, t target, v values) (string, error) {
	_, _, m, err := s.member(ctx, p, t)
	if err != nil {
		return "", err
	}
	switch t.step {
	case memberRemove:
		return "Removed from the roster.", s.teams.RemoveMember(ctx, p, t.partner, m.ID)
	case memberActivate:
		return m.Name + " can sign in again.", s.teams.SetLoginActive(ctx, p, t.partner, m.ID, true)
	case memberDeactivate:
		return m.Name + " can no longer sign in.", s.teams.SetLoginActive(ctx, p, t.partner, m.ID, false)
	case memberSchools:
		ids := v.list("school_ids")
		slices.Sort(ids)
		ids = slices.Compact(ids)
		_, err := s.teams.SetSchools(ctx, p, t.partner, m.ID, ids)
		return fmt.Sprintf("%s now looks after %d school%s.", m.Name, len(ids), plural(len(ids), "", "s")), err
	}
	if m.Login != nil {
		return "Password reset for " + m.Name + ".", s.teams.ResetPassword(ctx, p, t.partner, m.ID, v["new_password"])
	}
	email := strings.ToLower(or(v.text("email"), m.Email))
	made, err := s.teams.CreateLogin(ctx, p, t.partner, m.ID, email, v["password"])
	if made.Invited {
		return m.Name + " was emailed an invitation to set a password.", err
	}
	return fmt.Sprintf("%s can sign in with %s and will be asked to choose a new password.", m.Name, email), err
}

// write runs one save with its audit rows, together or not at all.
func (s *Service) write(ctx context.Context, work func(pgx.Tx, time.Time) error) error {
	tx, err := s.saves.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return fmt.Errorf("partnerprofile: opening the save: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := work(tx, s.now()); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("partnerprofile: committing the save: %w", err)
	}
	return nil
}

func record(ctx context.Context, tx pgx.Tx, p auth.Principal, action, kind, id string, payload map[string]any, o activities.Origin, now time.Time) error {
	if _, err := audit.Append(ctx, tx, audit.Entry{
		Action: action, SubjectKind: audit.Text(kind), SubjectID: audit.Text(id),
		ActorID: audit.Text(p.UserID), ActorRole: audit.Text(p.ActiveRole), Success: true,
		IPAddress: audit.Text(o.IP), UserAgent: audit.Text(o.UserAgent), CorrelationID: audit.Text(o.CorrelationID),
		Payload: payload,
	}, now); err != nil {
		return fmt.Errorf("partnerprofile: writing the audit row: %w", err)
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

// orNil is an empty text stored as null.
func orNil(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// ── The organisation ───────────────────────────────────────────────────────

// auditFields is what partner.updated keeps of the record.
func (p partner) auditFields() map[string]any {
	return map[string]any{"name": p.name, "contactPerson": orNil(p.contact), "email": orNil(p.email), "phone": orNil(p.phone),
		"regionName": orNil(p.regionName), "regionNames": anys(p.regions()), "partnerRole": p.role}
}

// edit is partner_edit_drawer_view's post: services.update, and what the
// organisation does.
func (s *Service) edit(ctx context.Context, p auth.Principal, id string, v values, o activities.Origin) (string, error) {
	pt, who, err := s.edited(ctx, p, id)
	if err != nil {
		return "", err
	}
	next := pt
	next.contact, next.email, next.phone, next.notes = v.text("contact_person"), strings.ToLower(v.text("email")), v.text("phone"), v.text("notes")
	next.expertise = v.list("expertise")
	if who.directory {
		if next.name = v.text("name"); next.name == "" {
			return "", &Refused{"Organisation name is required."}
		}
		if role := v.text("partner_role"); role != "" {
			if !rules.PartnerRoles.has(role) {
				return "", &Refused{"Choose Delivery Partner or Loan Partner."}
			}
			next.role = role
		}
		next.regionNames, next.regionName = []string{}, ""
		for _, name := range v.list("region_names") {
			if !slices.ContainsFunc(next.regionNames, func(x string) bool { return strings.EqualFold(x, name) }) {
				next.regionNames = append(next.regionNames, name)
			}
		}
		if len(next.regionNames) > 0 {
			next.regionName = next.regionNames[0]
		}
		groups, err := partnercapabilities.Groups(ctx, s.db, rules.Interventions)
		if err != nil {
			return "", err
		}
		next.interventions, next.codes = partnercapabilities.Selected(groups, v.list("ssa_interventions"), v.list("activity_codes"))
		// The older single column is the first SSA intervention ticked.
		next.intervention = ""
		if i := slices.IndexFunc(next.interventions, rules.Interventions.has); i >= 0 {
			next.intervention = next.interventions[i]
		}
	}
	err = s.write(ctx, func(tx pgx.Tx, now time.Time) error {
		tag, err := tx.Exec(ctx, `
UPDATE partner SET contact_person = $2, email = $3, phone = $4, notes = $5, expertise_areas = $6, updated_at = $7
WHERE id = $1 AND deleted_at IS NULL`, id, next.contact, next.email, next.phone, next.notes, next.expertise, now)
		if err != nil {
			return fmt.Errorf("partnerprofile: saving the partner: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return &Refused{partnerMissing}
		}
		if who.directory {
			if _, err := tx.Exec(ctx, `
UPDATE partner SET name = $2, partner_role = $3, region_names = $4, region_name = $5, ssa_intervention = $6, ssa_interventions = $7, activity_codes = $8
WHERE id = $1`, id, next.name, next.role, next.regionNames, orNil(next.regionName), orNil(next.intervention), next.interventions, next.codes); err != nil {
				return fmt.Errorf("partnerprofile: saving what the partner does: %w", err)
			}
			if next.role == roleLoan && next.lender == "" {
				if err := linkLender(ctx, tx, p, next, now); err != nil {
					return err
				}
			}
		}
		return record(ctx, tx, p, "partner.updated", "partner", id, map[string]any{"previous": pt.auditFields(), "new": next.auditFields()}, o, now)
	})
	if err != nil {
		return "", err
	}
	return next.name + " saved.", nil
}

// linkLender is loan_partner.link_loan_lender: a Loan Partner is one of the
// loan workflow's lenders, the one of its name or a new one.
func linkLender(ctx context.Context, tx pgx.Tx, p auth.Principal, pt partner, now time.Time) error {
	var lender string
	err := tx.QueryRow(ctx, `
SELECT m.id FROM bt_mfi_organization m WHERE upper(m.name) = upper($1) AND m.deleted_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM partner x WHERE x.loan_lender_id = m.id) ORDER BY m.name LIMIT 1`, pt.name).Scan(&lender)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bt_mfi_organization WHERE upper(name) = upper($1))`, pt.name).Scan(&taken); err != nil {
			return fmt.Errorf("partnerprofile: reading the lenders: %w", err)
		}
		if taken {
			return refuse("The loan workflow already has a lender named '%s' that cannot be linked: it belongs to another partner or was removed. "+
				"Rename the partner or the lender first.", pt.name)
		}
		code, err := lenderCode(ctx, tx, pt.name)
		if err != nil {
			return err
		}
		lender = cuid.New()
		if _, err := tx.Exec(ctx, `
INSERT INTO bt_mfi_organization (id, created_at, updated_at, source, environment, code, name, country_code, contact_name, contact_email, contact_phone,
  active, data_sharing_agreement_active, onboarded_by, onboarded_at)
VALUES ($1, $2, $2, 'manual_upload', 'production', $3, $4, 'UG', $5, $6, $7, true, false, $8, $2)`,
			lender, now, code, pt.name, pt.contact, pt.email, pt.phone, p.UserID); err != nil {
			return fmt.Errorf("partnerprofile: adding the lender: %w", err)
		}
	case err != nil:
		return fmt.Errorf("partnerprofile: reading the lender: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE partner SET loan_lender_id = $2 WHERE id = $1`, pt.id, lender); err != nil {
		return fmt.Errorf("partnerprofile: linking the lender: %w", err)
	}
	return nil
}

// lenderCode is _lender_code: the name as a code, numbered when it is taken.
func lenderCode(ctx context.Context, tx pgx.Tx, name string) (string, error) {
	stem := strings.Trim(notCode.ReplaceAllString(strings.ToUpper(name), "-"), "-")
	stem = or(strings.Trim(stem[:min(len(stem), lenderStemMax)], "-"), "LOAN-PARTNER")
	code := stem
	for n := 2; ; n++ {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bt_mfi_organization WHERE code = $1)`, code).Scan(&taken); err != nil {
			return "", fmt.Errorf("partnerprofile: reading the lenders' codes: %w", err)
		}
		if !taken {
			return code, nil
		}
		code = fmt.Sprintf("%s-%d", stem, n)
	}
}

// setStatus is services.set_partner_status.
func (s *Service) setStatus(ctx context.Context, p auth.Principal, id string, active bool, o activities.Origin) (string, error) {
	pt, err := s.managed(ctx, p, id)
	if err != nil {
		return "", err
	}
	action, did := "partner.deactivated", "deactivated"
	if active {
		action, did = "partner.activated", "activated"
	}
	err = s.write(ctx, func(tx pgx.Tx, now time.Time) error {
		tag, err := tx.Exec(ctx, `UPDATE partner SET active_status = $2, updated_at = $3 WHERE id = $1 AND deleted_at IS NULL AND active_status <> $2`, id, active, now)
		if err != nil {
			return fmt.Errorf("partnerprofile: saving the partner's status: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return record(ctx, tx, p, action, "partner", id, map[string]any{"name": pt.name}, o, now)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("'%s' %s.", pt.name, did), nil
}

// ── The engagement log ─────────────────────────────────────────────────────

// ownEngagement is own_engagement: a record, for whoever recorded it.
func (s *Service) ownEngagement(ctx context.Context, p auth.Principal, id string) (engagement, error) {
	e, err := s.engagement(ctx, p, id)
	switch {
	case errors.Is(err, errNoEngagement):
		return e, &Refused{"Engagement not found."}
	case err == nil && e.author != p.UserID:
		return e, &Refused{"Only the person who recorded an engagement changes it."}
	}
	return e, err
}

func dateOf(value, label string) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	t, err := time.Parse(time.DateOnly, value[:min(len(value), 10)])
	if err != nil {
		return nil, refuse("Enter %s as a date.", label)
	}
	return &t, nil
}

// cleaned is _clean: the record a form asks for over was (the zero
// engagement for a new one), or the first refusal.
func (s *Service) cleaned(ctx context.Context, p auth.Principal, was engagement, v values) (engagement, error) {
	e := was
	if e.kind = v.text("kind"); !rules.EngagementKinds.has(e.kind) {
		return e, &Refused{"Choose what kind of engagement this was."}
	}
	e.partner = or(v.text("partner_id"), was.partner)
	var active bool
	err := s.db.QueryRow(ctx, `SELECT name, active_status FROM partner WHERE id = $1 AND deleted_at IS NULL`, e.partner).Scan(&e.partnerName, &active)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return e, &Refused{"Choose the training partner you engaged."}
	case err != nil:
		return e, fmt.Errorf("partnerprofile: reading the partner engaged: %w", err)
	case e.partner != was.partner && !active:
		return e, refuse("%s is inactive; choose an active partner.", e.partnerName)
	}
	held, err := dateOf(v.text("held_on"), "the date it was held")
	switch {
	case err != nil:
		return e, err
	case held == nil:
		return e, &Refused{"Enter the date it was held."}
	case held.After(s.today()):
		return e, &Refused{"Record an engagement once it has happened: choose today or an earlier date."}
	}
	e.held = *held
	if e.due, err = dateOf(v.text("follow_up_due"), "the follow-up date"); err != nil {
		return e, err
	}
	if e.due != nil && e.due.Before(e.held) {
		return e, &Refused{"The follow-up date cannot be before the engagement."}
	}
	if e.subject = cut(v.text("subject"), subjectMax); e.subject == "" {
		return e, &Refused{"Give the engagement a subject."}
	}
	e.notes, e.improvements = v.text("notes"), v.text("agreed_improvements")
	if e.due != nil && e.improvements == "" {
		return e, &Refused{"Say which improvements were agreed — the follow-up checks on them."}
	}
	if e.source = v.text("source_engagement_id"); e.source != "" && e.source != was.source {
		found, err := ccelead.PartnerObservations(ctx, s.db, p, e.partner, e.source, 1)
		if err != nil {
			return e, err
		}
		if len(found) == 0 {
			return e, refuse("Choose a Regional Lead observation of a training %s delivered.", e.partnerName)
		}
	}
	return e, nil
}

func cut(v string, n int) string {
	if r := []rune(v); len(r) > n {
		return string(r[:n])
	}
	return v
}

func (s *Service) recordEngagement(ctx context.Context, p auth.Principal, v values, o activities.Origin) (string, error) {
	if !records(p) {
		return "", &Refused{recordersOnly}
	}
	e, err := s.cleaned(ctx, p, engagement{}, v)
	if err != nil {
		return "", err
	}
	var country string
	err = s.db.QueryRow(ctx, `SELECT COALESCE(btrim(country), '') FROM staff_profile WHERE user_id = $1 ORDER BY id LIMIT 1`, p.UserID).Scan(&country)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("partnerprofile: reading the recorder's country: %w", err)
	}
	e.id = cuid.New()
	err = s.write(ctx, func(tx pgx.Tx, now time.Time) error {
		if _, err := tx.Exec(ctx, `
INSERT INTO partner_engagement (id, created_at, updated_at, author_id, author_role, country, partner_id, kind, held_on, fy, subject, notes, agreed_improvements,
  follow_up_due, follow_up_note, source_engagement_id)
VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, '', $14)`,
			e.id, now, p.UserID, p.ActiveRole, country, e.partner, e.kind, e.held, schooldirectory.OperationalFY(e.held), e.subject, e.notes, e.improvements,
			e.due, orNil(e.source)); err != nil {
			return fmt.Errorf("partnerprofile: recording the engagement: %w", err)
		}
		return s.auditEngagement(ctx, tx, p, "partner.engagement_recorded", e, map[string]any{"kind": e.kind, "held_on": e.held.Format(time.DateOnly)}, o, now)
	})
	if err != nil {
		return "", err
	}
	return "Engagement with " + e.partnerName + " recorded.", nil
}

func (s *Service) auditEngagement(ctx context.Context, tx pgx.Tx, p auth.Principal, action string, e engagement, more map[string]any, o activities.Origin, now time.Time) error {
	payload := map[string]any{"partner_id": e.partner}
	for k, x := range more {
		payload[k] = x
	}
	return record(ctx, tx, p, action, "PartnerEngagement", e.id, payload, o, now)
}

const noLongerChanges = "This engagement was shared with the partner or its follow-up is closed, so it can no longer be changed."

func (s *Service) updateEngagement(ctx context.Context, p auth.Principal, id string, v values, o activities.Origin) (string, error) {
	was, err := s.ownEngagement(ctx, p, id)
	if err != nil {
		return "", err
	}
	if !was.editable() {
		return "", &Refused{noLongerChanges}
	}
	e, err := s.cleaned(ctx, p, was, v)
	if err != nil {
		return "", err
	}
	return "Engagement updated.", s.change(ctx, p, "partner.engagement_updated", e, noLongerChanges, o, `
UPDATE partner_engagement SET partner_id = $3, kind = $4, held_on = $5, fy = $6, subject = $7, notes = $8, agreed_improvements = $9, follow_up_due = $10,
  source_engagement_id = $11, updated_at = $2
WHERE id = $1 AND follow_up_done_at IS NULL AND shared_with_partner_at IS NULL`,
		e.partner, e.kind, e.held, schooldirectory.OperationalFY(e.held), e.subject, e.notes, e.improvements, e.due, orNil(e.source))
}

// change writes one record's change and its audit row; none means the
// record moved on since it was read.
func (s *Service) change(ctx context.Context, p auth.Principal, action string, e engagement, none string, o activities.Origin, sql string, args ...any) error {
	return s.write(ctx, func(tx pgx.Tx, now time.Time) error {
		tag, err := tx.Exec(ctx, sql, append([]any{e.id, now}, args...)...)
		if err != nil {
			return fmt.Errorf("partnerprofile: saving the engagement: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return &Refused{none}
		}
		return s.auditEngagement(ctx, tx, p, action, e, nil, o, now)
	})
}

func (s *Service) closeFollowUp(ctx context.Context, p auth.Principal, id, finding string, o activities.Origin) (string, error) {
	const closed = "The follow-up is already closed."
	e, err := s.ownEngagement(ctx, p, id)
	switch {
	case err != nil:
		return "", err
	case e.due == nil:
		return "", &Refused{"This engagement has no follow-up to close."}
	case e.done != nil:
		return "", &Refused{closed}
	case finding == "":
		return "", &Refused{"Say what the follow-up found: were the agreed improvements made?"}
	}
	return "Follow-up with " + e.partnerName + " closed.", s.change(ctx, p, "partner.engagement_follow_up_done", e, closed, o,
		`UPDATE partner_engagement SET follow_up_done_at = $2, follow_up_note = $3, updated_at = $2 WHERE id = $1 AND follow_up_done_at IS NULL`, finding)
}

func (s *Service) share(ctx context.Context, p auth.Principal, id string, o activities.Origin) (string, error) {
	e, err := s.ownEngagement(ctx, p, id)
	switch {
	case err != nil:
		return "", err
	case e.shared != nil:
		return "", &Refused{alreadyShared}
	case e.partnerLogin == "":
		return "", &Refused{noLoginToShare(e.partnerName)}
	}
	if err := s.change(ctx, p, "partner.engagement_shared", e, alreadyShared, o,
		`UPDATE partner_engagement SET shared_with_partner_at = $2, updated_at = $2 WHERE id = $1 AND shared_with_partner_at IS NULL`); err != nil {
		return "", err
	}
	body := e.subject
	if e.improvements != "" {
		body += " — agreed: " + e.improvements
	}
	// The record is shared whether or not its notice goes out.
	if err := activities.SendNotices(ctx, s.saves.pool, s.saves.push, s.saves.live, s.saves.logger, s.now(), e.partner, "", o, activities.Notice{
		Title: or(p.Name, "Edify") + " shared a partnership record with " + e.partnerName, Body: cut(body, noticeBodyMax),
		Event: rules.EngagementSharedEvent, Category: "planning", ContextType: "Partner", Priority: "normal",
	}, []activities.NoticeTo{{UserID: e.partnerLogin, Route: "/partners/" + e.partner, Label: "Read Engagement"}}); err != nil && s.saves.logger != nil {
		s.saves.logger.WarnContext(ctx, "partnerprofile: the notice of a shared engagement was not sent", "engagement", e.id, "err", err)
	}
	return "Shared with " + e.partnerName + ".", nil
}
