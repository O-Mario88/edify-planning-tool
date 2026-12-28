package programlead

import (
	"context"
	"errors"
	"net/url"
	"regexp"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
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
	}
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (!may || stored == "") {
		return "", "", pagegate.ErrNotAvailable
	}
	if err != nil {
		return "", "", fail("finding a file", err)
	}
	return name, stored, nil
}
