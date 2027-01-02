//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
)

// asks reads one of the Messages page's own endpoints.
func (r recordPages) asks(who, path string, into any) int {
	r.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+path, nil)
	req.Header.Set("Authorization", "Bearer "+r.tokens[who])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	if into != nil && res.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, into); err != nil {
			r.Fatalf("%s: %v", path, err)
		}
	}
	return res.StatusCode
}

// Journey 23 of the acceptance list: a message about a school reaches the
// other person's bell and phone, its notice opens that very conversation,
// opening it marks it read, and the answer comes back the same way.
func TestAMessageReachesThePhoneAndIsReadInItsConversation(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	lead := r.one(`SELECT id FROM "user" WHERE email = 'pl1@edify.org'`)
	officer := r.one(`SELECT id FROM "user" WHERE email = 'cceo@edify.org'`)
	device := cuid.New()
	if _, err := admin.Exec(ctx, `INSERT INTO notification_push_subscription (created_at, updated_at, id, user_id, endpoint, endpoint_hash, p256dh, auth, user_agent, device_label, failure_count, last_error, revoked_reason, kind)
VALUES (now(), now(), $1, $2, 'https://push.invalid/journey', $1, 'k', 'a', '', 'Journey phone', 0, '', '', 'web')`, device, lead); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, `DELETE FROM notification_push_subscription WHERE id = $1`, device) })
	school := r.newSchool("cceo", "JRN-123", "Fernwood Ridge Primary School")
	before := unreadOf(t, r.tokens["pl1"])

	r.kept(r.fills("cceo", "/messages/new?context_type=school&context_id="+school, map[string]string{"recipient_ids": lead,
		"subject": "Fernwood visit", "body": "The head teacher asks for Tuesday."}), "Message sent")
	message := r.one(`SELECT id FROM message WHERE body = 'The head teacher asks for Tuesday.' ORDER BY created_at DESC LIMIT 1`)
	notice := r.one(`SELECT id FROM notification WHERE context_id = '` + message + `' AND recipient_id = '` + lead + `'`)
	r.is(`SELECT target_route || ' ' || status FROM notification WHERE id = '`+notice+`'`, "/messages/"+message+" unread")
	// A deployment that holds the phone keys queues one copy for the lead's phone.
	for range 2 {
		if err := pgx.BeginTxFunc(ctx, gateway, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
			return plreview.PushReadiness{Web: true}.QueueCopy(ctx, tx, notice, lead, time.Now())
		}); err != nil {
			t.Fatal(err)
		}
	}
	r.is(`SELECT count(*)::text || ' ' || min(payload ->> 'subscriptionId') FROM outbox_event WHERE event_type = 'notification.push' AND payload ->> 'notificationId' = '`+notice+`'`, "1 "+device)
	if got := unreadOf(t, r.tokens["pl1"]); got != before+1 {
		t.Errorf("unread went from %d to %d", before, got)
	}

	// The notice opens the conversation, for the two people in it alone.
	var at struct{ ThreadID string }
	if code := r.asks("pl1", "/api/v1/message-threads/"+message, &at); code != http.StatusOK || at.ThreadID == "" {
		t.Fatalf("the notice's link: %d %v", code, at)
	}
	for _, other := range []string{"pl2", "accountant"} {
		for _, path := range []string{"/api/v1/message-threads/" + message, "/api/v1/messages/threads/" + at.ThreadID} {
			if code := r.asks(other, path, nil); code != http.StatusForbidden {
				t.Errorf("%s as %s: %d", path, other, code)
			}
		}
	}
	var thread struct {
		Subject, ContextLabel string
		Messages              []struct{ ID, Body string }
	}
	if code := r.asks("pl1", "/api/v1/messages/threads/"+at.ThreadID, &thread); code != http.StatusOK || thread.Subject != "Fernwood visit" ||
		!strings.Contains(thread.ContextLabel, "Fernwood Ridge") || len(thread.Messages) != 1 || thread.Messages[0].ID != message {
		t.Fatalf("the conversation: %d %+v", code, thread)
	}
	if got := unreadOf(t, r.tokens["pl1"]); got != before {
		t.Errorf("read, the badge still counts %d, not %d", got, before)
	}
	r.is(`SELECT status FROM notification WHERE id = '`+notice+`'`, "read")

	// The answer comes back the same way, once.
	r.kept(r.fills("pl1", "/messages/thread/"+at.ThreadID+"/reply", map[string]string{"body": "Tuesday is fine."}), "")
	r.is(`SELECT count(*)::text FROM notification n JOIN message m ON m.id = n.context_id WHERE m.thread_id = '`+at.ThreadID+`' AND n.recipient_id = '`+officer+`'`, "1")
	r.refused(r.press("pl2", "/messages/thread/"+at.ThreadID+"/reply", "", map[string]string{"body": "Me too"}), "not a participant")
}
