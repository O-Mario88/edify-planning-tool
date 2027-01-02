package detailpages

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/aboutfile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/origin"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/privatestore"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trace"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// WorkbookExport builds one of the existing application's workbook exports
// for the reader from the page's own query: the file's stem and its sheets
// (apps.core.excel.table_download). handled is false when Go does not take
// the export for this reader; an error is the export's refusal.
type WorkbookExport func(ctx context.Context, p auth.Principal, query url.Values) (stem string, sheets []workbook.Sheet, handled bool, err error)

// notFound is an export's Http404: an error saying NotFound() true, for a
// record the reader does not see.
func notFound(err error) bool {
	var nf interface{ NotFound() bool }
	return errors.As(err, &nf) && nf.NotFound()
}

// WithWorkbook serves the export at target (a page's export path) from Go.
func (s *Service) WithWorkbook(target string, export WorkbookExport) *Service {
	if s.workbooks == nil {
		s.workbooks = map[string]WorkbookExport{}
	}
	s.workbooks[target] = export
	return s
}

// WorkbookRoute names the workbook export at a target matching a pattern
// (an export path carrying a record's id), or none.
type WorkbookRoute func(target string) (WorkbookExport, bool)

// WithWorkbookRoute serves the workbook exports a route names from Go.
func (s *Service) WithWorkbookRoute(route WorkbookRoute) *Service {
	s.workbookRoutes = append(s.workbookRoutes, route)
	return s
}

func (s *Service) workbookFor(target string) (WorkbookExport, bool) {
	if export, ok := s.workbooks[target]; ok {
		return export, true
	}
	for _, route := range s.workbookRoutes {
		if export, ok := route(target); ok {
			return export, true
		}
	}
	return nil, false
}

// serveWorkbook answers a workbook export Go takes, and says whether it did.
func (s *Service) serveWorkbook(w http.ResponseWriter, r *http.Request, p auth.Principal, target string) bool {
	export, ok := s.workbookFor(target)
	if !ok {
		return false
	}
	query := r.URL.Query()
	query.Del("target")
	stem, sheets, handled, err := export(r.Context(), p, query)
	if err != nil {
		s.exportFailed(w, r, p, target, err)
		return true
	}
	switch {
	case !handled:
		http.Error(w, "This export could not be made with these choices.", http.StatusServiceUnavailable)
	default:
		w.Header().Set("Cache-Control", "no-store")
		title := titleOf(stem)
		if len(sheets) > 0 && sheets[0].Title != "" {
			title = sheets[0].Title
		}
		if werr := download(w, r, stem, sheets, aboutfile.About{Title: title, Query: query, By: p, At: s.now()}); werr != nil {
			http.Error(w, "This export could not be made.", http.StatusInternalServerError)
		}
	}
	return true
}

// FileExport builds one of the existing application's file exports that is
// not a workbook (a CSV written by the view itself): its file name and
// bytes. handled and err answer as WorkbookExport's do.
type FileExport func(ctx context.Context, p auth.Principal, query url.Values) (filename string, body []byte, handled bool, err error)

// FileRoute names the file export of a target with ids in its path.
type FileRoute func(target string) (FileExport, bool)

// WithFileRoute serves the file exports a route names from Go.
func (s *Service) WithFileRoute(route FileRoute) *Service {
	s.fileRoutes = append(s.fileRoutes, route)
	return s
}

// WithViewRoute serves files a route names that open in the browser, and are
// downloaded only when asked (?download=1).
func (s *Service) WithViewRoute(route FileRoute) *Service {
	s.viewRoutes = append(s.viewRoutes, route)
	return s
}

func (s *Service) viewed(target string) (FileExport, bool) {
	for _, route := range s.viewRoutes {
		if export, ok := route(target); ok {
			return export, true
		}
	}
	return nil, false
}

func (s *Service) fileFor(target string) (FileExport, bool) {
	if export, ok := s.files[target]; ok {
		return export, true
	}
	for _, route := range s.fileRoutes {
		if export, ok := route(target); ok {
			return export, true
		}
	}
	return nil, false
}

// WithDjangoAbsent says whether an existing application is behind the gateway.
func (s *Service) WithDjangoAbsent(absent bool) *Service {
	s.djangoAbsent = absent
	return s
}

// WithFile serves the file export at target from Go.
func (s *Service) WithFile(target string, export FileExport) *Service {
	if s.files == nil {
		s.files = map[string]FileExport{}
	}
	s.files[target] = export
	return s
}

// serveFile answers a file export Go takes, and says whether it did.
func (s *Service) serveFile(w http.ResponseWriter, r *http.Request, p auth.Principal, target string) bool {
	disposition := "attachment"
	export, ok := s.fileFor(target)
	if !ok {
		if export, ok = s.viewed(target); !ok {
			return false
		}
		if r.URL.Query().Get("download") != "1" {
			disposition = "inline"
		}
	}
	query := r.URL.Query()
	query.Del("target")
	about := aboutfile.About{Query: query, By: p, At: s.now()}
	name, body, handled, err := export(describing(r.Context(), target, about), p, query)
	if err == nil && handled && strings.EqualFold(path.Ext(name), ".csv") && !filledIn(target) {
		about.Title = titleOf(strings.TrimSuffix(name, path.Ext(name)))
		body, err = about.Whole(body)
	}
	if err != nil {
		s.exportFailed(w, r, p, target, err)
		return true
	}
	switch {
	case !handled:
		http.Error(w, "This export could not be made with these choices.", http.StatusServiceUnavailable)
	default:
		// The view's own content type: a CSV is "text/csv"; a stored
		// document is its own kind (FileResponse's guess from its name).
		switch ext := strings.ToLower(path.Ext(name)); {
		case ext == ".xlsx":
			w.Header().Set("Content-Type", workbook.ContentType)
		case ext == ".csv" || ext == "":
			w.Header().Set("Content-Type", "text/csv")
		case mime.TypeByExtension(ext) != "":
			w.Header().Set("Content-Type", mime.TypeByExtension(ext))
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		// Only what a browser shows without running anything opens in it.
		if kind := w.Header().Get("Content-Type"); kind != "application/pdf" && (!strings.HasPrefix(kind, "image/") || strings.Contains(kind, "svg")) {
			disposition = "attachment"
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)
	}
	return true
}

// exportFailed answers an export's error: the page gate's refusal, a
// refusal in the existing words, a record the reader does not see, or the
// export failing, which is logged and never shown.
func (s *Service) exportFailed(w http.ResponseWriter, r *http.Request, p auth.Principal, target string, err error) {
	var refusal workbook.Refusal
	var bad workbook.BadRequest
	switch {
	case errors.As(err, &bad):
		http.Error(w, string(bad), http.StatusBadRequest)
	case errors.Is(err, pagegate.ErrNotAvailable), errors.Is(err, pagegate.ErrForbidden):
		s.auditRefusal(r, p, target)
		http.Error(w, "You do not have access to this export.", http.StatusForbidden)
	case errors.As(err, &refusal):
		http.Error(w, string(refusal), http.StatusForbidden)
	case errors.Is(err, privatestore.ErrNotFound):
		http.Error(w, "This file is no longer kept. Ask for it to be uploaded again.", http.StatusNotFound)
	case notFound(err):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		if s.logger != nil {
			s.logger.ErrorContext(r.Context(), "detailpages: the export failed", "target", target, "err", err)
		}
		http.Error(w, "This export could not be made.", http.StatusInternalServerError)
	}
}

// auditRefusal writes the unauthorized_page_access row when the page gate
// refuses p the export's page. It is best-effort: a failure is logged and
// the refusal stands.
func (s *Service) auditRefusal(r *http.Request, p auth.Principal, target string) {
	pages := pageaccess.RefusedPages(p.RoleKey(), false, target)
	if len(pages) == 0 || s.refusals == nil || p.UserID == "" {
		return
	}
	o := origin.Read(r.RemoteAddr, r.Header, s.trustProxy, trace.FromContext(r.Context()).RequestID)
	err := audit.AppendRefusedPage(r.Context(), s.refusals, audit.RefusedPage{UserID: p.UserID, Role: p.ActiveRole, Pages: pages,
		IP: o.IP, UserAgent: o.UserAgent, CorrelationID: o.CorrelationID}, s.now())
	if err != nil && s.logger != nil {
		s.logger.ErrorContext(r.Context(), "detailpages: the refused export was not audited", "target", target, "err", err)
	}
}

// filledIn says a file is a form its reader fills in and uploads again, so
// nothing may follow its rows, or a list another system reads as it is.
func filledIn(target string) bool {
	return strings.Contains(target, "/template") || strings.HasSuffix(target, "template.csv") || strings.Contains(target, "/upload/") ||
		strings.Contains(target, "/import/") || strings.HasPrefix(target, "/teacher-learning/onboarding/export.")
}

// describing has a workbook a file export writes itself say what it is.
func describing(ctx context.Context, target string, about aboutfile.About) context.Context {
	if filledIn(target) {
		return ctx
	}
	return workbook.WithDescription(ctx, func(sheets []workbook.Sheet) []workbook.Sheet {
		if len(sheets) > 0 {
			about.Title = sheets[0].Title
		}
		return about.Sheets(sheets)
	})
}

var fileWords = strings.NewReplacer("_", " ", "-", " ")

// titleOf is a file's name as a report's title: planning_export, "Planning export".
func titleOf(stem string) string {
	words := strings.TrimSpace(fileWords.Replace(stem))
	if words == "" {
		return stem
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

// download is workbook.Download with the file's own description in it.
func download(w http.ResponseWriter, r *http.Request, stem string, sheets []workbook.Sheet, about aboutfile.About) error {
	if !strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "csv") {
		return workbook.Response(w, stem+".xlsx", about.Sheets(sheets))
	}
	body, err := about.SheetCSV(sheets)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+stem+`.csv"`)
	_, err = w.Write(body)
	return err
}
