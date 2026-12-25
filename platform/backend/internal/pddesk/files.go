package pddesk

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationjobs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

var filePath = regexp.MustCompile(`^` + page + `/(evidence|certificate)/([^/]+?)(/pdf)?$`)

type fileRead = func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error)

// FileRoute answers a request's attachments and certificates
// (pd_evidence_file_view, pd_certificate_file_view): the employee's, their
// supervisor's, HR's and the leadership's to open.
func FileRoute(db schooldirectory.Querier, files desk.Files) func(string) (fileRead, bool) {
	return func(target string) (fileRead, bool) {
		m := filePath.FindStringSubmatch(target)
		if m == nil {
			return nil, false
		}
		sql := `SELECT f.uri, f.original_name, r.staff_id FROM pd_evidence f JOIN pd_request r ON r.id = f.request_id WHERE f.id = $1`
		if m[1] == "certificate" {
			sql = `SELECT f.uri, f.original_name, r.staff_id FROM pd_certificate f JOIN pd_request r ON r.id = f.request_id WHERE f.id = $1`
		}
		return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
			var stored, name, staff string
			err := db.QueryRow(ctx, sql, m[2]).Scan(&stored, &name, &staff)
			if errors.Is(err, pgx.ErrNoRows) {
				return "", nil, true, pagegate.ErrNotAvailable
			}
			if err != nil {
				return "", nil, true, fmt.Errorf("pddesk: reading a file's record: %w", err)
			}
			if staff != p.StaffProfileID && !desk.Among(p.ActiveRole, hr, director, regional, admin) {
				_, boss, err := notificationjobs.PDSupervisorOf(ctx, db, staff)
				if err != nil {
					return "", nil, true, err
				}
				if boss == "" || boss != p.UserID {
					return "", nil, true, pagegate.ErrNotAvailable
				}
			}
			body, err := files.Get(ctx, namespace, stored)
			if err != nil {
				return "", nil, true, fmt.Errorf("pddesk: reading a file: %w", err)
			}
			return name, body, true, nil
		}, true
	}
}
