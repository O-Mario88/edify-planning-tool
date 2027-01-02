//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/outbox"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pushdelivery"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pushdevices"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/scheduler"
)

var unpadded = base64.RawURLEncoding

// phone is a browser's side of Web Push: its keys, and what its push service
// was handed, decrypted as the browser decrypts it.
type phone struct {
	t      *testing.T
	key    *ecdh.PrivateKey
	secret []byte
	server *httptest.Server
	mu     sync.Mutex
	got    []map[string]any
	answer int
}

func newPhone(t *testing.T) *phone {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &phone{t: t, key: key, secret: make([]byte, 16), answer: http.StatusCreated}
	_, _ = rand.Read(p.secret)
	p.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.answer == http.StatusCreated {
			p.got = append(p.got, p.open(body))
		}
		w.WriteHeader(p.answer)
	}))
	t.Cleanup(p.server.Close)
	return p
}

func (p *phone) open(body []byte) map[string]any {
	salt, size := body[:16], int(body[20])
	sender, err := ecdh.P256().NewPublicKey(body[21 : 21+size])
	if err != nil {
		p.t.Error(err)
		return nil
	}
	shared, _ := p.key.ECDH(sender)
	info := append(append([]byte("WebPush: info\x00"), p.key.PublicKey().Bytes()...), sender.Bytes()...)
	ikm, _ := hkdf.Key(sha256.New, shared, p.secret, string(info), 32)
	key, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, body[21+size:], nil)
	if err != nil {
		p.t.Errorf("the phone could not read what it was sent: %v", err)
		return nil
	}
	var out map[string]any
	_ = json.Unmarshal(bytes.TrimRight(plain, "\x02"), &out)
	return out
}

func (p *phone) told() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.got
	p.got = nil
	return out
}

func (p *phone) signUp() map[string]any {
	return map[string]any{"endpoint": p.server.URL + "/send/abc", "userAgent": "Mozilla/5.0 (Linux; Android 14) Chrome/130 Safari/537",
		"keys": map[string]string{"p256dh": unpadded.EncodeToString(p.key.PublicKey().Bytes()), "auth": unpadded.EncodeToString(p.secret)},
	}
}

// as answers every request as one person.
type as struct{ p auth.Principal }

func (a as) Authenticate(context.Context, string) (auth.Principal, error) { return a.p, nil }

func vapidKeys(t *testing.T) (string, string) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ec, _ := key.ECDH()
	return unpadded.EncodeToString(ec.PublicKey().Bytes()), unpadded.EncodeToString(ec.Bytes())
}

// pushBench is one person's phone, the gateway's side of it, and the worker.
type pushBench struct {
	t       *testing.T
	me      string
	phone   *phone
	http    *httptest.Server
	now     time.Time
	writer  *notificationcenter.Writer
	senders pushdelivery.Senders
}

func newPushBench(t *testing.T, email string) *pushBench {
	ctx := context.Background()
	me := userIDOf(t, email)
	clean := func() {
		for _, sql := range []string{
			`DELETE FROM outbox_event WHERE event_type IN ('notification.push', 'notification.email')`,
			`DELETE FROM notification_delivery WHERE recipient_id = $1`,
			`DELETE FROM notification WHERE recipient_id = $1`,
			`DELETE FROM notification_push_subscription WHERE user_id = $1`,
			`DELETE FROM notification_preference WHERE user_id = $1`,
			`DELETE FROM notice_settings.choice WHERE user_id = $1`,
			`DELETE FROM notice_settings.person WHERE user_id = $1`,
		} {
			args := []any{me}
			if !strings.Contains(sql, "$1") {
				args = nil
			}
			if _, err := admin.Exec(ctx, sql, args...); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
	}
	clean()
	t.Cleanup(clean)
	public, private := vapidKeys(t)
	t.Setenv("WEBPUSH_VAPID_PUBLIC_KEY", public)
	t.Setenv("WEBPUSH_VAPID_PRIVATE_KEY", private)
	b := &pushBench{t: t, me: me, phone: newPhone(t), now: time.Now().UTC()}
	host, _ := url.Parse(b.phone.server.URL)
	b.senders = pushdelivery.Senders{Web: pushdelivery.NewWeb(pushdelivery.WebConfig{PublicKey: public, PrivateKey: private,
		ExtraHosts: []string{host.Hostname()}}, b.phone.server.Client())}
	clock := func() time.Time { return b.now }
	b.writer = notificationcenter.NewWriter(gateway, clock)
	var p auth.Principal
	p.UserID = me
	if err := admin.QueryRow(ctx, `SELECT active_role, roles FROM "user" WHERE id = $1`, me).Scan(&p.ActiveRole, &p.Roles); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	(&pushdevices.Service{DB: gateway, Senders: b.senders, Notices: b.writer, Now: clock}).RegisterHTTP(mux, as{p}, slog.Default())
	b.http = httptest.NewServer(mux)
	t.Cleanup(b.http.Close)
	return b
}

func (b *pushBench) call(method, path string, body any) (int, map[string]any) {
	b.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, b.http.URL+"/api/v1/notifications/"+path, bytes.NewReader(raw))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (b *pushBench) signUp() {
	b.t.Helper()
	if code, out := b.call("POST", "push/subscribe", b.phone.signUp()); code != 200 {
		b.t.Fatalf("signing up: %d %v", code, out)
	}
}

func (b *pushBench) tell(event, category, priority, title, body, route string) {
	b.t.Helper()
	made, err := b.writer.Deliver(context.Background(), notificationcenter.Delivery{RecipientID: b.me, Title: title, Body: body,
		Category: category, Priority: priority, SourceEventType: event, TargetRoute: route, ContextType: "thing", ContextID: title})
	if err != nil || !made {
		b.t.Fatalf("telling: %v %v", made, err)
	}
}

func (b *pushBench) send() []map[string]any {
	b.t.Helper()
	w := outbox.New(gateway, func() time.Time { return b.now }, "test", nil).
		HandleOutside("notification.push", pushdelivery.Handler{Senders: b.senders}.Handle)
	if _, err := w.Drain(context.Background(), 20*time.Second); err != nil {
		b.t.Fatal(err)
	}
	return b.phone.told()
}

func (b *pushBench) settings(change func(map[string]any)) {
	b.t.Helper()
	_, held := b.call("GET", "settings", nil)
	change(held)
	if code, out := b.call("POST", "settings", held); code != 200 {
		b.t.Fatalf("saving the settings: %d %v", code, out)
	}
}

func kindRow(held map[string]any, key string) map[string]any {
	for _, k := range held["kinds"].([]any) {
		if row := k.(map[string]any); row["key"] == key {
			return row
		}
	}
	return nil
}

func TestAPhoneSignsUpIsToldAndOpensTheExactPage(t *testing.T) {
	b := newPushBench(t, "cceo@edify.org")
	if code, out := b.call("POST", "push/subscribe", map[string]any{"endpoint": "https://10.0.0.1/x"}); code != 400 {
		t.Fatalf("an address that is no push service was taken: %d %v", code, out)
	}
	sub := b.phone.signUp()
	sub["announce"] = true
	if code, out := b.call("POST", "push/subscribe", sub); code != 200 || out["device"] != "Android · Chrome" {
		t.Fatalf("%d %v", code, out)
	}
	if got := b.send(); len(got) != 1 || got[0]["title"] != "Phone notifications are on" {
		t.Fatalf("the first message: %v", got)
	}
	// Signing up again is the same device, and is not announced again.
	if code, _ := b.call("POST", "push/subscribe", sub); code != 200 || len(b.send()) != 0 {
		t.Fatal("signing up twice told the phone twice")
	}

	b.tell("weekly_fund_request_approved", "finance", "high", "Request Approved", "Your weekly advance request has been approved.", "/my-plan")
	got := b.send()
	if len(got) != 1 || got[0]["title"] != "Request Approved" || got[0]["unread"] != float64(2) {
		t.Fatalf("%v", got)
	}
	tap := strings.TrimPrefix(got[0]["url"].(string), "/notifications/")
	code, opened := b.call("POST", tap, nil)
	if code != 200 || opened["url"] != "/my-plan" {
		t.Fatalf("the tap opened %d %v", code, opened)
	}
	_, config := b.call("GET", "push/config", nil)
	if config["count"] != float64(1) || config["devices"] != float64(1) || config["enabled"] != true {
		t.Fatalf("after opening it: %v", config)
	}

	// Read in the app before it was sent: the phone is not told.
	b.tell("weekly_fund_request_returned", "finance", "high", "Request returned", "Correct it.", "/my-plan")
	if _, err := b.writer.MarkAllRead(context.Background(), b.me); err != nil {
		t.Fatal(err)
	}
	if got := b.send(); len(got) != 0 {
		t.Fatalf("told of what was read: %v", got)
	}

	// Another person's notice opens nothing of theirs.
	other := userIDOf(t, "hr@edify.org")
	var theirs string
	if err := admin.QueryRow(context.Background(), `INSERT INTO notification (id, created_at, updated_at, recipient_id, recipient_role, title,
  category, target_route, action_required, priority, status, reminder_count)
VALUES ('push-test-other', now(), now(), $1, 'HumanResources', 'Private', 'hr', '/hr', false, 'normal', 'unread', 0) RETURNING id`, other).Scan(&theirs); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `DELETE FROM notification WHERE id = 'push-test-other'`)
	})
	if _, opened := b.call("POST", theirs+"/open", nil); opened["url"] != "/notifications" {
		t.Fatalf("someone else's notice: %v", opened)
	}

	// Signed out: nothing more.
	if _, out := b.call("POST", "push/unsubscribe", map[string]any{"endpoint": sub["endpoint"], "reason": "signed_out"}); out["removed"] != float64(1) {
		t.Fatal(out)
	}
	b.tell("weekly_fund_request_approved", "finance", "high", "Another", "Body.", "/my-plan")
	if got := b.send(); len(got) != 0 {
		t.Fatalf("told after signing out: %v", got)
	}
}

func TestAPhoneIsToldAsItsOwnerChose(t *testing.T) {
	b := newPushBench(t, "cceo@edify.org")
	b.signUp()
	b.settings(func(s map[string]any) { kindRow(s, "activity")["phone"] = false })
	b.tell("school_visit_scheduled", "planning", "normal", "School visit scheduled", "Hope Primary.", "/my-plan")
	b.tell("notice_low", "general", "low", "For later", "Read it when you like.", "/dashboard")
	if got := b.send(); len(got) != 0 {
		t.Fatalf("told of what was turned off: %v", got)
	}

	// Private words stay in the app.
	b.tell("bt.loan.submitted", "business_transformation", "high", "Loan submitted", "Hope Primary asks for UGX 9,000,000.", "/loans")
	b.tell("weekly_fund_request_disbursed", "finance", "high", "Funds disbursed", "UGX 450,000 was sent.", "/my-plan")
	for _, got := range b.send() {
		if strings.Contains(got["body"].(string), "UGX") || strings.Contains(got["body"].(string), "Hope") {
			t.Fatalf("a sum reached the lock screen: %v", got)
		}
	}

	// Quiet hours: held to their end, without losing the message or a try.
	zone, _ := time.LoadLocation("Africa/Kampala")
	b.now = time.Date(b.now.Year(), b.now.Month(), b.now.Day(), 23, 0, 0, 0, zone).UTC()
	b.settings(func(s map[string]any) { s["quietOn"], s["sound"] = true, false })
	b.tell("planning_followup_assigned", "planning", "high", "Follow-up Required", "Your supervisor asks you.", "/my-plan")
	b.tell("security_alert", "general", "urgent", "Urgent", "Now.", "/dashboard")
	if got := b.send(); len(got) != 1 || got[0]["title"] != "Urgent" || got[0]["sound"] != false {
		t.Fatalf("in quiet hours only what is urgent: %v", got)
	}
	var attempts int
	if err := admin.QueryRow(context.Background(), `SELECT attempts FROM outbox_event WHERE event_type = 'notification.push' AND status = 'pending'`).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("the held copy: %d %v", attempts, err)
	}
	b.now = b.now.Add(7*time.Hour + time.Minute)
	if got := b.send(); len(got) != 1 || got[0]["title"] != "Follow-up Required" {
		t.Fatalf("after quiet hours: %v", got)
	}
	if code, _ := b.call("POST", "settings", map[string]any{"quietOn": true, "zone": "Nowhere/Land"}); code != 400 {
		t.Fatalf("a zone that is not one: %d", code)
	}
}

func TestAHundredNoticesAreOneNotification(t *testing.T) {
	b := newPushBench(t, "cceo@edify.org")
	b.signUp()
	for i := range 100 {
		b.tell("core_school_assigned", "planning", "high", fmt.Sprintf("School assigned %d", i), "Schedule it.", "/my-plan")
	}
	if got := b.send(); len(got) != 0 {
		t.Fatalf("the burst was not waited for: %d", len(got))
	}
	b.now = b.now.Add(11 * time.Second)
	got := b.send()
	if len(got) != 1 || got[0]["title"] != "100 new schools assigned" || got[0]["body"] != "Select to review and schedule them." {
		t.Fatalf("%d sent: %v", len(got), got)
	}
	if _, opened := b.call("POST", strings.TrimPrefix(got[0]["url"].(string), "/notifications/"), nil); opened["url"] != "/my-plan" {
		t.Fatalf("they share a page: %v", opened)
	}
	var held int
	if err := admin.QueryRow(context.Background(), `SELECT count(*) FROM notification WHERE recipient_id = $1`, b.me).Scan(&held); err != nil || held != 100 {
		t.Fatalf("the notification centre keeps every one: %d %v", held, err)
	}
}

func TestADeviceThatIsGoneIsForgotten(t *testing.T) {
	b := newPushBench(t, "cceo@edify.org")
	b.signUp()
	b.phone.answer = http.StatusGone
	b.tell("weekly_fund_request_approved", "finance", "high", "Request Approved", "Approved.", "/my-plan")
	b.send()
	if _, out := b.call("GET", "push/devices", nil); len(out["devices"].([]any)) != 0 {
		t.Fatalf("still listed: %v", out)
	}
	if _, out := b.call("POST", "push/test", nil); out["devices"] != float64(0) {
		t.Fatalf("a test to nothing: %v", out)
	}
}

func TestAQueuedCopyIsTakenAtOnce(t *testing.T) {
	b := newPushBench(t, "cceo@edify.org")
	b.signUp()
	b.settings(func(s map[string]any) { s["phone"] = false })
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { scheduler.SendPushNow(ctx, gateway, slog.Default()); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	time.Sleep(500 * time.Millisecond)
	b.now = time.Now().UTC().Add(-time.Second)
	// On again for the queueing, off by the time it is sent.
	if _, err := admin.Exec(ctx, `UPDATE notification_preference SET push_enabled = true WHERE user_id = $1`, b.me); err != nil {
		t.Fatal(err)
	}
	b.settings(func(s map[string]any) { kindRow(s, "approval_responses")["phone"] = false })
	b.tell("weekly_fund_request_approved", "finance", "high", "Request Approved", "Approved.", "/my-plan")
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		var status string
		if err := admin.QueryRow(ctx, `SELECT status FROM notification_delivery WHERE recipient_id = $1 AND channel = 'push'`, b.me).Scan(&status); err == nil && status == "suppressed" {
			return
		}
	}
	t.Fatal("the copy waited for the minute's drain")
}

// Someone who once had phone notifications off altogether and now turns a
// device on is told: only their own press does it, not a device that keeps
// its address current. With them off, the test says so instead of "Sent".
func TestTurningADeviceOnUndoesAnOldOff(t *testing.T) {
	b := newPushBench(t, "cceo@edify.org")
	b.settings(func(s map[string]any) { s["phone"], s["email"] = false, false })
	sub := b.phone.signUp()
	if code, out := b.call("POST", "push/subscribe", sub); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if _, held := b.call("GET", "settings", nil); held["phone"] != false {
		t.Fatal("a device keeping its address current turned them on")
	}
	if code, out := b.call("POST", "push/test", nil); code != 409 || out["reason"] != "all_off" {
		t.Fatalf("a test with everything off: %d %v", code, out)
	}
	sub["announce"] = true
	if code, out := b.call("POST", "push/subscribe", sub); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if _, held := b.call("GET", "settings", nil); held["phone"] != true || held["email"] != false {
		t.Fatalf("after pressing Turn on: %v", held)
	}
	if code, out := b.call("POST", "push/test", nil); code != 200 || out["devices"] != float64(1) {
		t.Fatalf("the test: %d %v", code, out)
	}
	if got := b.send(); len(got) != 1 || got[0]["title"] != "Test notification" {
		t.Fatalf("%v", got)
	}
}
