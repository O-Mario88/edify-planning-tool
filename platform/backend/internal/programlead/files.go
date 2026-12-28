package programlead

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

type store interface {
	Get(ctx context.Context, namespace, name string) ([]byte, error)
}

var filePath = regexp.MustCompile(`^` + Root + `/files/(follow-up|kept)/([0-9a-f-]{36})/?$`)

// Downloads is the route of these pages' files.
func (s *Service) Downloads(kept store) func(string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	return func(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
		m := filePath.FindStringSubmatch(target)
		if m == nil || kept == nil {
			return nil, false
		}
		return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
			name, stored, err := s.fileOf(ctx, p, m[1], m[2])
			if err != nil {
				return "", nil, true, err
			}
			body, err := kept.Get(ctx, FileNamespace, stored)
			if err != nil {
				return "", nil, true, fail("reading a file", err)
			}
			return name, body, true, nil
		}, true
	}
}

// fileOf is a kept file, for those its record is open to.
func (s *Service) fileOf(ctx context.Context, p auth.Principal, kind, id string) (name, stored string, err error) {
	if p.InActingAppointment || p.UserID == "" {
		return "", "", pagegate.ErrNotAvailable
	}
	r, err := open(ctx, s.db, p, s.region.Today())
	if err != nil {
		return "", "", err
	}
	may := false
	switch kind {
	case "follow-up":
		var task string
		if err = s.db.QueryRow(ctx, `SELECT t.file_name, t.stored_name, t.task_id FROM org_structure.task_file t JOIN program_lead.follow_up f ON f.task_id = t.task_id WHERE t.id = $1::uuid`, id).Scan(&name, &stored, &task); err != nil {
			break
		}
		// The file of a part passed on opens for whoever reads the follow-up
		// above it.
		list, err := r.follows(ctx, `f.task_id = $1 OR f.task_id IN (SELECT unnest(ARRAY[root_id, parent_id]) FROM program_lead.follow_up WHERE task_id = $1)`, task)
		if err != nil {
			return "", "", err
		}
		for _, f := range list {
			may = may || f.readable()
		}
	case "kept":
		var of, record string
		if err = s.db.QueryRow(ctx, `SELECT file_name, stored_name, of_kind, of_id::text FROM program_lead.kept_file WHERE id = $1::uuid`, id).Scan(&name, &stored, &of, &record); err != nil {
			break
		}
		if of == "coaching" {
			list, err := readCoaching(ctx, s.db, `g.id::text = $1`, record)
			if err != nil {
				return "", "", err
			}
			may = len(list) > 0 && list[0].inside(p.UserID)
			break
		}
		// Every other file opens for whoever its record opens for.
		page := map[string]string{"observation": qualityPage, "review": reviewPage, "practice": practicePage}[of]
		if _, _, err := s.Build(ctx, p, page+"/"+record, url.Values{}); err != nil {
			return "", "", err
		}
		may = page != ""
	}
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (!may || stored == "") {
		return "", "", pagegate.ErrNotAvailable
	}
	if err != nil {
		return "", "", fail("finding a file", err)
	}
	return name, stored, nil
}

// Export is a page's tables as a workbook, built by the page itself, so that
// a file never holds what the page would not show its reader.
func (s *Service) Export(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	if m := reportFile.FindStringSubmatch(target); m != nil {
		return s.reportFile(m[1], m[2]), true
	}
	page, ok := strings.CutSuffix(strings.TrimSuffix(target, "/"), "/export")
	if !ok || !strings.HasPrefix(page, Root+"/") {
		return nil, false
	}
	if _, known := pages[strings.Split(strings.TrimPrefix(page, Root+"/"), "/")[0]]; !known {
		return nil, false
	}
	return func(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
		q := maps.Clone(query)
		if q == nil {
			q = url.Values{}
		}
		regional.WholeTables(q)
		answer, _, err := s.Build(ctx, p, page, q)
		if err != nil {
			return "", nil, true, err
		}
		sheets, used := []workbook.Sheet{}, map[string]bool{}
		for _, b := range answer.Blocks {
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
		name := "program-" + strings.ReplaceAll(strings.TrimPrefix(page, Root+"/"), "/", "-")
		if tab := query.Get("tab"); tab != "" && slices.ContainsFunc(oversightTabs, func(t [2]string) bool { return t[0] == tab }) {
			name += "-" + tab
		}
		return name + ".xlsx", out.Bytes(), true, nil
	}, true
}
