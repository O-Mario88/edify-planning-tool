package teacherlearning

import (
	"bytes"
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// downloads are the pages whose tables can be taken away as a workbook, and
// recordDownloads those of one record.
var (
	downloads       = []string{"courses", "registrations", "teachers", "schools", "dashboard", "monitoring", "analytics", "reports"}
	recordDownloads = []string{"courses", "cohorts"}
	pageFile        = regexp.MustCompile(`^` + Root + `/export/([a-z]+)(/` + uuidPart + `)?\.xlsx$`)
)

func downloadable(parts []string) bool {
	if len(parts) == 2 {
		return slices.Contains(recordDownloads, parts[0])
	}
	return slices.Contains(downloads, parts[0])
}

// download is the button for the page's tables, where it shows any.
func (v *view) download(out *screensv1.GetPageResponse, parts []string) *screensv1.PageAction {
	if out.Header == nil || !downloadable(parts) || !slices.ContainsFunc(out.Blocks, func(b *screensv1.PageBlock) bool { return len(b.GetTable().GetRows()) > 0 }) {
		return nil
	}
	q := url.Values{}
	for k, values := range v.query {
		if !strings.HasSuffix(k, "_page") && k != "page" {
			q[k] = values
		}
	}
	at := Root + "/export/" + strings.Join(parts, "/") + ".xlsx"
	if len(q) > 0 {
		at += "?" + q.Encode()
	}
	return &screensv1.PageAction{Key: "download", Label: "Download", Enabled: true, Download: true, Href: at}
}

// pageExport is a page's tables as a workbook, built by the page itself: a
// file never holds what the page would not show this reader, and never adds
// up to anything else.
func (s *Service) pageExport(ctx context.Context, p auth.Principal, name, record string, query url.Values) (string, []byte, bool, error) {
	parts := []string{name}
	if record != "" {
		parts = append(parts, strings.TrimPrefix(record, "/"))
	}
	if !downloadable(parts) {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	q := url.Values{}
	for k, values := range query {
		if !strings.HasSuffix(k, "_page") && k != "page" {
			q[k] = values
		}
	}
	regional.WholeTables(q)
	page, _, err := s.Build(ctx, p, Root+"/"+strings.Join(parts, "/"), q)
	if err != nil {
		return "", nil, true, err
	}
	sheets, used := []workbook.Sheet{}, map[string]bool{}
	for _, b := range page.Blocks {
		if t := b.GetTable(); t != nil && len(t.Columns) > 0 {
			sheets = append(sheets, regional.SheetOf(t, used))
		}
	}
	if len(sheets) == 0 {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	var out bytes.Buffer
	if err := workbook.WriteIn(ctx, &out, sheets); err != nil {
		return "", nil, true, fail("writing the workbook", err)
	}
	stem := "teacher-learning-" + name
	if tab := regexp.MustCompile(`[^a-z]`).ReplaceAllString(q.Get("tab"), ""); tab != "" {
		stem += "-" + tab
	}
	return stem + "-" + s.today().Format("2006-01-02") + ".xlsx", out.Bytes(), true, nil
}
