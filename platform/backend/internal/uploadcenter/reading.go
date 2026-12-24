package uploadcenter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png" // a PNG policy is previewed as one PDF page
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/origin"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/privatestore"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trace"
)

// Namespace is DOCUMENT_NAMESPACE.
const Namespace = "documents"

// A reading session with no heartbeat for engagementIdle is over
// (ENGAGEMENT_IDLE_SECONDS), and one heartbeat is credited at most
// heartbeatMax seconds, nor more than the time since the last plus
// heartbeatSlack for the network.
const (
	engagementIdle = 120 * time.Second
	heartbeatMax   = 20
	heartbeatSlack = 2
)

func digest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// ── Reading time ────────────────────────────────────────────────────────────

// rollUp is _roll_up_engagement: the reader's sessions added up on their
// acknowledgement.
func (s *save) rollUp(ctx context.Context, id, versionID, user string, pages *int) (int, error) {
	var total, sessions int
	var last int
	if err := s.tx.QueryRow(ctx, `SELECT COALESCE(sum(active_seconds), 0)::int, count(*)::int, COALESCE(max(last_page), 0)::int
FROM document_engagement_session WHERE version_id = $1 AND user_id = $2`, versionID, user).Scan(&total, &sessions, &last); err != nil {
		return 0, fmt.Errorf("uploadcenter: adding up the reading time: %w", err)
	}
	var lastPage *int
	if last > 0 {
		lastPage = &last
	}
	done := pages != nil && *pages > 0 && last >= *pages
	return total, s.exec(ctx, "recording the reading time", `UPDATE document_acknowledgement SET active_reading_seconds = $2, session_count = $3,
  last_page_reached = $4, viewer_completed = $5, updated_at = $6 WHERE id = $1`, id, total, sessions, lastPage, done, s.now)
}

// Beat is what one heartbeat answers.
type Beat struct {
	ActiveSeconds     int    `json:"active_seconds"`
	ReadingCompletion string `json:"reading_completion"`
	LastPage          *int   `json:"last_page"`
}

// credited is what one heartbeat adds: a browser's number is evidence, not
// authority.
func credited(claimed int, elapsed time.Duration) int {
	return max(0, min(max(0, claimed), heartbeatMax, max(0, int(elapsed.Seconds())+heartbeatSlack)))
}

// Heartbeat is EngagementService.heartbeat for a document the reader may
// open.
func (d *Desk) Heartbeat(ctx context.Context, p auth.Principal, versionID string, page, claimed int) (Beat, error) {
	var out Beat
	err := d.run(ctx, p, activities.Origin{}, func(s *save) error {
		var document string
		var pages *int
		err := s.tx.QueryRow(ctx, `SELECT document_id, page_count FROM document_version WHERE id = $1`, versionID).Scan(&document, &pages)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoDocument
		}
		if err != nil {
			return fmt.Errorf("uploadcenter: reading the version: %w", err)
		}
		a, err := readable(ctx, s.tx, p, "id", document, localDay(s.now))
		if err != nil {
			return err
		}
		if err := s.beat(ctx, a.id, versionID, page, claimed, &out); err != nil {
			return err
		}
		x, err := readAnswer(ctx, s.tx, versionID, p.UserID)
		if err != nil || x == nil {
			return err
		}
		if out.ActiveSeconds, err = s.rollUp(ctx, x.id, versionID, p.UserID, pages); err != nil {
			return err
		}
		out.ReadingCompletion, _ = ack{offline: x.offline, required: a.minutes, active: out.ActiveSeconds}.completion()
		return nil
	})
	return out, err
}

func (s *save) beat(ctx context.Context, document, versionID string, page, claimed int, out *Beat) error {
	var id string
	var active int
	var at time.Time
	var last *int
	var viewed []int
	err := s.tx.QueryRow(ctx, `SELECT id, active_seconds, last_heartbeat_at, last_page, pages_viewed FROM document_engagement_session
WHERE version_id = $1 AND user_id = $2 AND NOT finalised ORDER BY last_heartbeat_at DESC LIMIT 1 FOR UPDATE`, versionID, s.p.UserID).
		Scan(&id, &active, &at, &last, &viewed)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("uploadcenter: reading the session: %w", err)
	}
	if err != nil || s.now.Sub(at) > engagementIdle {
		if err == nil {
			if err := s.exec(ctx, "closing the idle session", `UPDATE document_engagement_session SET finalised = true, updated_at = $2 WHERE id = $1`, id, s.now); err != nil {
				return err
			}
		}
		viewed, last = []int{}, nil
		if page > 0 {
			viewed, last = []int{page}, &page
		}
		out.LastPage = last
		return s.exec(ctx, "opening a session", `INSERT INTO document_engagement_session (id, created_at, updated_at, document_id, version_id, user_id,
  started_at, last_heartbeat_at, active_seconds, pages_viewed, last_page, finalised) VALUES ($1, $2, $2, $3, $4, $5, $2, $2, 0, $6, $7, false)`,
			cuid.New(), s.now, document, versionID, s.p.UserID, viewed, last)
	}
	active += credited(claimed, s.now.Sub(at))
	if page > 0 {
		if last == nil || page > *last {
			last = &page
		}
		if !slices.Contains(viewed, page) {
			viewed = append(viewed, page)
			slices.Sort(viewed)
		}
	}
	out.ActiveSeconds, out.LastPage = active, last
	return s.exec(ctx, "recording the reading", `UPDATE document_engagement_session SET active_seconds = $2, last_heartbeat_at = $3, last_page = $4,
  pages_viewed = $5, updated_at = $3 WHERE id = $1`, id, active, s.now, last, viewed)
}

// ── Files ───────────────────────────────────────────────────────────────────

// delivered records that the reader started to download or print
// (_mark_delivery); never that they did.
func (s *save) delivered(ctx context.Context, v *version, action, column string) error {
	id := ""
	if v != nil {
		id = v.id
	}
	if err := s.log(ctx, action, "document_version", id, "", nil); err != nil || v == nil {
		return err
	}
	if column == "print" {
		return s.exec(ctx, "recording the print", `UPDATE document_acknowledgement SET print_initiated = true, updated_at = $3
WHERE version_id = $1 AND user_id = $2`, v.id, s.p.UserID, s.now)
	}
	return s.exec(ctx, "recording the download", `UPDATE document_acknowledgement SET download_initiated = true, updated_at = $3
WHERE version_id = $1 AND user_id = $2`, v.id, s.p.UserID, s.now)
}

type file struct {
	name, mime string
	body       []byte
}

// open reads the document for one of its files, and does work with the
// version shown.
func (d *Desk) open(ctx context.Context, p auth.Principal, slug string, from activities.Origin, work func(*save, asset, *version) error) error {
	return d.run(ctx, p, from, func(s *save) error {
		a, err := readable(ctx, s.tx, p, "slug", slug, localDay(s.now))
		if err != nil {
			return err
		}
		versions, err := readVersions(ctx, s.tx, a.id)
		if err != nil {
			return err
		}
		return work(s, a, shown(a, versions))
	})
}

func (d *Desk) kept(ctx context.Context, name string) ([]byte, error) {
	body, err := d.Files.Get(ctx, Namespace, name)
	if errors.Is(err, privatestore.ErrNotFound) || errors.Is(err, privatestore.ErrBadName) {
		return nil, errNoDocument
	}
	if err != nil {
		return nil, fmt.Errorf("uploadcenter: reading the file: %w", err)
	}
	return body, nil
}

// Preview is document_preview_view: the PDF rendition.
func (d *Desk) preview(ctx context.Context, p auth.Principal, slug string) (f file, err error) {
	err = d.open(ctx, p, slug, activities.Origin{}, func(_ *save, _ asset, v *version) error {
		if v == nil || v.previewStatus != "ready" {
			return errNoDocument
		}
		f.mime = "application/pdf"
		f.body, err = d.kept(ctx, v.previewURI)
		return err
	})
	return f, err
}

// download is document_download_view: the original.
func (d *Desk) download(ctx context.Context, p auth.Principal, slug string, from activities.Origin) (f file, err error) {
	err = d.open(ctx, p, slug, from, func(s *save, a asset, v *version) error {
		if !a.download || v == nil {
			return errNoDocument
		}
		if f.body, err = d.kept(ctx, v.uri); err != nil {
			return err
		}
		f.name, f.mime = v.filename, v.mime
		if f.mime == "" {
			f.mime = mime.TypeByExtension(v.extension)
		}
		if f.mime == "" {
			f.mime = "application/octet-stream"
		}
		return s.delivered(ctx, v, "documents.download_initiated", "download")
	})
	return f, err
}

func (d *Desk) print(ctx context.Context, p auth.Principal, slug string, from activities.Origin) error {
	return d.open(ctx, p, slug, from, func(s *save, a asset, v *version) error {
		if !a.print {
			return errNoDocument
		}
		if a.currentVersion == nil {
			v = nil
		}
		return s.delivered(ctx, v, "documents.print_initiated", "print")
	})
}

// Authenticator authenticates a Bearer Authorization header.
type Authenticator interface {
	Authenticate(ctx context.Context, header string) (auth.Principal, error)
}

// FilesPath is where the web reads a document's files and records its
// reading.
const FilesPath = "/api/v1/documents/"

// EngagementPath is where a reading heartbeat is sent.
const EngagementPath = "/api/v1/document-engagement/"

// RegisterHTTP serves the viewer's files and what it records.
func (d *Desk) RegisterHTTP(mux *http.ServeMux, auther Authenticator, trustProxy bool) {
	serve := func(pattern string, work func(http.ResponseWriter, *http.Request, auth.Principal, activities.Origin) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			p, err := auther.Authenticate(r.Context(), r.Header.Get("Authorization"))
			if err != nil || p.UserID == "" {
				http.Error(w, "Sign in first.", http.StatusUnauthorized)
				return
			}
			from := origin.Read(r.RemoteAddr, r.Header, trustProxy, trace.FromContext(r.Context()).RequestID)
			err = work(w, r, p, activities.Origin{IP: from.IP, UserAgent: from.UserAgent, CorrelationID: from.CorrelationID})
			switch {
			case errors.Is(err, errNoDocument):
				http.Error(w, "Not found.", http.StatusNotFound)
			case err != nil:
				d.Logger.ErrorContext(r.Context(), "uploadcenter: a document's file or reading failed", slog.String("error", err.Error()))
				http.Error(w, "This could not be done. Try again.", http.StatusServiceUnavailable)
			}
		})
	}
	serve("GET "+FilesPath+"{slug}/preview", func(w http.ResponseWriter, r *http.Request, p auth.Principal, _ activities.Origin) error {
		f, err := d.preview(r.Context(), p, r.PathValue("slug"))
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", f.mime)
		w.Header().Set("Content-Disposition", "inline")
		_, _ = w.Write(f.body)
		return nil
	})
	serve("GET "+FilesPath+"{slug}/download", func(w http.ResponseWriter, r *http.Request, p auth.Principal, from activities.Origin) error {
		f, err := d.download(r.Context(), p, r.PathValue("slug"), from)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", f.mime)
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": f.name})
		if disposition == "" {
			disposition = "attachment"
		}
		w.Header().Set("Content-Disposition", disposition)
		_, _ = w.Write(f.body)
		return nil
	})
	serve("POST "+FilesPath+"{slug}/print", func(w http.ResponseWriter, r *http.Request, p auth.Principal, from activities.Origin) error {
		if err := d.print(r.Context(), p, r.PathValue("slug"), from); err != nil {
			return err
		}
		return writeJSON(w, map[string]string{"recorded": "print_initiated"})
	})
	serve("POST "+EngagementPath+"{version}", func(w http.ResponseWriter, r *http.Request, p auth.Principal, _ activities.Origin) error {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		var sent struct {
			Page   int `json:"page"`
			Active int `json:"active_delta_seconds"`
		}
		_ = json.NewDecoder(r.Body).Decode(&sent) // an unreadable count is no reading, as int()'s refusal is
		b, err := d.Heartbeat(r.Context(), p, r.PathValue("version"), max(0, sent.Page), sent.Active)
		if err != nil {
			return err
		}
		return writeJSON(w, b)
	})
}

func writeJSON(w http.ResponseWriter, body any) error {
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(body)
}

// ── The PDF rendition ───────────────────────────────────────────────────────

// rendition is build_preview's outcome.
type rendition struct {
	status, uri, problem string
	pages                *int
}

var (
	convertible = []string{".doc", ".docx", ".ppt", ".pptx", ".xls", ".xlsx", ".odt"}
	pictures    = []string{".jpg", ".jpeg", ".png", ".webp"}
	pdfPage     = []byte("/Type /Page")
)

const (
	convertTimeout = 180 * time.Second
	// maxPixels bounds the picture a preview decodes.
	maxPixels = 60_000_000
)

// pageCount is _page_count: a best-effort count.
func pageCount(body []byte) *int {
	if n := bytes.Count(body, pdfPage); n > 0 {
		return &n
	}
	return nil
}

func failed(err error) rendition { return rendition{status: "failed", problem: err.Error()} }

// render is build_preview without its row: a PDF is its own preview, a
// picture becomes one page, an Office file is converted where LibreOffice is
// installed. A failure is recorded, and never stops a publication.
func (d *Desk) render(ctx context.Context, v version) rendition {
	ext := strings.ToLower(v.extension)
	if v.previewStatus == "ready" && v.previewURI != "" {
		return rendition{status: "ready", uri: v.previewURI, pages: v.pages}
	}
	if ext != ".pdf" && !slices.Contains(pictures, ext) && !slices.Contains(convertible, ext) {
		return rendition{status: "not_supported"}
	}
	body, err := d.Files.Get(ctx, Namespace, v.uri)
	if err != nil {
		return failed(err)
	}
	if ext == ".pdf" {
		return rendition{status: "ready", uri: v.uri, pages: pageCount(body)}
	}
	var pdf []byte
	var pages *int
	if slices.Contains(pictures, ext) {
		one := 1
		pdf, err = pictureToPDF(body)
		pages = &one
	} else {
		pdf, err = officeToPDF(ctx, body, ext)
		pages = pageCount(pdf)
	}
	if err != nil {
		return failed(err)
	}
	name := strings.TrimSuffix(v.uri, filepath.Ext(v.uri)) + ".pdf"
	if err := d.Files.Put(ctx, Namespace, name, pdf, "application/pdf"); err != nil && !errors.Is(err, privatestore.ErrExists) {
		return failed(err)
	}
	return rendition{status: "ready", uri: name, pages: pages}
}

// pictureToPDF is one page the size of the picture, at 72 dots an inch as
// the existing converter writes it.
func pictureToPDF(body []byte) ([]byte, error) {
	size, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("this picture's format cannot be shown as a page: %w", err)
	}
	if size.Width*size.Height > maxPixels {
		return nil, errors.New("this picture is too large to show as a page")
	}
	img, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("this picture could not be read: %w", err)
	}
	flat := image.NewRGBA(image.Rect(0, 0, size.Width, size.Height))
	draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, img.Bounds().Min, draw.Over)
	var pic bytes.Buffer
	if err := jpeg.Encode(&pic, flat, nil); err != nil {
		return nil, fmt.Errorf("this picture could not be written: %w", err)
	}
	var out bytes.Buffer
	offsets := []int{}
	object := func(head string, stream []byte) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\n", len(offsets), head)
		if stream != nil {
			out.WriteString("stream\n")
			out.Write(stream)
			out.WriteString("\nendstream\n")
		}
		out.WriteString("endobj\n")
	}
	out.WriteString("%PDF-1.4\n")
	content := fmt.Sprintf("q %d 0 0 %d 0 0 cm /Im0 Do Q", size.Width, size.Height)
	object("<< /Type /Catalog /Pages 2 0 R >>", nil)
	object("<< /Type /Pages /Kids [3 0 R] /Count 1 >>", nil)
	object(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources << /XObject << /Im0 4 0 R >> >> /Contents 5 0 R >>",
		size.Width, size.Height), nil)
	object(fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>",
		size.Width, size.Height, pic.Len()), pic.Bytes())
	object(fmt.Sprintf("<< /Length %d >>", len(content)), []byte(content))
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, at := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", at)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.Bytes(), nil
}

var plainExtension = regexp.MustCompile(`^\.[a-z]{3,4}$`)

// officeToPDF asks LibreOffice, where the host has it.
func officeToPDF(ctx context.Context, body []byte, ext string) ([]byte, error) {
	office, err := exec.LookPath("soffice")
	if err != nil {
		if office, err = exec.LookPath("libreoffice"); err != nil {
			return nil, errors.New("LibreOffice is not installed on this host.") //nolint:staticcheck // the existing record's own words
		}
	}
	if !plainExtension.MatchString(ext) {
		return nil, errors.New("this file cannot be converted")
	}
	dir, err := os.MkdirTemp("", "edify-document-preview-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	source := filepath.Join(dir, "source"+ext)
	if err := os.WriteFile(source, body, 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, convertTimeout)
	defer cancel()
	// The program and every argument are fixed here; the file is only named.
	cmd := exec.CommandContext(ctx, office, "-env:UserInstallation=file://"+filepath.Join(dir, "profile"), "--headless",
		"--convert-to", "pdf", "--outdir", dir, source) //nolint:gosec // no part of the command is a person's
	if said, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("the conversion failed: %w (%s)", err, strconv.Quote(cut(string(said), 200)))
	}
	pdf, err := os.ReadFile(filepath.Join(dir, "source.pdf")) //nolint:gosec // the directory made above
	if err != nil {
		return nil, errors.New("Converter produced no output.") //nolint:staticcheck // the existing record's own words
	}
	return pdf, nil
}
