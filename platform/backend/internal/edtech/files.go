package edtech

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

type store interface {
	Get(ctx context.Context, namespace, name string) ([]byte, error)
}

var filePath = regexp.MustCompile(`^` + Root + `/files/(?:(readiness|observation|project|fault|agreement|consent|photo|content|submission|picture|permission|sheet|exhibition)/` + ref + `|(online)/([0-9a-zA-Z-]{1,30}_[0-9]{4}-[0-9]{2}))/?$`)

// Downloads is the route of the EdTech files and of a page as a workbook.
func (s *Service) Downloads(kept store) func(string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	return func(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
		for _, p := range []string{"oversight", "partners", "programs"} {
			if strings.TrimSuffix(target, "/") == Root+"/"+p+"/export" {
				return func(ctx context.Context, who auth.Principal, q url.Values) (string, []byte, bool, error) {
					return s.export(ctx, who, p, q)
				}, true
			}
		}
		m := filePath.FindStringSubmatch(target)
		if m == nil || kept == nil {
			return nil, false
		}
		return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
			name, stored, err := s.fileOf(ctx, p, m[1]+m[3], orgstructure.LongID(m[2])+m[4])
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

// fileOf is a kept file, for those the record it belongs to is open to.
func (s *Service) fileOf(ctx context.Context, p auth.Principal, kind, id string) (name, stored string, err error) {
	r, err := open(ctx, s.db, p, s.region.Today())
	if err != nil {
		return "", "", err
	}
	if p.InActingAppointment {
		return "", "", pagegate.ErrNotAvailable
	}
	one := func(sql string, into ...any) error {
		err := s.db.QueryRow(ctx, sql, id).Scan(into...)
		if errors.Is(err, pgx.ErrNoRows) {
			return pagegate.ErrNotAvailable
		}
		return err
	}
	may := false
	switch kind {
	case "readiness", "observation", "fault", "project":
		var country, schoolID string
		sql := map[string]string{"readiness": `SELECT photo, country_id::text, school_id FROM edtech.readiness WHERE id::text = $1`, "observation": `SELECT photo, country_id::text, school_id FROM edtech.observation WHERE id::text = $1`, "project": `SELECT photo, country_id::text, school_id FROM edtech.project_look WHERE id::text = $1`, "fault": `SELECT photo, country_id::text, school_id FROM edtech.fault WHERE id::text = $1`}[kind]
		if err := one(sql, &stored, &country, &schoolID); err != nil {
			return "", "", err
		}
		name = kind + path.Ext(stored)
		if may = r.watches(country); !may {
			of, found, err := readSchool(ctx, s.db, schoolID)
			if err != nil {
				return "", "", err
			}
			if found {
				if may, err = r.visits(ctx, of, s.now()); err != nil {
					return "", "", err
				}
			}
		}
	case "online":
		project, month := splitReport(id)
		var country string
		id = project
		if err := s.db.QueryRow(ctx, `SELECT m.report_name, m.report, g.country_id::text FROM edtech.online_month m JOIN edtech.program g ON g.project_id = m.project_id WHERE m.project_id = $1 AND m.month::text = $2`, project, month).Scan(&name, &stored, &country); errors.Is(err, pgx.ErrNoRows) {
			return "", "", pagegate.ErrNotAvailable
		} else if err != nil {
			return "", "", fail("reading the month's report", err)
		}
		may = r.watches(country)
	case "submission", "picture", "permission":
		column := map[string]string{"submission": "document", "picture": "photo", "permission": "consent"}[kind]
		var of string
		if err := one(`SELECT `+column+`_name, `+column+`, innovation_id::text FROM edtech.entry WHERE id::text = $1`, &name, &stored, &of); err != nil {
			return "", "", err
		}
		list, err := readInnovations(ctx, s.db, `i.id = $1::uuid`, of)
		if err != nil || len(list) == 0 {
			return "", "", err
		}
		// The signed consent names people.
		if may = r.marksIn(list[0].Country); !may && kind != "permission" {
			if may, err = r.seesProject(ctx, s, list[0]); err != nil {
				return "", "", err
			}
		}
	case "sheet":
		var country string
		if err := one(`SELECT k.sheet_name, k.sheet, e.country_id::text FROM edtech.score k JOIN edtech.entry n ON n.id = k.entry_id JOIN edtech.event e ON e.id = n.event_id WHERE k.id::text = $1`, &name, &stored, &country); err != nil {
			return "", "", err
		}
		may = r.marksIn(country)
	case "exhibition":
		var country string
		if err := one(`SELECT f.name, f.stored, e.country_id::text FROM edtech.exhibition_file f JOIN edtech.event e ON e.id = f.event_id WHERE f.id::text = $1`, &name, &stored, &country); err != nil {
			return "", "", err
		}
		may = r.trades(country)
	case "agreement":
		var countries []string
		var region string
		if err := one(`SELECT a.file_name, a.stored_name, a.countries::text[], v.region_id::text FROM edtech.agreement a JOIN edtech.vendor v ON v.id = a.vendor_id WHERE a.id::text = $1`, &name, &stored, &countries, &region); err != nil {
			return "", "", err
		}
		may = r.May(region, orgstructure.EdTechManage)
		for _, c := range countries {
			may = may || r.trades(c)
		}
	case "content":
		var region string
		if err := one(`SELECT file_name, stored_name, region_id::text FROM edtech.content WHERE id::text = $1`, &name, &stored, &region); err != nil {
			return "", "", err
		}
		may = len(r.places(func(c string) bool {
			at, _ := r.placeOf(c)
			return at.Region.ID == region && (r.watches(c) || r.runsOnline(c))
		})) > 0
	default:
		rows, err := s.db.Query(ctx, storySQL+`t.id::text = $1`, id)
		if err != nil {
			return "", "", fail("reading the story", err)
		}
		x, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[story])
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", pagegate.ErrNotAvailable
		}
		if err != nil {
			return "", "", fail("reading the story", err)
		}
		// The signed consent names people: only those who judge or lead the
		// story open it.
		may = r.readsStory(x) && (kind == "photo" || x.Author == p.UserID || r.judges(x) || r.leadsIn(x.Country))
		if err := one(`SELECT CASE WHEN `+map[string]string{"photo": "true", "consent": "false"}[kind]+` THEN photo_name ELSE consent_name END, CASE WHEN `+map[string]string{"photo": "true", "consent": "false"}[kind]+` THEN photo_file ELSE consent_file END FROM edtech.story WHERE id::text = $1`, &name, &stored); err != nil {
			return "", "", err
		}
	}
	if !may || stored == "" {
		return "", "", pagegate.ErrNotAvailable
	}
	return name, stored, nil
}

// export is a page's tables as a workbook, built by the page itself, so
// that a file never holds what the page would not show this reader.
func (s *Service) export(ctx context.Context, p auth.Principal, name string, query url.Values) (string, []byte, bool, error) {
	q := url.Values{}
	for k, v := range query {
		if !strings.HasSuffix(k, "_page") {
			q[k] = v
		}
	}
	regional.WholeTables(q)
	page, _, err := s.Build(ctx, p, Root+"/"+name, q)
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
	var buf bytes.Buffer
	if err := workbook.Write(&buf, sheets); err != nil {
		return "", nil, true, fail("writing the workbook", err)
	}
	tab, fy := q.Get("tab"), q.Get("fy")
	if tab == "" {
		tab = "all"
	}
	if fy == "" {
		fy = schooldirectory.OperationalFY(s.now())
	}
	return fmt.Sprintf("edtech-%s-%s-fy%s.xlsx", name, regexp.MustCompile(`[^a-z]`).ReplaceAllString(tab, ""), regexp.MustCompile(`[^0-9]`).ReplaceAllString(fy, "")), buf.Bytes(), true, nil
}
