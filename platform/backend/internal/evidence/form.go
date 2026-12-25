package evidence

// The one form a partner's activity is verified from
// (apps.evidence.form_document): its first upload, the further pages joined
// to it, and the one PDF a reader opens.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/formpdf"
)

var (
	formNames = map[string]string{"visit_form": "Visit Form", "attendance_form": "Training Attendance"}
	// joinedNames are what record_pages_upload calls a form joined from
	// several files.
	joinedNames = map[string]string{"visit_form": "Visit Form", "attendance_form": "Attendance"}
)

// FormName is what a form is called, for its kind.
func FormName(kind string) string { return formNames[kind] }

// readMaxPages is the most pages a form opens with (older work may hold
// several files).
const readMaxPages = 200

// formFile is one stored file of an activity.
type formFile struct {
	ID, Kind, URI, Name, MIME, Extension string
}

func (f formFile) isPage() bool {
	return slices.Contains(pageExtensions, strings.ToLower(f.Extension)) || strings.HasPrefix(f.MIME, "image/")
}

func files(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, activityID, kind string) ([]formFile, error) {
	rows, err := q.Query(ctx, `SELECT id, kind, uri, original_name, mime_type, file_extension FROM gateway_evidence.files($1)`, activityID)
	if err != nil {
		return nil, fmt.Errorf("evidence: reading the activity's files: %w", err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[formFile])
	if err != nil {
		return nil, fmt.Errorf("evidence: reading the activity's files: %w", err)
	}
	return slices.DeleteFunc(all, func(f formFile) bool { return kind != "" && f.Kind != kind }), nil
}

// held is each file with its bytes, a file held twice kept once and one the
// store has lost left out.
func (s *Service) held(ctx context.Context, list []formFile) (kept []formFile, bodies [][]byte, seen map[[32]byte]bool) {
	seen = map[[32]byte]bool{}
	for _, f := range list {
		body, err := s.store.Get(ctx, Namespace, f.URI)
		if err != nil {
			s.logger.WarnContext(ctx, "evidence: a recorded file is not in the store", slog.String("record", f.ID), slog.String("error", err.Error()))
			continue
		}
		if sum := sha256.Sum256(body); !seen[sum] {
			seen[sum] = true
			kept, bodies = append(kept, f), append(bodies, body)
		}
	}
	return kept, bodies, seen
}

// AddForm is add_form_pages for files p has staged: the first upload is the
// form (several files joined into one PDF); a later one is taken only as
// another page of it, and the one PDF replaces what was held. The caller has
// decided that p may upload for the activity.
func (s *Service) AddForm(ctx context.Context, p auth.Principal, activityID, kind string, staged []string, another bool) error {
	name, is := formNames[kind]
	if !is {
		return refuse("Invalid evidence kind: %s", kind)
	}
	if len(staged) == 0 {
		return refuse("A file is required.")
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return fmt.Errorf("evidence: opening the form: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// One upload of an activity's form at a time.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('evidence-form:' || $1, 0))`, activityID); err != nil {
		return fmt.Errorf("evidence: waiting for the form: %w", err)
	}
	existing, err := files(ctx, tx, activityID, kind)
	if err != nil {
		return err
	}
	if len(existing) > 0 && !another {
		return refuse("The %s is already uploaded. Add a file only if it is a different page of that form; the same page is not uploaded twice.", name)
	}
	if len(staged) > formpdf.MaxPages {
		return refuse("One upload holds at most %d pages.", formpdf.MaxPages)
	}
	fresh := make([]Taken, len(staged))
	for i, id := range staged {
		if fresh[i], err = Take(ctx, tx, id, p.UserID, s.now()); err != nil {
			return err
		}
	}
	if len(existing) == 0 && len(fresh) == 1 {
		if err := governed(kind, fresh[0].Extension); err != nil {
			return err
		}
		return s.keepForm(ctx, tx, p, activityID, kind, fresh[0], nil, nil)
	}

	kept, bodies, seen := s.held(ctx, existing)
	sources := []formpdf.Source{}
	for i, f := range kept {
		if f.isPage() {
			sources = append(sources, formpdf.Source{Name: f.Name, Body: bodies[i]})
		}
	}
	joined := joinedNames[kind]
	if len(existing) > 0 {
		joined = name
	}
	chosen := map[[32]byte]bool{}
	for _, f := range fresh {
		body, err := s.store.Get(ctx, Namespace, f.Stored)
		if err != nil {
			return fmt.Errorf("evidence: reading a page: %w", err)
		}
		if len(existing) > 0 {
			sum := sha256.Sum256(body)
			if seen[sum] {
				return refuse("%s is already in the uploaded %s. Only a different page is added.", f.Name, name)
			}
			if chosen[sum] {
				return refuse("%s was chosen twice. Add each page once.", f.Name)
			}
			chosen[sum] = true
		}
		if !slices.Contains(pageExtensions, f.Extension) {
			return refuse("%s: each page must be a PDF or a photo (JPG, PNG, WebP).", f.Name)
		}
		if scan, _ := s.scanner.Scan(body); scan == "infected" {
			return refuse("%s was flagged as a security threat by the malware scanner and the upload was rejected. Contact IT if you believe this is an error.", f.Name)
		}
		sources = append(sources, formpdf.Source{Name: f.Name, Body: body})
	}
	merged, count, err := formpdf.Merge(sources, formpdf.MaxPages)
	if err != nil {
		return refusalOf(err)
	}
	if len(merged) > formpdf.MergedMaxSize {
		return refuse("File too large (max %d MB).", formpdf.MergedMaxSize>>20)
	}
	stored, err := storedName(".pdf")
	if err != nil {
		return fmt.Errorf("evidence: naming the form: %w", err)
	}
	if err := s.store.Put(ctx, Namespace, stored, merged, "application/pdf"); err != nil {
		return fmt.Errorf("evidence: keeping the form: %w", err)
	}
	one := Taken{Stored: stored, Name: fmt.Sprintf("%s (%d pages).pdf", joined, count), MIME: "application/pdf", Extension: ".pdf", Size: len(merged)}
	replaced := []string{}
	for _, f := range existing {
		if f.isPage() {
			replaced = append(replaced, f.ID)
		}
	}
	pages := make([]string, len(fresh))
	for i, f := range fresh {
		pages[i] = f.Stored
	}
	if err := s.keepForm(ctx, tx, p, activityID, kind, one, replaced, pages); err != nil {
		var said *Refusal
		if !errors.As(err, &said) {
			s.drop(ctx, stored)
		}
		return err
	}
	return nil
}

func refusalOf(err error) error {
	var said *formpdf.Refusal
	if errors.As(err, &said) {
		return &Refusal{Message: said.Message}
	}
	return err
}

// keepForm records the form, retires the records it replaces and commits;
// the files nothing names any more are deleted after.
func (s *Service) keepForm(ctx context.Context, tx pgx.Tx, p auth.Principal, activityID, kind string, form Taken, replaced, loose []string) error {
	id, clean, err := s.record(ctx, tx, p, activityID, kind, form)
	if err != nil {
		return err
	}
	if clean && len(replaced) > 0 {
		rows, err := tx.Query(ctx, `SELECT gateway_evidence.retire($1, $2, $3)`, activityID, id, replaced)
		if err != nil {
			return fmt.Errorf("evidence: replacing the form's pages: %w", err)
		}
		gone, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return fmt.Errorf("evidence: replacing the form's pages: %w", err)
		}
		loose = append(loose, gone...)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("evidence: committing the form: %w", err)
	}
	if !clean {
		return refuse("%s", flaggedWords)
	}
	for _, name := range loose {
		s.drop(ctx, name)
	}
	return nil
}

func (s *Service) drop(ctx context.Context, stored string) {
	if err := s.store.Delete(ctx, Namespace, stored); err != nil {
		s.logger.WarnContext(ctx, "evidence: a replaced file was not deleted", slog.String("error", err.Error()))
	}
}

// Held is whether the activity has any file, and whether it has its form.
func (s *Service) Held(ctx context.Context, activityID, kind string) (any, form bool, err error) {
	list, err := files(ctx, s.db, activityID, "")
	if err != nil {
		return false, false, err
	}
	return len(list) > 0, slices.ContainsFunc(list, func(f formFile) bool { return f.Kind == kind }), nil
}

// Form is document_response: the activity's uploaded form as one PDF, or the
// file itself where it is neither a PDF nor a photo. The caller has decided
// that the reader may open it. found is false when nothing is uploaded.
func (s *Service) Form(ctx context.Context, activityID, kind string) (name, mime string, body []byte, found bool, err error) {
	list, err := files(ctx, s.db, activityID, "")
	if err != nil {
		return "", "", nil, false, err
	}
	if own := slices.DeleteFunc(slices.Clone(list), func(f formFile) bool { return f.Kind != kind }); len(own) > 0 {
		list = own
	}
	kept, bodies, _ := s.held(ctx, list)
	if len(kept) == 0 {
		return "", "", nil, false, nil
	}
	ids := make([]string, len(kept))
	sources := []formpdf.Source{}
	first := ""
	for i, f := range kept {
		ids[i] = f.ID
		if f.isPage() {
			if len(sources) == 0 {
				first = strings.ToLower(f.Extension)
			}
			sources = append(sources, formpdf.Source{Name: f.Name, Body: bodies[i]})
		}
	}
	switch {
	case len(sources) == 0:
		mime, body = kept[0].MIME, bodies[0]
		if name = kept[0].Name; name == "" {
			name = kept[0].URI
		}
	case len(sources) == 1 && first == ".pdf":
		mime, body = "application/pdf", sources[0].Body
	default:
		if body, _, err = formpdf.Merge(sources, readMaxPages); err != nil {
			return "", "", nil, true, refusalOf(err)
		}
		mime = "application/pdf"
	}
	if _, err := s.db.Exec(ctx, `SELECT gateway_evidence.viewed($1)`, ids); err != nil {
		s.logger.WarnContext(ctx, "evidence: the view was not counted", slog.String("error", err.Error()))
	}
	return name, mime, body, true, nil
}

// File is one evidence file as file_for sends it: the activity it belongs
// to is given to may before anything is read. An image's PDF rendition is
// sent for viewing, the file itself for a download.
func (s *Service) File(ctx context.Context, id string, download bool, may func(activityID string) error) (name, mime string, body []byte, found bool, err error) {
	var activity, uri, rendition string
	var quarantined bool
	err = s.db.QueryRow(ctx, `SELECT activity_id, uri, original_name, mime_type, rendition, quarantined FROM gateway_evidence.file($1)`, id).
		Scan(&activity, &uri, &name, &mime, &rendition, &quarantined)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil, false, nil
	}
	if err != nil {
		return "", "", nil, false, fmt.Errorf("evidence: reading the file's record: %w", err)
	}
	if err := may(activity); err != nil {
		return "", "", nil, true, err
	}
	if quarantined {
		return "", "", nil, true, refuse("This file has been quarantined and cannot be viewed.")
	}
	if name == "" {
		name = uri
	}
	if !download && rendition != "" {
		if body, err := s.store.Get(ctx, Namespace, rendition); err == nil {
			s.counted(ctx, id)
			return strings.TrimSuffix(name, extensionOf(name)) + ".pdf", "application/pdf", body, true, nil
		}
	}
	if body, err = s.store.Get(ctx, Namespace, uri); err != nil {
		return "", "", nil, true, refuse("File not found in private storage.")
	}
	s.counted(ctx, id)
	return name, mime, body, true, nil
}

func (s *Service) counted(ctx context.Context, id string) {
	if _, err := s.db.Exec(ctx, `SELECT gateway_evidence.viewed($1)`, []string{id}); err != nil {
		s.logger.WarnContext(ctx, "evidence: the view was not counted", slog.String("error", err.Error()))
	}
}

// MayRead is _assert_activity_in_scope for a reader.
func (s *Service) MayRead(ctx context.Context, p auth.Principal, activityID string) error {
	return s.inScope(ctx, p, activityID)
}
