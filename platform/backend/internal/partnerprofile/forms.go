package partnerprofile

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ccelead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnercapabilities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teams"
)

// The drawers' drawings.

func field(f *screensv1.DrawerField) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: f}}
}

func note(text, tone string) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: text, Tone: tone}}}
}

func line(text string) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Text{Text: text}}
}

func facts(pairs ...string) *screensv1.DrawerItem {
	f := &screensv1.PageFacts{}
	for i := 0; i+1 < len(pairs); i += 2 {
		f.Facts = append(f.Facts, fact(pairs[i], or(pairs[i+1], "—")))
	}
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Facts{Facts: f}}
}

func options(c choices, blank string) []*screensv1.DrawerOption {
	out := []*screensv1.DrawerOption{}
	if blank != "" {
		out = append(out, &screensv1.DrawerOption{Label: blank})
	}
	for _, x := range c {
		out = append(out, &screensv1.DrawerOption{Value: x[0], Label: x[1]})
	}
	return out
}

// form is a drawer that saves; informs one that only says something.
func form(title, subtitle, submit string, required bool, items ...*screensv1.DrawerItem) *screensv1.PageDrawer {
	return &screensv1.PageDrawer{Title: title, Subtitle: subtitle, Items: items, HasRequired: required, CanSubmit: true, SubmitLabel: submit, CancelLabel: "Cancel"}
}

func informs(title, subtitle string, items ...*screensv1.DrawerItem) *screensv1.PageDrawer {
	return &screensv1.PageDrawer{Title: title, Subtitle: subtitle, Items: items, CancelLabel: "Close"}
}

// ── The organisation ───────────────────────────────────────────────────────

// regionChoices is _region_choices: every region, and any the organisation
// has that the list no longer does; those it has, under the list's spelling.
func (s *Service) regionChoices(ctx context.Context, stored []string) (offered, selected []string, err error) {
	rows, err := s.db.Query(ctx, `SELECT name FROM region ORDER BY name`)
	if err != nil {
		return nil, nil, fmt.Errorf("partnerprofile: reading the regions: %w", err)
	}
	if offered, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return nil, nil, fmt.Errorf("partnerprofile: reading a region: %w", err)
	}
	known := len(offered)
	for _, name := range stored {
		if i := slices.IndexFunc(offered[:known], func(x string) bool { return strings.EqualFold(x, name) }); i >= 0 {
			name = offered[i]
		} else {
			offered = append(offered, name)
		}
		selected = append(selected, name)
	}
	return offered, selected, nil
}

// editDrawer is edit_drawer.html: Edify's side of the record also says what
// kind of partner it is, where it works and what it delivers.
func (s *Service) editDrawer(ctx context.Context, pt partner, directory bool) (*screensv1.PageDrawer, error) {
	items := []*screensv1.DrawerItem{}
	if directory {
		regions, selected, err := s.regionChoices(ctx, pt.regions())
		if err != nil {
			return nil, err
		}
		groups, err := partnercapabilities.Groups(ctx, s.db, rules.Interventions)
		if err != nil {
			return nil, err
		}
		items = append(items,
			field(&screensv1.DrawerField{Name: "name", Label: "Organisation name", Kind: "text", Value: pt.name, Required: true, MaxLength: proto.Int32(255)}),
			field(&screensv1.DrawerField{Name: "partner_role", Label: "Partner role", Kind: "select", Value: pt.role, Required: true,
				Options: options(rules.PartnerRoles, ""),
				Help:    "A Loan Partner lends through the loan workflow and is not handed school visits or trainings."}),
			partnercapabilities.RegionsItem(regions, selected),
			line("Tick everything it delivers. An intervention on its own is enough."))
		items = append(items, partnercapabilities.Items(groups, pt.covers(), pt.codes)...)
	} else {
		does := or(strings.Join(pt.interventionLabels(), ", "), "General support")
		if len(pt.activities) > 0 {
			does += " (" + strings.Join(pt.activities, " · ") + ")"
		}
		items = append(items, facts("Regions", or(strings.Join(pt.regions(), ", "), "Not assigned"), "Interventions and activities", does),
			note("Regions, interventions and activities are set by Edify. Ask your Country Director to change them.", "info"))
	}
	items = append(items,
		field(&screensv1.DrawerField{Name: "contact_person", Label: "Contact person", Kind: "text", Value: pt.contact, MaxLength: proto.Int32(255)}),
		field(&screensv1.DrawerField{Name: "phone", Label: "Phone", Kind: "tel", Value: pt.phone, MaxLength: proto.Int32(64)}),
		field(&screensv1.DrawerField{Name: "email", Label: "Email", Kind: "email", Value: pt.email, MaxLength: proto.Int32(254)}),
		field(&screensv1.DrawerField{Name: "expertise", Label: "Expertise", Kind: "text", Value: strings.Join(pt.expertise, ", "),
			Placeholder: "e.g. Literacy, leadership training"}),
		field(&screensv1.DrawerField{Name: "notes", Label: "Notes", Kind: "textarea", Value: pt.notes}))
	return form("Edit "+pt.name, "", "Save details", directory, items...), nil
}

// statusDrawer asks before the organisation starts or stops receiving work.
func statusDrawer(pt partner) *screensv1.PageDrawer {
	if pt.active {
		return form("Deactivate "+pt.name, "", "Deactivate", false,
			note(pt.name+" will stop receiving work. Nothing it has already done or been given is changed.", "warning"))
	}
	return form("Activate "+pt.name, "", "Activate", false, note(pt.name+" will be able to receive work.", "info"))
}

// ── Its people ─────────────────────────────────────────────────────────────

func memberLoginDrawer(pt partner, m teams.Member) *screensv1.PageDrawer {
	if m.Login == nil {
		return form("Set up a login for "+m.Name, pt.name, "Create login", true,
			line(m.Name+" will sign in to see and deliver "+pt.name+"'s work. Adding people, their logins and who looks after which school stay with the Partner Admin."),
			field(&screensv1.DrawerField{Name: "email", Label: "Login email", Kind: "email", Value: m.Email, Required: true}),
			field(&screensv1.DrawerField{Name: "password", Label: "Password (optional)", Kind: "password",
				Help: "Leave blank to email an invitation and let them set their own. A password set here must be changed at first sign-in."}))
	}
	state := "Deactivated"
	switch {
	case m.Login.IsActive:
		state = "Active"
	case m.Login.Status == "pending_invited":
		state = "Invited, password not set yet"
	}
	return form("Login of "+m.Name, pt.name+" · "+m.Login.Email, "Reset password", true, line("Status: "+state),
		field(&screensv1.DrawerField{Name: "new_password", Label: "New password", Kind: "password", Required: true,
			Help: m.Name + " signs in with it once and is then asked to choose their own. Any session they have open is signed out."}))
}

func memberSchoolsDrawer(pt partner, team teams.PartnerTeam, m teams.Member) *screensv1.PageDrawer {
	title, subtitle := "Schools for "+m.Name, fmt.Sprintf("%s · %d school%s assigned to the organisation", pt.name, len(team.Schools), plural(len(team.Schools), "", "s"))
	if len(team.Schools) == 0 {
		return informs(title, subtitle, note("No schools assigned to this organisation yet. A school can be given to a team member once it has been handed to the organisation.", "info"))
	}
	names, mine := map[string]string{}, []string{}
	for _, x := range team.Members {
		names[x.ID] = x.Name
	}
	list := make([]*screensv1.DrawerOption, len(team.Schools))
	for i, h := range team.Schools {
		detail := []string{}
		if h.District != "" {
			detail = append(detail, h.District)
		}
		switch h.MemberID {
		case m.ID:
			mine = append(mine, h.ID)
		case "":
			detail = append(detail, "no team member yet")
		default:
			detail = append(detail, "now with "+names[h.MemberID])
		}
		list[i] = &screensv1.DrawerOption{Value: h.ID, Label: h.Name, Detail: strings.Join(detail, " · ")}
	}
	return form(title, subtitle, "Save schools", false,
		line("Tick the schools "+m.Name+" looks after. Their name goes on the work at each school that names nobody yet, and is offered first when a visit is dated."),
		field(&screensv1.DrawerField{Name: "school_ids", Label: "Schools assigned to " + pt.name, Kind: "checklist", Value: strings.Join(mine, ","), Options: list}))
}

// confirmDrawer asks before one of the roster's own changes.
func confirmDrawer(which string, m teams.Member) *screensv1.PageDrawer {
	switch which {
	case memberDeactivate:
		return form("Deactivate the login of "+m.Name, "", "Deactivate login", false, note(m.Name+" will no longer be able to sign in.", "warning"))
	case memberActivate:
		return form("Activate the login of "+m.Name, "", "Activate login", false, note(m.Name+" will be able to sign in again.", "info"))
	}
	text := m.Name + " leaves the roster, and the schools they look after go back to nobody."
	if m.Login != nil && m.Login.IsActive {
		text += " Their login stops working."
	}
	return form("Remove "+m.Name, "", "Remove", false, note(text, "danger"))
}

// ── The engagement log ─────────────────────────────────────────────────────

const recordersOnly = "Only a Programme Lead or the Country Director records partner engagements."

// recordablePartners is recordable_partners: every active organisation.
func (s *Service) recordablePartners(ctx context.Context) (choices, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name FROM partner WHERE deleted_at IS NULL AND active_status ORDER BY name LIMIT 500`)
	if err != nil {
		return nil, fmt.Errorf("partnerprofile: reading the partners: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) ([2]string, error) {
		var c [2]string
		err := row.Scan(&c[0], &c[1])
		return c, err
	})
}

func day(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// engagementFields is _fields: a new record's (with the zero engagement's
// partner, kind and source chosen for it) or one being changed.
func (s *Service) engagementFields(ctx context.Context, p auth.Principal, e engagement) ([]*screensv1.DrawerItem, error) {
	partners, err := s.recordablePartners(ctx)
	if err != nil {
		return nil, err
	}
	if e.id != "" && !partners.has(e.partner) {
		partners = append(choices{{e.partner, e.partnerName}}, partners...)
	}
	observed, err := ccelead.PartnerObservations(ctx, s.db, p, e.partner, "", rules.ObservationOptionsLimit)
	if err != nil {
		return nil, err
	}
	answers := choices{}
	if e.id != "" && e.source != "" && !slices.ContainsFunc(observed, func(o ccelead.PartnerObservation) bool { return o.ID == e.source }) {
		answers = append(answers, [2]string{e.source, e.sourceSubject})
	}
	for _, o := range observed {
		answers = append(answers, [2]string{o.ID, o.Label})
	}
	items := []*screensv1.DrawerItem{
		field(&screensv1.DrawerField{Name: "partner_id", Label: "Training partner", Kind: "select", Value: e.partner, Required: true, Options: options(partners, "Choose a partner")}),
		field(&screensv1.DrawerField{Name: "kind", Label: "Kind of engagement", Kind: "select", Value: e.kind, Required: true, Options: options(rules.EngagementKinds, "Choose a kind")}),
		field(&screensv1.DrawerField{Name: "held_on", Label: "Held on", Kind: "date", Value: day(&e.held), Required: true, MaxDate: s.today().Format(time.DateOnly)}),
		field(&screensv1.DrawerField{Name: "subject", Label: "Subject", Kind: "text", Value: e.subject, Required: true, MaxLength: proto.Int32(255),
			Placeholder: "e.g. Quarterly review of Term 2 trainings"}),
		field(&screensv1.DrawerField{Name: "notes", Label: "Notes", Kind: "textarea", Value: e.notes, Help: "What was discussed and what you observed."}),
		field(&screensv1.DrawerField{Name: "agreed_improvements", Label: "Agreed improvements", Kind: "textarea", Value: e.improvements,
			Help: "What the partner agreed to change. Required with a follow-up date."}),
		field(&screensv1.DrawerField{Name: "follow_up_due", Label: "Follow up by", Kind: "date", Value: day(e.due), Help: "When you will check the agreed improvements were made."}),
	}
	if len(answers) > 0 {
		items = append(items, field(&screensv1.DrawerField{Name: "source_engagement_id", Label: "Regional Lead observation it answers", Kind: "select", Value: e.source,
			Options: options(answers, "None"), Help: "An observation of a training this partner delivered."}))
	}
	return items, nil
}

func (s *Service) newEngagementDrawer(ctx context.Context, p auth.Principal, partnerID, source, kind string) (*screensv1.PageDrawer, error) {
	const title, subtitle = "Record a partner engagement", "Partnership and capacity building with a training partner"
	if !records(p) {
		return informs(title, subtitle, note(recordersOnly, "info")), nil
	}
	if !rules.EngagementKinds.has(kind) {
		kind = ""
	}
	items, err := s.engagementFields(ctx, p, engagement{partner: partnerID, source: source, kind: kind, held: s.today()})
	if err != nil {
		return nil, err
	}
	return form(title, subtitle, "Record engagement", true, append([]*screensv1.DrawerItem{note("Record a meeting once it has happened. Agree improvements "+
		"with a follow-up date and the follow-up comes back to your To-Do list.", "info")}, items...)...), nil
}

// engagementFacts is _facts.
func (s *Service) engagementFacts(e engagement) *screensv1.DrawerItem {
	state, _ := partneroversight.FollowUpState(e.due, e.done != nil, s.today())
	pairs := []string{"Partner", e.partnerName, "Kind", e.kindLabel(), "Held on", e.held.Format(dayText), "Subject", e.subject, "Notes", e.notes,
		"Agreed improvements", e.improvements, "Follow-up", state}
	if e.finding != "" {
		pairs = append(pairs, "Follow-up finding", e.finding)
	}
	if e.source != "" {
		pairs = append(pairs, "Regional Lead observation", e.sourceSubject)
	}
	return facts(append(pairs, "Shared with the partner", or(e.sharedDay(), "Not shared"))...)
}

func (s *Service) engagementDrawer(ctx context.Context, p auth.Principal, e engagement) (*screensv1.PageDrawer, error) {
	const title = "Partner engagement"
	subtitle := e.partnerName + " · " + e.held.Format(dayText)
	if e.author != p.UserID || !e.editable() {
		return informs(title, subtitle, s.engagementFacts(e)), nil
	}
	items, err := s.engagementFields(ctx, p, e)
	if err != nil {
		return nil, err
	}
	return form(title, subtitle, "Save changes", true, append([]*screensv1.DrawerItem{note("You can change this record until you share it with the partner "+
		"or close its follow-up.", "info")}, items...)...), nil
}

func followUpDrawer(e engagement) *screensv1.PageDrawer {
	const title = "Close the follow-up"
	subtitle := e.partnerName + " · " + e.subject
	if e.due == nil || e.done != nil {
		return informs(title, subtitle, note("This engagement has no open follow-up.", "info"))
	}
	return form(title, subtitle, "Close follow-up", true, facts("Agreed improvements", e.improvements, "Follow up by", e.due.Format(dayText)),
		field(&screensv1.DrawerField{Name: "follow_up_note", Label: "What the follow-up found", Kind: "textarea", Required: true,
			Help: "Were the agreed improvements made? What happens next?"}))
}

func (s *Service) shareDrawer(e engagement) *screensv1.PageDrawer {
	const title = "Share with the partner"
	subtitle := e.partnerName + " · " + e.subject
	switch {
	case e.shared != nil:
		return informs(title, subtitle, note(alreadyShared, "info"))
	case e.partnerLogin == "":
		return informs(title, subtitle, note(noLoginToShare(e.partnerName), "info"))
	}
	return form(title, subtitle, "Share with the partner", false, note("The partner's login is notified and reads this record on its profile. "+
		"Once shared, the record can no longer be changed.", "warning"), s.engagementFacts(e))
}

const alreadyShared = "This engagement is already shared with the partner."

func noLoginToShare(name string) string {
	return name + " has no login on the platform, so the record cannot reach them here. Share the agreed improvements with them directly."
}
