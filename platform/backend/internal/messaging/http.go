package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// Authenticator authenticates a Bearer Authorization header.
type Authenticator interface {
	Authenticate(ctx context.Context, header string) (auth.Principal, error)
}

// ThreadMessage is one message inside an opened conversation.
type ThreadMessage struct {
	ID                string       `json:"id"`
	SenderID          string       `json:"senderId"`
	SenderName        string       `json:"senderName"`
	Body              string       `json:"body"`
	IsSystemGenerated bool         `json:"isSystemGenerated"`
	CreatedAt         time.Time    `json:"createdAt"`
	Attachments       []Attachment `json:"attachments"`
}

// ThreadDetail is the full native Go conversation view (marks thread read).
type ThreadDetail struct {
	ID                string          `json:"id"`
	Subject           string          `json:"subject"`
	Priority          string          `json:"priority"`
	IsSystemGenerated bool            `json:"isSystemGenerated"`
	Starred           bool            `json:"starred"`
	Archived          bool            `json:"archived"`
	ContextType       string          `json:"contextType,omitempty"`
	ContextID         string          `json:"contextId,omitempty"`
	ContextLabel      string          `json:"contextLabel,omitempty"`
	CanReply          bool            `json:"canReply"`
	Participants      []string        `json:"participants"`
	Messages          []ThreadMessage `json:"messages"`
}

// NativeStore opens conversations and keeps what one person does with theirs
// (read, starred, filed away), and offers the records to write about. New
// messages and replies are internal/messagedesk's.
type NativeStore struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// NewNativeStore builds a Django-independent messaging store.
func NewNativeStore(pool *pgxpool.Pool, now func() time.Time) *NativeStore {
	if now == nil {
		now = time.Now
	}
	return &NativeStore{pool: pool, now: now}
}

// errClosed is a conversation the person may not open, or that is not there.
var errClosed = errors.New("This conversation is unavailable or you no longer have access to its record.")

// OpenThread marks a conversation read and returns it whole, to someone who
// takes part in it (or the Admin) and may still open its record.
func (s *NativeStore) OpenThread(ctx context.Context, p auth.Principal, threadID string) (ThreadDetail, error) {
	var detail ThreadDetail
	var archivedAt *time.Time
	may, err := mayOpenThread(ctx, s.pool, newGate(s.pool, p, s.now()), p, threadID)
	if err != nil {
		return ThreadDetail{}, err
	}
	if !may {
		return ThreadDetail{}, errClosed
	}
	if err := s.pool.QueryRow(ctx, `
SELECT t.id, t.subject, COALESCE(t.priority, 'normal'), t.is_system_generated,
       COALESCE(t.context_type, ''), COALESCE(t.context_id, ''), COALESCE(t.context_label, ''),
       COALESCE(mp.starred, false), mp.archived_at,
       EXISTS (SELECT 1 FROM messaging_messageparticipant o WHERE o.thread_id = t.id AND o.user_id <> $2)
  FROM messaging_messagethread t
  LEFT JOIN messaging_messageparticipant mp ON mp.thread_id = t.id AND mp.user_id = $2
 WHERE t.id = $1`, threadID, p.UserID).Scan(
		&detail.ID, &detail.Subject, &detail.Priority, &detail.IsSystemGenerated,
		&detail.ContextType, &detail.ContextID, &detail.ContextLabel, &detail.Starred, &archivedAt, &detail.CanReply,
	); err != nil {
		return ThreadDetail{}, fmt.Errorf("messaging: reading the conversation: %w", err)
	}
	if kind := contextLabel(detail.ContextType); kind != "" {
		detail.ContextLabel = strings.Trim(kind+" · "+detail.ContextLabel, " ·")
	}
	detail.Archived = archivedAt != nil

	// Mark thread read for this participant atomically.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return ThreadDetail{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var marked bool
	if err := tx.QueryRow(ctx, `SELECT gateway_messaging.mark_thread_read($1, $2, $3)`,
		threadID, p.UserID, s.now().UTC()).Scan(&marked); err != nil {
		return ThreadDetail{}, err
	}
	// Its notices are read with it, however it was opened: the bell must not
	// go on announcing a message the person has read.
	if _, err := tx.Exec(ctx, `SELECT gateway_notifications.mark_read(n.id, $2, $3) FROM notification n
 WHERE n.recipient_id = $2 AND n.context_type = 'Message' AND n.status = 'unread' AND gateway_messaging.thread_of(n.context_id, $2) = $1`,
		threadID, p.UserID, s.now().UTC()); err != nil {
		return ThreadDetail{}, fmt.Errorf("messaging: reading the conversation's notices: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ThreadDetail{}, err
	}

	// Participants list.
	pRows, err := s.pool.Query(ctx, `
SELECT COALESCE(u.name, mp.user_id)
  FROM messaging_messageparticipant mp
  LEFT JOIN "user" u ON u.id = mp.user_id
 WHERE mp.thread_id = $1
 ORDER BY mp.created_at ASC`, threadID)
	if err != nil {
		return ThreadDetail{}, err
	}
	for pRows.Next() {
		var name string
		if scanErr := pRows.Scan(&name); scanErr == nil {
			detail.Participants = append(detail.Participants, name)
		}
	}
	pRows.Close()

	// Ordered messages via SECURITY DEFINER participant-gated reader.
	mRows, err := s.pool.Query(ctx, `
SELECT id, sender_id, sender_name, body, is_system_generated, created_at
  FROM gateway_messaging.read_thread_messages($1, $2)`, threadID, p.UserID)
	if err != nil {
		return ThreadDetail{}, err
	}
	defer mRows.Close()
	detail.Messages = []ThreadMessage{}
	for mRows.Next() {
		var msg ThreadMessage
		if err := mRows.Scan(&msg.ID, &msg.SenderID, &msg.SenderName, &msg.Body, &msg.IsSystemGenerated, &msg.CreatedAt); err != nil {
			return ThreadDetail{}, err
		}
		detail.Messages = append(detail.Messages, msg)
	}
	if err := mRows.Err(); err != nil {
		return ThreadDetail{}, err
	}
	mRows.Close()
	files, err := attachments(ctx, s.pool, threadID, "", p.UserID)
	if err != nil {
		return ThreadDetail{}, err
	}
	for _, f := range files {
		for i := range detail.Messages {
			if detail.Messages[i].ID == f.message {
				detail.Messages[i].Attachments = append(detail.Messages[i].Attachments, f)
			}
		}
	}
	return detail, nil
}

// stateActions are what a person does with their own copy of a conversation.
var stateActions = []string{"star", "unstar", "archive", "unarchive"}

// UpdateState stars/unstars or archives/unarchives a thread for caller only.
func (s *NativeStore) UpdateState(ctx context.Context, p auth.Principal, threadID, action string) error {
	if !in(stateActions, action) {
		return refuse("Choose to star the conversation or to file it away.")
	}
	may, err := mayOpenThread(ctx, s.pool, newGate(s.pool, p, s.now()), p, threadID)
	if err != nil {
		return err
	}
	if !may {
		return errClosed
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var changed bool
	if err := tx.QueryRow(ctx,
		`SELECT gateway_messaging.update_participant_state($1, $2, $3, $4)`,
		threadID, p.UserID, action, s.now().UTC(),
	).Scan(&changed); err != nil {
		return err
	}
	if !changed {
		return errClosed
	}
	return tx.Commit(ctx)
}

// RegisterHTTP mounts the Messages page's own endpoints on mux.
func (s *NativeStore) RegisterHTTP(mux *http.ServeMux, auther Authenticator) {
	handle := func(route string, answer func(r *http.Request, p auth.Principal) (any, error)) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			p, err := auther.Authenticate(r.Context(), r.Header.Get("Authorization"))
			if err != nil {
				writeMsgJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in to continue."})
				return
			}
			var body any
			if err = mayOpen(p); err == nil {
				body, err = answer(r, p)
			}
			var refused *Refusal
			switch {
			case err == nil:
				writeMsgJSON(w, http.StatusOK, body)
			case errors.Is(err, errClosed) || errors.Is(err, pagegate.ErrNotAvailable):
				writeMsgJSON(w, http.StatusForbidden, map[string]string{"error": errClosed.Error()})
			case errors.As(err, &refused):
				writeMsgJSON(w, http.StatusBadRequest, map[string]string{"error": refused.Message})
			default:
				slog.ErrorContext(r.Context(), "the Messages page could not be answered", "route", route, "error", err.Error())
				writeMsgJSON(w, http.StatusInternalServerError, map[string]string{"error": "Messages could not be read. Try again."})
			}
		})
	}
	// What a new message may be about: the kinds, one kind's records, and
	// the drafts not sent yet.
	handle("GET /api/v1/messages/records", func(r *http.Request, p auth.Principal) (any, error) {
		w, kind := NewComposer(s.pool, p, s.now()), r.URL.Query().Get("type")
		if kind == "" {
			kind = rules.ContextTabs[0][0]
		}
		records, err := w.Records(r.Context(), kind, r.URL.Query().Get("q"))
		if err != nil {
			return nil, err
		}
		drafts, err := w.Drafts(r.Context())
		if err != nil {
			return nil, err
		}
		tabs := []map[string]string{}
		for _, t := range Tabs() {
			tabs = append(tabs, map[string]string{"key": t[0], "label": t[1]})
		}
		return map[string]any{"type": kind, "tabs": tabs, "records": records, "drafts": drafts, "written": NamesOwnRecord(kind)}, nil
	})
	handle("GET /api/v1/messages/threads/{id}", func(r *http.Request, p auth.Principal) (any, error) {
		return s.OpenThread(r.Context(), p, r.PathValue("id"))
	})
	// A notice links to its message; the page opens the conversation.
	handle("GET /api/v1/message-threads/{id}", func(r *http.Request, p auth.Principal) (any, error) {
		var thread *string
		if err := s.pool.QueryRow(r.Context(), `SELECT gateway_messaging.thread_of($1, $2)`, r.PathValue("id"), p.UserID).Scan(&thread); err != nil {
			return nil, err
		}
		if thread == nil {
			return nil, errClosed
		}
		return map[string]string{"threadId": *thread}, nil
	})
	handle("POST /api/v1/messages/threads/{id}/state", func(r *http.Request, p auth.Principal) (any, error) {
		var in struct {
			Action string `json:"action"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&in); err != nil {
			return nil, refuse("Choose to star the conversation or to file it away.")
		}
		return map[string]bool{"ok": true}, s.UpdateState(r.Context(), p, r.PathValue("id"), in.Action)
	})
}

func writeMsgJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
