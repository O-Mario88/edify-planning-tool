package uploadcenter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/privatestore"
)

// Refused is a save the existing application refuses, in its words. Nothing
// was written.
type Refused struct{ Message string }

func (r *Refused) Error() string { return r.Message }

func refuse(format string, args ...any) error { return &Refused{Message: fmt.Sprintf(format, args...)} }

const (
	typedNameMax       = 160
	attestationNoteMax = 512
	reviewNoteMax      = 512
	noticeBodyMax      = 400
	// agreementGone is said for an acknowledgement that no longer exists.
	agreementGone = "That acknowledgement is no longer open — it may have been replaced by a newer version of the document."
	versionGone   = "That version no longer exists."
	disagreedSaid = "Your disagreement has been recorded and sent to HR. You can change your answer at any time."
)

// Desk makes the Document Library's saves (apps.documents.services).
type Desk struct {
	DB      *pgxpool.Pool
	Files   privatestore.Store
	Scanner evidence.Scanner
	Push    activities.NoticePush
	Logger  *slog.Logger
	Now     func() time.Time
}

// save is one save in progress.
type save struct {
	*Desk
	tx     pgx.Tx
	p      auth.Principal
	origin activities.Origin
	now    time.Time
}

func (d *Desk) run(ctx context.Context, p auth.Principal, origin activities.Origin, work func(*save) error) error {
	tx, err := d.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return fmt.Errorf("uploadcenter: opening the save: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := work(&save{Desk: d, tx: tx, p: p, origin: origin, now: d.Now().UTC().Truncate(time.Microsecond)}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("uploadcenter: committing the save: %w", err)
	}
	return nil
}

func (s *save) exec(ctx context.Context, what, sql string, args ...any) error {
	if _, err := s.tx.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("uploadcenter: %s: %w", what, err)
	}
	return nil
}

// log is audit_log for the signed-in person.
func (s *save) log(ctx context.Context, action, kind, id, reason string, payload map[string]any) error {
	cover, err := audit.CoverageStamp(ctx, s.tx, s.p.UserID, s.now)
	if err != nil {
		return err
	}
	role := s.p.ActiveRole
	entry := audit.Entry{Action: action, SubjectKind: audit.Text(kind), SubjectID: audit.Text(id), ActorID: audit.Text(s.p.UserID),
		ActorRole: &role, Success: true, Payload: audit.WithStamps(payload, cover), IPAddress: audit.Text(s.origin.IP),
		UserAgent: audit.Text(s.origin.UserAgent), CorrelationID: audit.Text(s.origin.CorrelationID)}
	if reason != "" {
		entry.Reason = audit.Text(reason)
	}
	if _, err := audit.Append(ctx, s.tx, entry, s.now); err != nil {
		return fmt.Errorf("uploadcenter: auditing %s: %w", action, err)
	}
	return nil
}

// tell sends a policy notice; its link is every document event's
// (NotificationLinkResolver's own fallback).
func (s *save) tell(ctx context.Context, contextID string, users []string, n activities.Notice) error {
	if len(users) == 0 {
		return nil
	}
	to := make([]activities.NoticeTo, 0, len(users))
	for _, u := range users {
		to = append(to, activities.NoticeTo{UserID: u, Route: "/dashboard", Label: "View Dashboard"})
	}
	_, err := activities.NotifyInTxFrom(ctx, s.tx, s.Push, s.Logger, s.now, contextID, s.origin, n, to)
	return err
}

// reviewers are who reads what people say of a policy.
func (s *save) reviewers(ctx context.Context) ([]string, error) {
	rows, err := s.tx.Query(ctx, `SELECT id FROM "user" WHERE active_role IN ('HumanResources', 'CountryDirector')
  AND is_active AND deleted_at IS NULL ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading who reviews policies: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading who reviews policies: %w", err)
	}
	return list, nil
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// opened is the viewer's "documents.opened" row.
func (d *Desk) opened(ctx context.Context, p auth.Principal, a asset, v *version) error {
	return d.run(ctx, p, activities.Origin{}, func(s *save) error {
		payload := map[string]any{"version": nil}
		if v != nil {
			payload["version"] = v.number
		}
		return s.log(ctx, "documents.opened", "document", a.id, "", payload)
	})
}

// ── Saves ───────────────────────────────────────────────────────────────────

var (
	acknowledgeForm = regexp.MustCompile(`^/api/documents/acknowledge/([A-Za-z0-9_-]{1,30})(?:/(agree|disagree))?$`)
	attestForm      = regexp.MustCompile(`^/api/documents/attest/([A-Za-z0-9_-]{1,30})$`)
	lifecycleForm   = regexp.MustCompile(`^document/(submit|approve|return|publish)(?:/([A-Za-z0-9_-]{1,30}))?$`)
)

// Save makes one of the pages' saves: what was done, and where the reader
// goes next. Not served: the form is not one of these pages'.
func (d *Desk) Save(ctx context.Context, p auth.Principal, path, form string, values map[string]string, origin activities.Origin) (said, next string, served bool, err error) {
	path = strings.TrimSuffix(path, "/")
	if m := acknowledgeForm.FindStringSubmatch(form); m != nil {
		choice := m[2]
		if choice == "" {
			choice = values["choice"]
			if path == RestrictedPath {
				choice = "agree" // the page's one form changes the answer to Agree
			}
		}
		said, next, err = d.respond(ctx, p, m[1], choice, values["comment"], values["typed_full_name"], origin)
		return said, next, true, err
	}
	if m := attestForm.FindStringSubmatch(form); m != nil {
		return "Recorded that you reviewed this outside the viewer.", "", true, d.attest(ctx, p, m[1], values["note"], origin)
	}
	if path == NewDocumentPath && form == newDocumentKey {
		said, next, err = d.create(ctx, p, values, origin)
		return said, next, true, err
	}
	at := documentPath.FindStringSubmatch(path)
	if at == nil || at[2] == "" {
		return "", "", false, nil
	}
	if form == newVersionKey {
		said, err = d.addVersion(ctx, p, at[1], values, origin)
		return said, "", true, err
	}
	if m := lifecycleForm.FindStringSubmatch(form); m != nil {
		said, err = d.advance(ctx, p, at[1], m[1], m[2], values["note"], origin)
		return said, "", true, err
	}
	return "", "", false, nil
}

// EnsurePending is AcknowledgementService.ensure_pending_for: every live
// mandatory agreement whose audience holds the reader and that they have
// none for becomes theirs to answer.
func (d *Desk) EnsurePending(ctx context.Context, p auth.Principal) error {
	return d.run(ctx, p, activities.Origin{}, func(s *save) error { return s.ensurePending(ctx) })
}

// OweOnSignIn gives someone signing in the agreements in force that they
// have none for, so HR's register lists what a new starter owes before they
// open a policy (documents_policy_obligations_on_login). It never stops the
// sign-in.
func (d *Desk) OweOnSignIn(ctx context.Context, userID string) {
	var p auth.Principal
	err := d.DB.QueryRow(ctx, `SELECT u.id, COALESCE(u.active_role, ''), COALESCE((SELECT sp.id FROM staff_profile sp WHERE sp.user_id = u.id LIMIT 1), '')
FROM "user" u WHERE u.id = $1`, userID).Scan(&p.UserID, &p.ActiveRole, &p.StaffProfileID)
	if err == nil {
		var r reader
		if r, err = readerOf(ctx, d.DB, p); err == nil {
			var owes bool
			if owes, err = NewService(d.DB, d.Now).wouldAssign(ctx, r, localDay(d.Now())); err == nil && owes {
				err = d.EnsurePending(ctx, p)
			}
		}
	}
	if err != nil {
		d.Logger.WarnContext(ctx, "the policies owed at sign-in were not recorded", "user", userID, "error", err.Error())
	}
}

func (s *save) ensurePending(ctx context.Context) error {
	r, err := readerOf(ctx, s.tx, s.p)
	if err != nil {
		return err
	}
	rows, err := s.tx.Query(ctx, `SELECT d.id, d.current_version_id FROM document_asset d
WHERE d.status = ANY($1) AND d.acknowledgement_required AND d.current_version_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM document_acknowledgement a WHERE a.document_id = d.id AND a.user_id = $2)
ORDER BY d.title`, readableStatuses, s.p.UserID)
	if err != nil {
		return fmt.Errorf("uploadcenter: reading the policies in force: %w", err)
	}
	owed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([2]string, error) {
		var x [2]string
		return x, row.Scan(&x[0], &x[1])
	})
	if err != nil {
		return fmt.Errorf("uploadcenter: reading the policies in force: %w", err)
	}
	ids := make([]string, 0, len(owed))
	for _, x := range owed {
		ids = append(ids, x[0])
	}
	audiences, err := audienceRules(ctx, s.tx, ids)
	if err != nil {
		return err
	}
	for _, x := range owed {
		if matches(audiences[x[0]], r, localDay(s.now)) {
			if err := s.pending(ctx, x[0], x[1], r, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// pending files one person's pending acknowledgement, unless they have one
// for the version.
func (s *save) pending(ctx context.Context, document, versionID string, r reader, due *time.Time) error {
	return s.exec(ctx, "filing a pending agreement", `INSERT INTO document_acknowledgement (id, created_at, updated_at, document_id, version_id, user_id,
  state, choice, statement, comment, due_date, role_at_acknowledgement, country_at_acknowledgement, active_reading_seconds, session_count,
  viewer_completed, download_initiated, print_initiated, offline_attestation, offline_attestation_note, typed_full_name, reminder_count)
VALUES ($1, $2, $2, $3, $4, $5, 'pending', '', '', '', $6, $7, $8, 0, 0, false, false, false, false, '', '', 0)
ON CONFLICT (version_id, user_id) DO NOTHING`, cuid.New(), s.now, document, versionID, r.userID, due, r.role, r.country)
}

// answer is an acknowledgement as its saves read it.
type answer struct {
	id, user, document, version, country string
	number                               int
	pages                                *int
}

func (s *save) answer(ctx context.Context, id string) (answer, error) {
	x := answer{id: id}
	err := s.tx.QueryRow(ctx, `SELECT a.user_id, a.document_id, a.version_id, a.country_at_acknowledgement, v.version_number, v.page_count
FROM document_acknowledgement a JOIN document_version v ON v.id = a.version_id WHERE a.id = $1 FOR UPDATE OF a`, id).
		Scan(&x.user, &x.document, &x.version, &x.country, &x.number, &x.pages)
	if errors.Is(err, pgx.ErrNoRows) {
		return x, refuse("%s", agreementGone)
	}
	if err != nil {
		return x, fmt.Errorf("uploadcenter: reading the acknowledgement: %w", err)
	}
	return x, nil
}

// respond is AcknowledgementService.respond and submit_acknowledgement_view's
// next page.
func (d *Desk) respond(ctx context.Context, p auth.Principal, id, choice, comment, typed string, origin activities.Origin) (said, next string, err error) {
	err = d.run(ctx, p, origin, func(s *save) error {
		x, err := s.answer(ctx, id)
		if err != nil {
			return err
		}
		if x.user != p.UserID {
			return refuse("You can only answer your own acknowledgement.")
		}
		if choice != "agree" && choice != "disagree" {
			return refuse("Choose either I Agree or I Disagree.")
		}
		a, err := readAsset(ctx, s.tx, "id", x.document)
		if err != nil {
			return err
		}
		comment = strings.TrimSpace(comment)
		if a.commentRequired && comment == "" {
			return refuse("A comment is required for this document.")
		}
		if choice == "disagree" && comment == "" {
			return refuse("Please tell us why you disagree.")
		}
		if err := s.exec(ctx, "recording the response", `UPDATE document_acknowledgement SET choice = $2, state = $3, statement = $4, comment = $5,
  typed_full_name = $6, responded_at = $7, role_at_acknowledgement = $8, updated_at = $7 WHERE id = $1`,
			id, choice, choice+"d", a.statement, comment, cut(typed, typedNameMax), s.now, p.ActiveRole); err != nil {
			return err
		}
		active, err := s.rollUp(ctx, x.id, x.version, x.user, x.pages)
		if err != nil {
			return err
		}
		if err := s.log(ctx, "documents.policy_"+choice+"d", "document_acknowledgement", id, "",
			map[string]any{"document": a.id, "version": x.number, "active_reading_seconds": active}); err != nil {
			return err
		}
		if comment != "" {
			if err := s.comment(ctx, a, x, comment); err != nil {
				return err
			}
		}
		if choice == "disagree" {
			to, err := s.reviewers(ctx)
			if err != nil {
				return err
			}
			who := p.ActiveRole
			if who == "" {
				who = "user"
			}
			said, next = disagreedSaid, RestrictedPath
			return s.tell(ctx, id, to, activities.Notice{Title: "Disagreement recorded: " + a.title, Event: "documents.policy_disagreed",
				Body: "A " + who + " disagreed and gave a reason.", Category: "policy", Priority: "high", ContextType: "document_acknowledgement"})
		}
		said = "Thank you — “" + a.title + "” is recorded."
		next, err = s.nextRequired(ctx)
		return err
	})
	return said, next, err
}

// nextRequired is _next_blocking_destination.
func (s *save) nextRequired(ctx context.Context) (string, error) {
	if err := s.ensurePending(ctx); err != nil {
		return "", err
	}
	rows, err := s.tx.Query(ctx, `SELECT d.slug FROM document_acknowledgement a JOIN document_asset d ON d.id = a.document_id
WHERE a.user_id = $1 AND a.state = 'pending' AND d.status = ANY($2) AND d.blocks_application_access`, s.p.UserID, readableStatuses)
	if err != nil {
		return "", fmt.Errorf("uploadcenter: reading what is still required: %w", err)
	}
	slugs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", fmt.Errorf("uploadcenter: reading what is still required: %w", err)
	}
	for _, first := range firstAgreements {
		if slices.Contains(slugs, first) {
			return "/documents/" + first + "/", nil
		}
	}
	if len(slugs) > 0 {
		return AgreementPath, nil
	}
	member, err := partnerassigned.IsTeamMember(ctx, s.tx, s.p)
	if err != nil {
		return "", err
	}
	if member {
		return "/partner/assigned-schools", nil
	}
	if at := rules.Roles[s.p.ActiveRole].Landing; at != "" {
		return at, nil
	}
	return "/home", nil
}

// comment is CommentService.record.
func (s *save) comment(ctx context.Context, a asset, x answer, body string) error {
	id := cuid.New()
	if err := s.exec(ctx, "recording the comment", `INSERT INTO document_comment (id, created_at, updated_at, document_id, version_id, acknowledgement_id,
  author_id, author_role, author_country, body, status, response) VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, 'new', '')`,
		id, s.now, a.id, x.version, x.id, x.user, s.p.ActiveRole, x.country, body); err != nil {
		return err
	}
	if err := s.log(ctx, "documents.comment_submitted", "document_comment", id, "", map[string]any{"document": a.id}); err != nil {
		return err
	}
	to, err := s.reviewers(ctx)
	if err != nil {
		return err
	}
	return s.tell(ctx, id, to, activities.Notice{Title: "Policy comment: " + a.title, Event: "documents.comment_submitted",
		Body: "A comment was submitted with an acknowledgement.", Category: "policy", Priority: "normal", ContextType: "document_comment"})
}

// attest is AcknowledgementService.attest_offline.
func (d *Desk) attest(ctx context.Context, p auth.Principal, id, note string, origin activities.Origin) error {
	return d.run(ctx, p, origin, func(s *save) error {
		x, err := s.answer(ctx, id)
		if err != nil {
			return err
		}
		if x.user != p.UserID {
			return refuse("You can only attest for your own acknowledgement.")
		}
		return s.exec(ctx, "recording the attestation", `UPDATE document_acknowledgement SET offline_attestation = true,
  offline_attestation_note = $2, updated_at = $3 WHERE id = $1`, id, cut(note, attestationNoteMax), s.now)
	})
}

// ── The lifecycle ───────────────────────────────────────────────────────────

// administers reads the document for an administering save: the page's
// permission, then this kind of document's.
func (s *save) administers(ctx context.Context, slug string) (asset, error) {
	doors := rules.Roles[s.p.ActiveRole]
	if !doors.ManagePage {
		return asset{}, refuse("You cannot manage documents.")
	}
	a, err := readAsset(ctx, s.tx, "slug", slug)
	if errors.Is(err, errNoDocument) || (err == nil && !a.administered(doors)) {
		return a, refuse("That document no longer exists.")
	}
	if err != nil {
		return a, err
	}
	// One decision at a time on a document.
	if err := s.tx.QueryRow(ctx, `SELECT status, current_version_id FROM document_asset WHERE id = $1 FOR UPDATE`, a.id).
		Scan(&a.status, &a.currentVersion); err != nil {
		return a, fmt.Errorf("uploadcenter: holding the document: %w", err)
	}
	return a, nil
}

func (s *save) setStatus(ctx context.Context, a asset, status string) error {
	return s.exec(ctx, "moving the document on", `UPDATE document_asset SET status = $2, updated_at = $3 WHERE id = $1`, a.id, status, s.now)
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// addVersion is new_version_view and DocumentService.add_version: a staged
// file becomes the document's next version.
func (d *Desk) addVersion(ctx context.Context, p auth.Principal, slug string, v map[string]string, origin activities.Origin) (string, error) {
	var said, kept string
	err := d.run(ctx, p, origin, func(s *save) error {
		a, err := s.administers(ctx, slug)
		if err != nil {
			return err
		}
		number, err := s.fileVersion(ctx, a.id, v, ticked(v["material_change"]), &kept)
		said = fmt.Sprintf("Version %d uploaded. Submit it for review when it is ready — the published version stays live until this one is published.", number)
		return err
	})
	d.settleFile(ctx, kept, err)
	if err != nil {
		return "", err
	}
	return said, nil
}

func ticked(v string) bool { return v == "on" || v == "true" }

// settleFile leaves one copy of a sent file: the document store's when the
// save stands, the staged one when it does not.
func (d *Desk) settleFile(ctx context.Context, kept string, err error) {
	if kept == "" {
		return
	}
	if err != nil {
		_ = d.Files.Delete(ctx, Namespace, kept)
		return
	}
	if err := d.Files.Delete(ctx, evidence.Namespace, kept); err != nil {
		d.Logger.WarnContext(ctx, "uploadcenter: the staged copy was not removed", slog.String("error", err.Error()))
	}
}

// fileVersion is DocumentService.add_version's own work: the staged file
// kept as the document's next version, and its number. kept is set once the
// document store holds a copy.
func (s *save) fileVersion(ctx context.Context, document string, v map[string]string, material bool, kept *string) (int, error) {
	dates := map[string]any{}
	for _, name := range []string{"effective_date", "review_date", "expiry_date"} {
		raw := strings.TrimSpace(v[name])
		if raw != "" {
			if _, err := time.Parse(time.DateOnly, raw); err != nil {
				return 0, refuse("Enter each date as a day on the calendar.")
			}
		}
		dates[name] = orNil(raw)
	}
	if strings.TrimSpace(v["file"]) == "" {
		return 0, refuse("A file is required.")
	}
	file, err := evidence.Take(ctx, s.tx, v["file"], s.p.UserID, s.now)
	if err != nil {
		var gone *evidence.Refusal
		if errors.As(err, &gone) {
			return 0, refuse("%s", gone.Message)
		}
		return 0, err
	}
	body, err := s.Files.Get(ctx, evidence.Namespace, file.Stored)
	if err != nil {
		return 0, fmt.Errorf("uploadcenter: reading the sent file: %w", err)
	}
	if err := s.Files.Put(ctx, Namespace, file.Stored, body, file.MIME); err != nil {
		return 0, fmt.Errorf("uploadcenter: keeping the file: %w", err)
	}
	*kept = file.Stored
	scan, threat := s.Scanner.Scan(body)
	var number int
	if err := s.tx.QueryRow(ctx, `SELECT COALESCE(max(version_number), 0) + 1 FROM document_version WHERE document_id = $1`, document).Scan(&number); err != nil {
		return 0, fmt.Errorf("uploadcenter: numbering the version: %w", err)
	}
	id := cuid.New()
	if err := s.exec(ctx, "filing the version", `INSERT INTO document_version (id, created_at, updated_at, document_id, version_number, uri,
  original_filename, mime_type, file_extension, file_size, checksum, effective_date, review_date, expiry_date, change_summary, material_change,
  uploaded_by, review_decision, review_note, preview_status, preview_uri, preview_error, scan_status, scan_detail)
VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::text::date, $12::text::date, $13::text::date, $14, $15, $16, '', '', 'pending', '', '', $17, $18)`,
		id, s.now, document, number, file.Stored, file.Name, file.MIME, file.Extension, int64(len(body)), digest(body),
		dates["effective_date"], dates["review_date"], dates["expiry_date"], strings.TrimSpace(v["change_summary"]), material,
		s.p.UserID, scan, threat); err != nil {
		return 0, err
	}
	return number, s.log(ctx, "documents.version_uploaded", "document_version", id, "",
		map[string]any{"document": document, "version": number, "scan_status": scan})
}

// advance is document_action_view.
func (d *Desk) advance(ctx context.Context, p auth.Principal, slug, action, versionID, note string, origin activities.Origin) (string, error) {
	var ready *rendition
	if action == actionPublish {
		// Converting a file takes longer than a save may hold its rows.
		var err error
		if ready, err = d.prepare(ctx, p, slug, versionID); err != nil {
			return "", err
		}
	}
	said := ""
	err := d.run(ctx, p, origin, func(s *save) error {
		a, err := s.administers(ctx, slug)
		if err != nil {
			return err
		}
		versions, err := readVersions(ctx, s.tx, a.id)
		if err != nil {
			return err
		}
		v := chosen(versions, versionID)
		if v == nil && action != actionSubmit {
			return refuse("%s", versionGone)
		}
		switch action {
		case actionSubmit:
			said = "Submitted for review."
			return s.submit(ctx, a, versions)
		case actionApprove:
			said = "Approved — ready to publish."
			return s.review(ctx, a, *v, true, note)
		case actionReturn:
			said = "Returned for correction."
			return s.review(ctx, a, *v, false, note)
		}
		said = "Published."
		return s.publish(ctx, a, *v, ready)
	})
	return said, err
}

// chosen is the version a decision names, or the newest unpublished one.
func chosen(versions []version, id string) *version {
	if id == "" {
		return unpublished(versions)
	}
	for i := range versions {
		if versions[i].id == id {
			return &versions[i]
		}
	}
	return nil
}

func (s *save) submit(ctx context.Context, a asset, versions []version) error {
	if unpublished(versions) == nil {
		return refuse("Upload a file before submitting for review.")
	}
	status := a.status
	switch {
	case status == "draft" || status == "returned":
		status = "under_review"
	case !a.readable():
		return refuse("A document in '%s' cannot be submitted for review.", label(rules.DocumentStatuses, a.status))
	}
	if err := s.setStatus(ctx, a, status); err != nil {
		return err
	}
	return s.log(ctx, "documents.review_requested", "document", a.id, "", nil)
}

// review is DocumentService.review: never the uploader's own.
func (s *save) review(ctx context.Context, a asset, v version, approve bool, note string) error {
	if !rules.Roles[s.p.ActiveRole].DocumentsReview {
		return refuse("You do not hold documents.review.")
	}
	if v.published != nil {
		return refuse("A published version cannot be reviewed again.")
	}
	if v.uploadedBy != "" && v.uploadedBy == s.p.UserID {
		return refuse("You uploaded this version, so someone else must review it.")
	}
	if a.status != "under_review" && !a.readable() {
		return refuse("This document is not awaiting review.")
	}
	decision, status := "returned", "returned"
	if approve {
		decision, status = "approved", "approved"
	}
	if err := s.exec(ctx, "recording the review", `UPDATE document_version SET reviewed_by = $2, reviewed_at = $3, review_decision = $4,
  review_note = $5, updated_at = $3 WHERE id = $1`, v.id, s.p.UserID, s.now, decision, cut(note, reviewNoteMax)); err != nil {
		return err
	}
	// A live document keeps its status: the decision is the version's.
	if !a.readable() {
		if err := s.setStatus(ctx, a, status); err != nil {
			return err
		}
	}
	return s.log(ctx, "documents.review_completed", "document_version", v.id, note, map[string]any{"approved": approve})
}

// publishable is _assert_publishable.
func publishable(a asset, v version) error {
	missing := []string{}
	need := func(have bool, what string) {
		if !have {
			missing = append(missing, what)
		}
	}
	need(strings.TrimSpace(a.title) != "", "title")
	need(strings.TrimSpace(a.description) != "", "description")
	need(a.owner != "", "owner")
	need(len(a.rules) > 0, "audience")
	need(v.uri != "", "file")
	need(v.effective != nil, "effective date")
	need(v.decision == "approved", "review decision")
	if a.mandatory {
		need(strings.TrimSpace(a.statement) != "", "agreement wording")
		need(strings.TrimSpace(a.reason) != "", "reason acknowledgement is required")
		need(a.minutes > 0, "required active reading time")
	}
	if len(missing) > 0 {
		return refuse("Cannot publish — still missing: %s", strings.Join(missing, ", "))
	}
	if v.scan == "infected" {
		return refuse("Publication blocked: the malware scan flagged this file.")
	}
	return nil
}

// mayPublish is DocumentService.publish's gate.
func (s *save) mayPublish(a asset, v version) error {
	doors := rules.Roles[s.p.ActiveRole]
	if (a.training() && !doors.TrainingPublish) || (!a.training() && !doors.DocumentsPublish) {
		return refuse("You cannot publish documents.")
	}
	if v.published != nil {
		return refuse("That version is already published.")
	}
	return publishable(a, v)
}

// prepare checks that the version may be published and makes its PDF.
func (d *Desk) prepare(ctx context.Context, p auth.Principal, slug, versionID string) (*rendition, error) {
	var v version
	err := d.run(ctx, p, activities.Origin{}, func(s *save) error {
		a, err := s.administers(ctx, slug)
		if err != nil {
			return err
		}
		versions, err := readVersions(ctx, s.tx, a.id)
		if err != nil {
			return err
		}
		at := chosen(versions, versionID)
		if at == nil {
			return refuse("%s", versionGone)
		}
		v = *at
		return s.mayPublish(a, v)
	})
	if err != nil {
		return nil, err
	}
	r := d.render(ctx, v)
	return &r, nil
}

// publish is DocumentService.publish: the version takes the document, its
// Help article follows, and everyone it is aimed at is asked and told.
func (s *save) publish(ctx context.Context, a asset, v version, ready *rendition) error {
	if err := s.mayPublish(a, v); err != nil {
		return err
	}
	previous := ""
	if a.currentVersion != nil && *a.currentVersion != v.id {
		previous = *a.currentVersion
		if err := s.exec(ctx, "superseding the version before it", `UPDATE document_version SET superseded_at = $2, updated_at = $2 WHERE id = $1`, previous, s.now); err != nil {
			return err
		}
	}
	if err := s.exec(ctx, "publishing the version", `UPDATE document_version SET published_by = $2, published_at = $3, preview_status = $4,
  preview_uri = $5, preview_error = $6, preview_generated_at = $3, page_count = COALESCE($7, page_count), updated_at = $3 WHERE id = $1`,
		v.id, s.p.UserID, s.now, ready.status, ready.uri, cut(ready.problem, 500), ready.pages); err != nil {
		return err
	}
	if err := s.exec(ctx, "publishing the document", `UPDATE document_asset SET current_version_id = $2, status = 'published', updated_at = $3 WHERE id = $1`,
		a.id, v.id, s.now); err != nil {
		return err
	}
	if err := s.syncHelp(ctx, a, v); err != nil {
		return err
	}
	readers, err := s.targeted(ctx, a)
	if err != nil {
		return err
	}
	if a.mandatory {
		if err := s.generatePending(ctx, a, v, previous, readers); err != nil {
			return err
		}
	}
	if err := s.log(ctx, "documents.published", "document_version", v.id, "", map[string]any{"document": a.id, "version": v.number}); err != nil {
		return err
	}
	to := make([]string, 0, len(readers))
	for _, r := range readers {
		to = append(to, r.userID)
	}
	n := activities.Notice{Title: a.title, Body: cut(a.description, noticeBodyMax), Event: "documents.resource_published", Category: "training",
		Priority: "normal", ContextType: "document"}
	if a.mandatory {
		n.Title, n.Event, n.Category, n.Priority = "Action required: "+a.title, "documents.policy_published", "policy", "high"
	}
	return s.tell(ctx, a.id, to, n)
}

// targeted is targeted_users: the active accounts the audience covers.
func (s *save) targeted(ctx context.Context, a asset) ([]reader, error) {
	rows, err := s.tx.Query(ctx, `SELECT u.id, COALESCE(u.active_role, ''),
  COALESCE((SELECT sp.country FROM staff_profile sp WHERE sp.user_id = u.id LIMIT 1), '')
FROM "user" u WHERE u.is_active AND u.deleted_at IS NULL ORDER BY u.created_at DESC, u.id`)
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading who the document is for: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (reader, error) {
		var r reader
		err := row.Scan(&r.userID, &r.role, &r.country)
		r.slug = rules.Roles[r.role].Slug
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading who the document is for: %w", err)
	}
	byPartner := slices.ContainsFunc(a.rules, func(r rule) bool { return r.partner != "" })
	out := []reader{}
	for _, r := range all {
		if byPartner {
			if r.partners, err = partnerassigned.PartnerIDs(ctx, s.tx, auth.Principal{UserID: r.userID, ActiveRole: r.role}); err != nil {
				return nil, err
			}
		}
		if matches(a.rules, r, localDay(s.now)) {
			out = append(out, r)
		}
	}
	return out, nil
}

// generatePending is AcknowledgementService.generate_pending: a change that
// is not material carries the earlier answers forward.
func (s *save) generatePending(ctx context.Context, a asset, v version, previous string, readers []reader) error {
	if previous != "" && !(v.material && a.reacknowledge) {
		return nil
	}
	var due *time.Time
	if a.dueDays != nil && *a.dueDays > 0 {
		d := localDay(s.now).AddDate(0, 0, *a.dueDays)
		due = &d
	}
	for _, r := range readers {
		if err := s.pending(ctx, a.id, v.id, r, due); err != nil {
			return err
		}
	}
	if previous == "" {
		return nil
	}
	return s.exec(ctx, "superseding the earlier answers", `UPDATE document_acknowledgement SET state = 'superseded', updated_at = $2
WHERE version_id = $1 AND state = 'agreed'`, previous, s.now)
}

// syncHelp is help_sync.sync_help_mapping: the Help article that points at
// the document, open to no more roles than the document is.
func (s *save) syncHelp(ctx context.Context, a asset, v version) error {
	if !a.helpVisible {
		return nil
	}
	type part struct {
		Heading string `json:"heading"`
		Body    string `json:"body"`
	}
	current := fmt.Sprintf("Version %d", v.number)
	if v.effective != nil {
		current += ", effective " + v.effective.Format("02 January 2006")
	}
	current += "."
	if v.reviewed != nil {
		current += " Last reviewed " + v.reviewed.UTC().Format("02 January 2006") + "."
	}
	open := rules.HelpOpenLabels[a.docType]
	if open == "" {
		open = "Open document"
	}
	parts := []part{{"What this is", a.description}, {"Current version", current}, {open, "/documents/" + a.slug + "/"}}
	if a.mandatory {
		why := a.reason
		if why == "" {
			why = "This document requires your acknowledgement."
		}
		parts = append(parts, part{"Acknowledgement", why})
	}
	content, err := json.Marshal(parts)
	if err != nil {
		return fmt.Errorf("uploadcenter: writing the Help article: %w", err)
	}
	roles := []string{}
	for _, r := range a.rules {
		if r.role != "" && !slices.Contains(roles, r.role) {
			roles = append(roles, r.role)
		}
	}
	slices.Sort(roles)
	base := slugOf(a.title)
	var article string
	var created bool
	if err := s.tx.QueryRow(ctx, `SELECT article_id, was_created FROM gateway_documents.sync_help($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9)`,
		a.id, cuid.New(), cuid.New(), base, rules.HelpCategory, string(content), roles, v.reviewed, s.now).Scan(&article, &created); err != nil {
		return fmt.Errorf("uploadcenter: writing the Help article: %w", err)
	}
	action := "documents.help_mapping_updated"
	if created {
		action = "documents.help_mapping_created"
	}
	listed := make([]any, 0, len(roles))
	for _, r := range roles {
		listed = append(listed, r)
	}
	return s.log(ctx, action, "document", a.id, "", map[string]any{"article": article, "roles": listed})
}

var (
	slugDrop = regexp.MustCompile(`[^\w\s-]`)
	slugRuns = regexp.MustCompile(`[-\s]+`)
)

// slugOf is django.utils.text.slugify (ASCII).
func slugOf(s string) string {
	s = slugDrop.ReplaceAllString(strings.ToLower(s), "")
	return strings.Trim(slugRuns.ReplaceAllString(s, "-"), "-_")
}
