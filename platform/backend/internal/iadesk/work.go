// Package iadesk is Impact Assessment's decisions saved through Go: staff
// and partner work verified or returned, a partner's SSA visit completed,
// duplicate flags decided and the second look at a sample
// (apps.activities.ia_services, services.ia_confirm and
// verification_sampling, with their views).
package iadesk

import (
	"errors"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssadesk"
)

const (
	awaiting       = "awaiting_ia_verification"
	partnerWork    = "partner"
	verifyRight    = "ia.verify"
	directorRole   = "CountryDirector"
	accountantRole = "Accountant"

	gone         = "Activity not found."
	notWaiting   = "Activity is not awaiting IA verification"
	mayNotVerify = "Only Impact Assessment can verify an activity."
	ownWork      = "You cannot verify your own field work."
	pickReason   = "Please select at least one return reason."
	sayWhy       = "Say why you are returning it, so the officer knows what to fix."
	leadsWork    = "A CCEO's completion is verified by their Program Lead, on Completion Reviews."
	mayNotDecide = "Only Impact Assessment or this activity's monitoring staff member may verify or return this Partner work."
	mayNotSSA    = "Only Impact Assessment or the staff member monitoring this partner SSA Support activity may complete it."
	askID        = "Enter the Salesforce ID to complete — work is confirmed with its Salesforce entry."
	noFile       = "Cannot confirm — no partner evidence uploaded."
)

// Programs are the EdTech programs' own part of a partner's work, which
// answers nothing for any other work.
type Programs interface {
	// Shown is what the partner answered and found, and what looks wrong.
	Shown(c *desk.Call, activity string) ([]*desk.Item, error)
	// Decided marks it confirmed or returned with the work.
	Decided(c *desk.Call, activity string, confirmed bool) error
}

// Service makes the saves.
type Service struct {
	Scores   *ssadesk.Service
	Programs Programs
	// Reviews says who may judge what a colleague wrote.
	Reviews iaframework.Framework
}

func (s *Service) shown(c *desk.Call, w *work) ([]*desk.Item, error) {
	if s.Programs == nil {
		return nil, nil
	}
	return s.Programs.Shown(c, w.ID)
}

func (s *Service) decided(c *desk.Call, w *work, confirmed bool) error {
	if s.Programs == nil || w.Delivery != partnerWork {
		return nil
	}
	return s.Programs.Decided(c, w.ID, confirmed)
}

// work is one completed activity as its verifier decides it.
type work struct {
	ID, Kind, Status, Delivery, Owner, Monitor, Partner string
	School, SchoolCode, SchoolName, SchoolType, Cluster string
	FY, Focus, Purpose, RecordType, Profile, Salesforce string
	NotCollected                                        string
	SSA, Files, FollowUp, FollowUpScored, LeadVerified  bool
	FilesReturned, Heads                                int
	Delivered, Planned, Scheduled                       *time.Time
	Started, Submitted                                  *time.Time
	Learners                                            *int
	PartnerName, PartnerUser, Verification              string
	Online                                              bool
}

const workSQL = `SELECT a.id, a.activity_type, a.status, COALESCE(a.delivery_type, ''), COALESCE(a.responsible_staff_id, ''), COALESCE(a.monitored_by_staff_id, ''),
  COALESCE(a.assigned_partner_id, ''), COALESCE(a.school_id, ''), COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(s.school_type, ''), COALESCE(cl.name, ''),
  COALESCE(a.fy, ''), COALESCE(a.focus_intervention, ''), COALESCE(a.purpose_type, ''), COALESCE(a.salesforce_record_type_snapshot, ''),
  COALESCE(a.evidence_profile_snapshot, ''), TRIM(COALESCE(a.salesforce_activity_id, '')), TRIM(COALESCE(a.ssa_not_collected_reason, '')),
  a.ssa_collection_expected, EXISTS (SELECT 1 FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined), f.id IS NOT NULL,
  COALESCE(f.focus_intervention, '') <> '' OR COALESCE(f.purpose_intervention, '') <> '',
  a.delivery_type IS DISTINCT FROM 'partner' AND EXISTS (SELECT 1 FROM staff_profile sp LEFT JOIN "user" u ON u.id = sp.user_id
    WHERE (sp.id = a.responsible_staff_id OR sp.user_id = a.responsible_staff_id) AND sp.deleted_at IS NULL AND (u.roles && ARRAY['CCEO', 'Program Lead']::varchar[]
      OR EXISTS (SELECT 1 FROM staff_supervisor_assignment l JOIN staff_profile sv ON sv.id = l.supervisor_id JOIN "user" su ON su.id = sv.user_id
        WHERE l.supervisee_id = sp.id AND sv.deleted_at IS NULL AND su.roles @> ARRAY['Program Lead']::varchar[]))),
  (SELECT count(*) FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined AND e.status IN ('returned', 'rejected'))::int,
  (COALESCE(a.teachers_attended, 0) + COALESCE(a.leaders_attended, 0) + COALESCE(a.other_participants, 0))::int,
  a.actual_delivery_date::timestamptz, a.planned_date::timestamptz, a.scheduled_date, a.execution_started_at, a.submitted_to_ia_at, s.enrollment,
  COALESCE(p.name, ''), COALESCE(p.user_id, ''), COALESCE(a.ia_verification_status, ''), COALESCE(a.programme_delivery_mode, '') = 'online'
 FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id
 LEFT JOIN activity f ON f.id = a.follow_up_of_activity_id LEFT JOIN partner p ON p.id = a.assigned_partner_id
WHERE a.deleted_at IS NULL AND a.id = $1`

func read(c *desk.Call, id, where string, args ...any) (*work, error) {
	rows, err := desk.Rows[work](c, workSQL+where, append([]any{id}, args...)...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// inCountry reads work in the reader's country (activity_country_q); nil
// when it is not there to read.
func inCountry(c *desk.Call, id string) (*work, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, err
	}
	if scope.CountryScope && scope.Country != "" {
		return read(c, id, " AND "+schoolprofile.ActivityInCountry(2), scope.CountryIDs())
	}
	return read(c, id, "")
}

// where is the place the work happened, for a title.
func (w *work) where(otherwise string) string {
	switch {
	case w.SchoolName != "":
		return w.SchoolName
	case w.Cluster != "":
		return w.Cluster
	}
	return otherwise
}

func (w *work) kind() string { return plreview.SalesforceKind(w.RecordType, w.Kind) }
func (w *work) form() string { return plreview.UploadedFormName(w.Profile, w.Kind) }

// ssaSupport is is_partner_ssa_support_activity.
func (w *work) ssaSupport() bool {
	return w.Delivery == partnerWork && w.School != "" && (w.SSA || w.Purpose == "ssa_support" ||
		desk.Among(w.Kind, "ssa_activity", "baseline_ssa_visit", "school_visit_ssa_collection", "partner_ssa_collection"))
}

// own is whether the reader is the person responsible for the work.
func own(c *desk.Call, id string) bool {
	return id != "" && (id == c.Person.UserID || id == c.Person.StaffProfileID)
}

// mayVerify is can_verify_ia: the right itself, never over one's own work,
// or the Country Director for work an Impact Assessment officer ran.
func mayVerify(c *desk.Call, w *work) (bool, error) {
	if own(c, w.Owner) {
		return false, nil
	}
	if c.May(verifyRight) {
		return true, nil
	}
	if !c.Is(directorRole) || c.Person.ActsForLeader() || w.Owner == "" {
		return false, nil
	}
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return false, err
	}
	var officer bool
	_, err = c.One(`SELECT EXISTS (SELECT 1 FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1 AND sp.deleted_at IS NULL
  AND u.roles @> ARRAY[$2]::varchar[] AND ($3 = '' OR sp.country = $3))`, []any{w.Owner, rbac.ImpactAssessment, scope.Country}, &officer)
	return officer, err
}

// mayConfirmPartner is can_confirm_partner_activity: a verifier, or the
// staff member the work names as its monitor.
func mayConfirmPartner(c *desk.Call, w *work) (may, verifier bool, err error) {
	if w.Delivery != partnerWork {
		return false, false, nil
	}
	if verifier, err = mayVerify(c, w); err != nil || verifier {
		return verifier, verifier, err
	}
	return monitors(c, w.Monitor), false, nil
}

// monitors is whether the reader is the staff member partner work names.
func monitors(c *desk.Call, monitor string) bool {
	return c.Is("CCEO", "Program Lead", "ProjectCoordinator") && own(c, monitor)
}

// ConfirmsPartner is whether the reader may confirm partner work whose
// responsible person is owner.
func ConfirmsPartner(c *desk.Call, owner string) bool { return c.May(verifyRight) && !own(c, owner) }

// ConfirmUploaded is ia_confirm for one line of a bulk upload: partner work
// that waits for its Salesforce ID, in the reader's country.
func (s *Service) ConfirmUploaded(c *desk.Call, id, salesforceID, note string) error {
	w, err := inCountry(c, id)
	if err != nil {
		return err
	}
	if w == nil || w.Delivery != partnerWork {
		return desk.Refuse(gone)
	}
	may, _, err := mayConfirmPartner(c, w)
	if err != nil {
		return err
	}
	if !may {
		return desk.Refuse("Impact Assessment or the monitoring staff member confirms partner work.")
	}
	return s.confirm(c, w, salesforceID, note, byVerifier)
}

// hold locks the work and refuses it once it no longer waits.
func hold(c *desk.Call, id string) error {
	var waits bool
	if _, err := c.One(`SELECT gateway_desk.hold_awaiting($1)`, []any{id}, &waits); err != nil {
		return err
	}
	if !waits {
		return desk.Refuse(notWaiting)
	}
	return nil
}

// scoresEntered is assert_ssa_visit_is_verifiable: a visit planned to
// collect an SSA is only valid work once its scores are entered.
func scoresEntered(c *desk.Call, w *work) error {
	if !w.SSA {
		return nil
	}
	if w.School == "" {
		return desk.Refuse("IA Verification failed: this visit was scheduled to collect an SSA but has no school attached.")
	}
	var entered bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM ssa_record r JOIN activity a ON a.id = $1
  WHERE r.deleted_at IS NULL AND ((r.source_activity_id = a.id AND r.verification_status IN ('pending', 'confirmed'))
    OR (r.school_id = a.school_id AND r.verification_status = 'confirmed' AND ((r.date_of_ssa AT TIME ZONE '`+homecountry.ZoneName+`')::date >=
      LEAST(a.planned_date, a.actual_delivery_date, (a.execution_started_at AT TIME ZONE '`+homecountry.ZoneName+`')::date)
      OR LEAST(a.planned_date, a.actual_delivery_date, (a.execution_started_at AT TIME ZONE '`+homecountry.ZoneName+`')::date) IS NULL))))`,
		[]any{w.ID}, &entered); err != nil || entered {
		return err
	}
	why := ""
	if w.NotCollected != "" {
		why = ` The recorded reason was: "` + w.NotCollected + `".`
	}
	return desk.Refuse("%s", "IA Verification failed: this visit was scheduled to collect an SSA and no confirmed assessment was recorded for the school on "+
		"or after the visit date. An SSA visit is only valid work once the scores are entered — it can stay completed, but it cannot be verified or counted."+why)
}

// reserve is reserve_salesforce_id, with the entry's audit row.
func reserve(c *desk.Call, w *work, raw, source string) error {
	kind := w.kind()
	kept, err := activities.EntrySalesforceID(raw, kind)
	var refused *activities.Refusal
	if errors.As(err, &refused) {
		return desk.Refuse("%s", refused.Error())
	}
	if err != nil {
		return err
	}
	var answer string
	if _, err := c.One(`SELECT gateway_desk.reserve_salesforce($1, $2, $3, $4, $5, $6, $7, $8)`,
		[]any{w.ID, cuid.New(), raw, kept, kind, source, c.Person.UserID, c.Now}, &answer); err != nil {
		return err
	}
	if holder, held := strings.CutPrefix(answer, "held:"); held {
		words, err := activities.SalesforceIDHeldBy(c, c.Q, holder)
		if err != nil {
			return err
		}
		return desk.Refuse("%s", words)
	}
	var from any
	if holder, released := strings.CutPrefix(answer, "released:"); released {
		from = holder
		if err := plreview.RaiseSaved(c, c.Tx(), holder, c.Now); err != nil {
			return err
		}
	}
	w.Salesforce = kept
	return c.Audit("activity.salesforce_id_entered", "Activity", w.ID, map[string]any{"normalized_value": kept, "entry_source": source,
		"released_from_activity_id": from})
}

// confirm is _confirm_locked_activity: partner work, or a partner's SSA
// visit, verified with its Salesforce entry.
func (s *Service) confirm(c *desk.Call, w *work, salesforceID, note, source string) error {
	if err := hold(c, w.ID); err != nil {
		return err
	}
	if err := scoresEntered(c, w); err != nil {
		return err
	}
	if !w.Files {
		return desk.Refuse(noFile)
	}
	if salesforceID != "" && w.kind() != "" {
		if err := reserve(c, w, salesforceID, source); err != nil {
			return err
		}
	}
	if w.kind() != "" && w.Salesforce == "" {
		return desk.Refuse(askID)
	}
	if desk.Among(w.Kind, "core_visit", "core_training") {
		if err := coreReady(c, w); err != nil {
			return err
		}
	}
	slot := ""
	if w.Kind == "core_assessment_visit" && w.SchoolCode != "" {
		if _, err := c.One(`SELECT gateway_desk.core_id('cslot', $1, $2, 'a1')`, []any{w.SchoolCode, w.FY}, &slot); err != nil {
			return err
		}
	}
	if _, err := c.Exec(`SELECT gateway_desk.verify_work($1, $2, false, $3, $4, $5)`, w.ID, note, slot, c.Person.UserID, c.Now); err != nil {
		return err
	}
	return s.verified(c, w)
}

// coreReady is what a package's own work must carry before it is verified.
func coreReady(c *desk.Call, w *work) error {
	if w.Salesforce == "" {
		return desk.Refuse("IA Verification failed: Activity Salesforce ID is missing.")
	}
	named := w.SSA || desk.Among(w.Purpose, "ssa_support", "donor_visit", "story_gathering", "school_invitation", "social_visit") || w.FollowUp && !w.FollowUpScored
	if !named && w.Focus == "" {
		return desk.Refuse("IA Verification failed: Focus intervention not recorded.")
	}
	if w.SchoolType != "core" {
		return nil
	}
	var scored bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM ssa_record WHERE school_id = $1 AND deleted_at IS NULL AND verification_status = 'confirmed')`,
		[]any{w.School}, &scored); err != nil {
		return err
	}
	if !scored {
		return desk.Refuse("IA Verification failed: no confirmed Core Assessment / SSA score exists for this school.")
	}
	return nil
}

// verified is what follows either verification: progress, package credit
// and, for a partner's work, the money's next steps.
func (s *Service) verified(c *desk.Call, w *work) error {
	if err := plreview.Verified(c, c.Tx(), w.ID, c.Zone, c.Now); err != nil {
		return err
	}
	if err := s.decided(c, w, true); err != nil {
		return err
	}
	// A training a partner gives online is free: there is no money to clear.
	if w.Delivery == partnerWork && !w.Online {
		if err := clearance(c, w); err != nil {
			return err
		}
	}
	return c.Try(func() error {
		_, err := activities.CreditSchoolActivity(c, c.Tx(), w.ID, c.Zone, c.Now)
		return err
	})
}

// clearance is notify_partner_clearance_eligibility: Accounts may clear the
// balance, the partner is told, and told to invoice once nothing of theirs
// is outstanding.
func clearance(c *desk.Call, w *work) error {
	var cleared, advanced, outstanding bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM partner_payment WHERE activity_id = $1 AND payment_type = 'clearance'),
  EXISTS (SELECT 1 FROM partner_payment WHERE activity_id = $1 AND payment_type = 'advance'),
  EXISTS (SELECT 1 FROM activity WHERE assigned_partner_id = $2 AND deleted_at IS NULL AND scheduled_date IS NOT NULL
    AND status NOT IN ('ia_verified', 'closed', 'accountant_confirmed', 'cancelled', 'rejected', 'deferred'))`,
		[]any{w.ID, w.Partner}, &cleared, &advanced, &outstanding); err != nil || cleared {
		return err
	}
	accountants, err := desk.Column[string](c, `SELECT id FROM "user" WHERE active_role = $1 AND is_active ORDER BY created_at DESC`, accountantRole)
	if err != nil {
		return err
	}
	short, next := w.ID[:min(8, len(w.ID))], " The partner payment can now be processed."
	if advanced {
		next = " The 50% MOU advance is out — the remaining balance can now be cleared."
	}
	c.Tells(desk.Notice{Event: "partner_clearance_ready", Category: "finance", Priority: "high", Title: "Partner balance ready to clear",
		Body: "IA verified partner work (activity #" + short + ")." + next, Kind: "Activity", ID: w.ID}, accountants...)
	if w.PartnerUser == "" {
		return nil
	}
	c.Tells(desk.Notice{Event: "partner_activity_verified", Category: "finance", Priority: "normal", Title: "Work verified — awaiting payment",
		Body: "IA verified your delivery (activity #" + short + "). It now counts toward your next invoice — track it on Completed & Payments.",
		Kind: "Activity", ID: w.ID}, w.PartnerUser)
	if outstanding {
		return nil
	}
	c.Tells(desk.Notice{Event: "partner_clearance_eligible", Category: "finance", Priority: "high", Title: "Eligible for clearance — send your invoice",
		Body: "IA has verified all your assigned activities. You are eligible for clearance of the remaining balance — please send your invoice for the outstanding 50% to the accountant.",
		Kind: "Partner", ID: w.Partner}, w.PartnerUser)
	return nil
}

// sendBack is _return_for_correction, and who must act told.
func (s *Service) sendBack(c *desk.Call, w *work, note, status, reason string) error {
	if err := hold(c, w.ID); err != nil {
		return err
	}
	if _, err := c.Exec(`SELECT gateway_desk.send_work_back($1, $2, $3, false, $4)`, w.ID, status, plreview.FitNote(note), c.Now); err != nil {
		return err
	}
	if err := returned(c, w); err != nil {
		return err
	}
	if err := s.decided(c, w, false); err != nil {
		return err
	}
	to := []string{}
	if w.PartnerUser != "" {
		to = append(to, w.PartnerUser)
	}
	if w.Monitor != "" {
		to = append(to, w.Monitor)
	}
	if words := []rune(reason); len(words) > 200 {
		reason = string(words[:200])
	}
	c.Tells(desk.Notice{Event: "evidence_returned", Category: "verification", Priority: "high", Title: "Evidence returned for correction",
		Body: w.where("field work") + ": " + reason, Kind: "activity", ID: w.ID}, to...)
	return nil
}

// returned is what every return does beside the row: progress given back,
// slots and events following the new state.
func returned(c *desk.Call, w *work) error {
	if err := plreview.ReverseProgress(c, c.Tx(), w.ID, "IA returned/invalidated", c.Now); err != nil {
		return err
	}
	if err := activities.MirrorSlots(c, c.Tx(), w.ID, c.Zone, c.Now); err != nil {
		return err
	}
	return plreview.RaiseSaved(c, c.Tx(), w.ID, c.Now)
}
