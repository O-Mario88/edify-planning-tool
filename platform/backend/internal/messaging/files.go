package messaging

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// FilesNamespace is where the files messages carry are kept, privately.
const FilesNamespace = "message_attachments"

// Attachment is one file of a message.
type Attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int    `json:"size"`
	Href string `json:"href"`

	message, thread, stored string
}

// attachments are a thread's files, or the one named, for someone who takes
// part in the thread.
func attachments(ctx context.Context, db schooldirectory.Querier, threadID, fileID, userID string) ([]Attachment, error) {
	rows, err := db.Query(ctx, `SELECT id, message_id, thread_id, file, file_name, file_size FROM gateway_messaging.attachments($1, $2, $3)`, threadID, fileID, userID)
	if err != nil {
		return nil, fmt.Errorf("messaging: reading the files: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Attachment, error) {
		var a Attachment
		err := row.Scan(&a.ID, &a.message, &a.thread, &a.stored, &a.Name, &a.Size)
		a.Href = "/messages/attachments/" + url.PathEscape(a.ID)
		return a, err
	})
	if err != nil {
		return nil, fmt.Errorf("messaging: reading the files: %w", err)
	}
	return out, nil
}

var filePath = regexp.MustCompile(`^/messages/attachments/([^/]+)/?$`)

// FileReader reads one private file.
type FileReader interface {
	Get(ctx context.Context, ns, name string) ([]byte, error)
}

// FileRoute answers a message's file
// (message_views.message_attachment_download_view): only for someone who may
// open its conversation, and "not found" for anyone else, or when the file
// is not kept here.
func FileRoute(db schooldirectory.Querier, files FileReader, now func() time.Time) func(string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	return func(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
		m := filePath.FindStringSubmatch(target)
		if m == nil {
			return nil, false
		}
		return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
			if err := mayOpen(p); err != nil {
				return "", nil, true, err
			}
			list, err := attachments(ctx, db, "", m[1], p.UserID)
			if err != nil {
				return "", nil, true, err
			}
			if len(list) == 0 {
				return "", nil, true, pagegate.ErrNotAvailable
			}
			may, err := mayOpenThread(ctx, db, newGate(db, p, now()), p, list[0].thread)
			if err != nil {
				return "", nil, true, err
			}
			name, kept := strings.CutPrefix(list[0].stored, FilesNamespace+"/")
			if !may || !kept || strings.Contains(name, "/") {
				return "", nil, true, pagegate.ErrNotAvailable
			}
			body, err := files.Get(ctx, FilesNamespace, name)
			if err != nil {
				return "", nil, true, fmt.Errorf("messaging: reading a file: %w", err)
			}
			return list[0].Name, body, true, nil
		}, true
	}
}
