package activities

// A partner's own work from its Evidence page
// (partner_views.partner_activity_start_action and
// partner_activity_submit_action): started, and handed in to Impact
// Assessment with the form it uploaded and no Salesforce ID.

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// The two forms partner work is verified from.
const (
	VisitForm      = "visit_form"
	AttendanceForm = "attendance_form"
)

const (
	partnerStartAction   = "partner_start_activity"
	partnerNotStartable  = "Activity must be scheduled before completion can start."
	partnerEvidenceFirst = "Upload the activity evidence before submitting to IA — partner evidence goes directly to IA for review."
	noEvidenceProfile    = "ADMIN_NONE"
)

// CanBeHandedIn is whether work in this state has started and is not yet with
// Impact Assessment.
func CanBeHandedIn(status string) bool { return in(completableStatuses, status) }

// NotPartnerWork is work that is not the organisation's own.
const NotPartnerWork = "This activity is not your organisation's."

func (s *Service) partnerWork(ctx context.Context, id string, partners []string) (*work, error) {
	w, err := readWork(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if w == nil || w.delivery != "partner" || w.partner == "" || !slices.Contains(partners, w.partner) {
		return nil, &Refusal{Message: NotPartnerWork, Forbidden: true}
	}
	return w, nil
}

// StartPartnerWork records the moment one of partners' activities began. It
// marks nothing complete.
func (s *Service) StartPartnerWork(ctx context.Context, p auth.Principal, id string, partners []string, origin Origin) error {
	w, err := s.partnerWork(ctx, id, partners)
	if err != nil {
		return err
	}
	if !in(startableStatuses, w.status) {
		return refuse(partnerNotStartable)
	}
	pl := &workPlan{p: p, origin: origin, now: s.now()}
	return s.inWriteTx(ctx, func(tx pgx.Tx) error {
		if err := startInTx(ctx, tx, pl, w, false); err != nil {
			return err
		}
		if err := MirrorSlots(ctx, tx, w.id, s.kampala, pl.now); err != nil {
			return err
		}
		agent := origin.UserAgent
		if agent == "" {
			agent = "unknown device"
		}
		if len(agent) > 120 {
			agent = strings.ToValidUTF8(agent[:120], "")
		}
		return s.auditInTx(ctx, tx, p, partnerStartAction, w.id, "Started from "+agent, nil, origin)
	})
}

// HandInPartnerWork sends one of partners' activities to Impact Assessment
// with what was delivered. also is kept with it, or stops it.
func (s *Service) HandInPartnerWork(ctx context.Context, p auth.Principal, id string, partners []string, form url.Values, origin Origin,
	also ...func(context.Context, pgx.Tx) error) error {
	w, err := s.partnerWork(ctx, id, partners)
	if err != nil {
		return err
	}
	if !in(completableStatuses, w.status) {
		return refuse(startFirst)
	}
	pl := &workPlan{p: p, origin: origin, now: s.now(), next: map[string]string{}, main: w}
	if pl.form, err = s.readWorkForm(form); err != nil {
		return err
	}
	// The form asks for no Salesforce ID, training or visiting school.
	pl.form.id, pl.form.visitID, pl.form.followUp, pl.form.visitors, pl.form.guests = "", "", "", false, nil
	pl.form.uncounted = pl.form.teachers+pl.form.leaders+pl.form.others == 0
	if err := s.inWriteTx(ctx, func(tx pgx.Tx) error {
		for _, keep := range also {
			if err := keep(ctx, tx); err != nil {
				return err
			}
		}
		return s.handInWork(ctx, tx, pl, w, "")
	}); err != nil {
		return err
	}
	s.afterWork(ctx, pl)
	return nil
}

// RequiredForms are the forms (evidence kinds) the activity is verified
// from (evidence.requirements.required_kinds_for_activity).
func RequiredForms(profile, kind string) []string {
	if forms, named := rules.Evidence.Profiles[profile]; named {
		return forms
	}
	return rules.Evidence.Kinds[kind]
}

// FormKind is the form an activity is verified from: its required one, else
// the one its type is completed with (form_document.form_kind).
func FormKind(profile, kind string) string {
	for _, form := range RequiredForms(profile, kind) {
		if form == VisitForm || form == AttendanceForm {
			return form
		}
	}
	if in(rules.Evidence.AttendanceTypes, kind) {
		return AttendanceForm
	}
	return VisitForm
}

// IsTrainingRecord is whether Salesforce records the work as a training,
// which is handed in with its attendance.
func IsTrainingRecord(recordType, kind string) bool {
	return salesforceKindOf(recordType, kind) == "training"
}

// FormLabel is an evidence kind's label.
func FormLabel(kind string) string { return rules.Evidence.Labels[kind] }

// partnerForm is the upload a partner's work is verified from.
func partnerForm(ctx context.Context, q Querier, w *work) error {
	var held []string
	if err := q.QueryRow(ctx, `SELECT COALESCE(array_agg(DISTINCT kind), '{}') FROM evidence_record WHERE activity_id = $1 AND NOT quarantined`,
		w.id).Scan(&held); err != nil {
		return fmt.Errorf("activities: reading the uploaded form: %w", err)
	}
	profile, _ := w.snapshot["evidence_profile_snapshot"].(string)
	if len(held) == 0 && profile != noEvidenceProfile {
		return refuse(uploadFirst)
	}
	missing := []string{}
	for _, form := range RequiredForms(profile, w.activityType) {
		if !in(held, form) {
			missing = append(missing, rules.Evidence.Labels[form])
		}
	}
	if len(missing) > 0 {
		return refuse("Required evidence missing for this activity type: %s. Upload each required document before submitting completion.",
			strings.Join(missing, ", "))
	}
	if len(held) == 0 {
		return refuse(partnerEvidenceFirst)
	}
	return nil
}
