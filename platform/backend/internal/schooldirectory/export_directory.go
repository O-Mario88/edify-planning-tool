package schooldirectory

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// exportRefusal is require_export_permission's refusal.
const exportRefusal = "Your role does not include data export."

var directoryExportHeaders = []string{"School ID", "Name", "Type", "District", "Sub-county", "Region", "Enrollment",
	"Cluster Status", "SSA Status", "Planning Readiness"}

// Export is school_directory_context's export: every school the page's
// filters, gap and tab keep, by name, as schools_export.csv or (a plain
// sheet "Schools") schools_export.xlsx. handled is false for a region
// filter, which Go's directory does not read yet.
func (s *Service) Export(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	format := strings.TrimSpace(query.Get("export"))
	if format != "csv" && format != "xlsx" {
		return "", nil, false, nil
	}
	if strings.TrimSpace(query.Get("region")) != "" {
		return "", nil, false, nil
	}
	headers, out, err := s.ExportRows(ctx, p, query)
	if err != nil {
		return "", nil, true, err
	}
	if format == "xlsx" {
		var buf bytes.Buffer
		err := workbook.WriteIn(ctx, &buf, []workbook.Sheet{{Title: "Schools", Headers: headers, Rows: out, Plain: true}})
		return "schools_export.xlsx", buf.Bytes(), true, err
	}
	body, err := workbook.CSV(append([][]workbook.Cell{workbook.Texts(headers...)}, out...)...)
	return "schools_export.csv", body, true, err
}

// ExportRows are the export's column headings and the schools the page's
// filters, gap and tab keep for this reader, by name.
func (s *Service) ExportRows(ctx context.Context, p auth.Principal, query url.Values) ([]string, [][]workbook.Cell, error) {
	if !rules.PageAccess[p.ActiveRole].Directory {
		return nil, nil, pagegate.ErrNotAvailable
	}
	if err := mayExport(p); err != nil {
		return nil, nil, err
	}
	get := func(key string) string { return strings.TrimSpace(query.Get(key)) }
	req := &screensv1.GetSchoolDirectoryRequest{Q: get("q"), Fy: get("fy"), District: get("district"), SubCounty: get("sub_county"),
		SchoolType: get("school_type"), ClusterStatus: get("cluster_status"), ProjectStatus: get("project_status"),
		Tab: get("tab"), Gap: get("gap")}
	if req.Tab == "" {
		req.Tab = "all"
	}
	d, err := s.listingFor(ctx, p, req, s.now())
	if err != nil {
		return nil, nil, err
	}
	return s.exported(ctx, d.listing)
}

// ReachRows are the same columns for every operating school in the reader's
// reach, a Program Lead's team's included: what the country map draws.
func (s *Service) ReachRows(ctx context.Context, p auth.Principal) ([]string, [][]workbook.Cell, error) {
	if err := mayExport(p); err != nil {
		return nil, nil, err
	}
	scope, err := resolveScope(ctx, s.db, p, s.now())
	if err != nil {
		return nil, nil, err
	}
	b := &sqlb{}
	b.and(operating)
	b.and(b.reach(scope))
	return s.exported(ctx, b)
}

func mayExport(p auth.Principal) error {
	if !rules.PageAccess[p.ActiveRole].DataExport {
		return workbook.Refusal(exportRefusal)
	}
	return nil
}

func (s *Service) exported(ctx context.Context, listing *sqlb) ([]string, [][]workbook.Cell, error) {
	rows, err := s.db.Query(ctx, `SELECT COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(s.school_type, ''),
  COALESCE(d.name, ''), COALESCE(sc.name, ''), COALESCE(r.name, ''), COALESCE(s.enrollment, 0), COALESCE(s.cluster_status, ''),
  COALESCE(s.current_fy_ssa_status, ''), COALESCE(s.planning_readiness, '')
FROM school s LEFT JOIN district d ON d.id = s.district_id LEFT JOIN sub_county sc ON sc.id = s.sub_county_id
LEFT JOIN region r ON r.id = s.region_id WHERE `+listing.where()+` ORDER BY s.name, s.id`, listing.args...)
	if err != nil {
		return nil, nil, fmt.Errorf("schooldirectory: reading the schools to export: %w", err)
	}
	defer rows.Close()
	out := [][]workbook.Cell{}
	for rows.Next() {
		var code, name, kind, district, subCounty, region, cluster, ssa, readiness string
		var enrollment int64
		if err := rows.Scan(&code, &name, &kind, &district, &subCounty, &region, &enrollment, &cluster, &ssa, &readiness); err != nil {
			return nil, nil, err
		}
		// school.enrollment or "".
		enrolled := workbook.Text("")
		if enrollment != 0 {
			enrolled = workbook.Int(enrollment)
		}
		out = append(out, []workbook.Cell{workbook.Text(code), workbook.Text(name), workbook.Text(kind), workbook.Text(district),
			workbook.Text(subCounty), workbook.Text(region), enrolled, workbook.Text(cluster), workbook.Text(ssa), workbook.Text(readiness)})
	}
	return directoryExportHeaders, out, rows.Err()
}
