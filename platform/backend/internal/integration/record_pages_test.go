//go:build integration

package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" // #nosec G505 -- RFC 6238 authenticator codes.
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/server"
)

// The pages about one record (docs/migration/199-record-pages-in-go.md):
// each opened by who may and refused to who may not, with nothing of the
// existing application behind the gateway, and each of their own actions
// saved.

func runSQL(t *testing.T, file string) {
	t.Helper()
	sql, err := os.ReadFile(file) // #nosec G304 -- a fixture of this package.
	if err != nil {
		t.Fatal(err)
	}
	conn, err := admin.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Conn().PgConn().Exec(context.Background(), string(sql)).ReadAll(); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	// The fixture's own functions go with its session.
	if _, err := conn.Exec(context.Background(), `DISCARD TEMP`); err != nil {
		t.Fatal(err)
	}
}

type recordPages struct {
	*testing.T
	tokens map[string]string
}

func openRecords(t *testing.T) recordPages {
	t.Helper()
	runSQL(t, "testdata/record_pages_clear.sql")
	runSQL(t, "testdata/record_pages.sql")
	t.Cleanup(func() { runSQL(t, "testdata/record_pages_clear.sql") })
	return asPeople(t)
}

// asPeople signs every seeded account in, by the name before its @.
func asPeople(t *testing.T) recordPages {
	t.Helper()
	r := recordPages{T: t, tokens: map[string]string{}}
	rows, err := admin.Query(context.Background(), `SELECT split_part(email, '@', 1), id, active_role FROM "user" WHERE email LIKE '%@edify.org'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var who, id, role string
		if err := rows.Scan(&who, &id, &role); err != nil {
			t.Fatal(err)
		}
		r.tokens[who] = token(t, id, role, time.Hour)
	}
	return r
}

func (r recordPages) get(who, path string) (string, error) {
	path, raw, _ := strings.Cut(path, "?")
	query := map[string]string{}
	for _, pair := range strings.Split(raw, "&") {
		if k, v, ok := strings.Cut(pair, "="); ok {
			plain, err := url.QueryUnescape(v)
			if err != nil {
				return "", err
			}
			query[k] = plain
		}
	}
	answer, err := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL).GetPage(context.Background(),
		authed(&screensv1.GetPageRequest{Path: path, Query: query}, r.tokens[who]))
	if err != nil {
		return "", err
	}
	out, err := protojson.MarshalOptions{Multiline: false}.Marshal(answer.Msg)
	if err != nil {
		return "", err
	}
	var flat map[string]any
	if err := json.Unmarshal(out, &flat); err != nil {
		return "", err
	}
	// One spelling, whatever spaces protojson chose.
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(flat)
	return b.String(), nil
}

// shows opens a page and expects each of the texts on it, and none of those
// that start with "!".
func (r recordPages) shows(who, path string, texts ...string) {
	r.Helper()
	page, err := r.get(who, path)
	if err != nil {
		r.Errorf("%s as %s: %v", path, who, err)
		return
	}
	for _, text := range texts {
		if unwanted, no := strings.CutPrefix(text, "!"); no == strings.Contains(page, unwanted) {
			r.Errorf("%s as %s: %q not as expected in\n%s", path, who, text, shorten(page))
		}
	}
}

func (r recordPages) refuses(path string, whos ...string) {
	r.Helper()
	for _, who := range whos {
		if r.tokens[who] == "" {
			r.Fatalf("no account %s", who)
		}
		if page, err := r.get(who, path); err == nil {
			r.Errorf("%s opened for %s:\n%s", path, who, shorten(page))
		}
	}
}

// saves presses a drawer's button and returns what the drawer then said.
func (r recordPages) saves(who, path string, values map[string]string) *screensv1.SaveDrawerResponse {
	r.Helper()
	answer, err := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL).SaveDrawer(context.Background(),
		authed(&screensv1.SaveDrawerRequest{Path: path, Values: values}, r.tokens[who]))
	if err != nil {
		r.Fatalf("%s as %s: %v", path, who, err)
	}
	if !answer.Msg.GetSaved() {
		r.Fatalf("%s as %s was not saved: %s", path, who, answer.Msg)
	}
	return answer.Msg
}

func (r recordPages) one(sql string) (value string) {
	r.Helper()
	if err := admin.QueryRow(context.Background(), sql).Scan(&value); err != nil {
		r.Fatalf("%s: %v", sql, err)
	}
	return value
}

func TestTheActivityRecordPagesOpenAndCloseInGo(t *testing.T) {
	r := openRecords(t)
	for _, who := range []string{"cceo", "ia", "admin"} {
		r.shows(who, "/activities/rpstaff/evidence/detail", "PL Verified", "Classroom visit.jpg", "!Hidden file.pdf")
	}
	r.shows("cceo", "/activities/rpstaff/timeline", "Visit form uploaded", "Create activity", "!private.jpg")
	r.shows("ia", "/activities/rpstaff/timeline", "Returned by IA. Reason: The photo is blurred", "Linked to Salesforce ID: SV-000123", "Verified")
	r.shows("cceo", "/activities/rpstaff/closure", "PL Verified", "Verified against the evidence", "Closure Workspace", "Close & Lock Activity", "!Reopen Closed Activity")
	for _, page := range []string{"/closure", "/evidence/detail", "/timeline"} {
		r.refuses("/activities/rpstaff"+page, "partner", "cceo5")
		r.refuses("/activities/nosuchactivity"+page, "admin")
	}
	r.refuses("/completed-activities/rpstaff", "partner", "cceo5")

	if said := r.saves("cceo", "/activities/rpstaff/closure/close", nil); !strings.Contains(said.String(), "closed, locked") {
		t.Fatalf("the close: %s", said)
	}
	if status := r.one(`SELECT status FROM activity WHERE id = 'rpstaff'`); status != "closed" {
		t.Fatalf("the closed activity is %q", status)
	}
	r.shows("cceo", "/completed-activities/rpstaff", "SV-000123", "1 File")
	r.shows("cceo", "/activities/rpstaff/closure", "!Close & Lock Activity", "!Reopen Closed Activity")
	r.shows("cd", "/activities/rpstaff/closure", "Reopen Closed Activity")
	if said := r.saves("cd", "/activities/rpstaff/reopen", map[string]string{"category": "audit_correction", "reason": "Wrong date"}); !strings.Contains(said.String(), "reopened") {
		t.Fatalf("the reopening: %s", said)
	}
	if status := r.one(`SELECT status FROM activity WHERE id = 'rpstaff'`); status == "closed" {
		t.Fatal("the reopened activity is still closed")
	}
}

func TestTheFinanceRecordPagesOpenInGo(t *testing.T) {
	r := openRecords(t)
	r.shows("accountant", "/accounts", "Finance Command Center")
	r.refuses("/accounts", "cceo", "partner", "ia")
	r.shows("accountant", "/accounts/activities/rpstaff", "MM-7781", "NS-4471", "120,000", "110,000")
	r.shows("accountant", "/accounts/activity-evidence/rpstaff", "Classroom visit.jpg", "!Hidden file.pdf", "/accounts/activities/rpstaff")
	for _, page := range []string{"activities", "activity-evidence"} {
		r.refuses("/accounts/"+page+"/rpstaff", "cceo", "partner")
		r.refuses("/accounts/"+page+"/nosuchactivity", "accountant")
	}

	const submitted = "/country-budget/history/rpbudget"
	r.shows("cd", submitted, "May 2026", "School visit transport", "Officer 2", "!Officer 1", "9,000,000")
	r.shows("rvp", submitted, "Officer 2")
	r.refuses(submitted, "cceo", "partner")
	r.refuses("/country-budget/history/nosuchbudget", "cd")
	r.shows("cd", "/country-budget/history?fy=2026", submitted)
	r.shows("cd", "/country-budget/history?fy=2026&q=May", submitted)
	r.shows("cd", "/country-budget/history?fy=2026&q=zebra", "!"+submitted)
	r.shows("cd", "/country-budget/history?fy=2025", "!"+submitted)
}

func TestAPartnerInvoiceIsConfirmedReturnedAndPaidFromItsPage(t *testing.T) {
	r := openRecords(t)
	const page = "/partner-invoices/rpinv000001"
	r.shows("partner", page, "Grace Nabirye", "150,000", "!Confirm Invoice", "!Pay Invoice")
	r.shows("pl1", page, "Confirm Invoice", "Return Invoice", "!Pay Invoice")
	r.shows("accountant", page, "!Confirm Invoice", "!Pay Invoice")
	r.refuses(page, "partner-admin", "pl2", "cceo")
	r.refuses("/partner-invoices/nosuchinvoice", "accountant", "partner")

	r.saves("pl1", "/fund-approvals/invoices/rpinv000001/confirm", nil)
	r.shows("accountant", page, "Pay Invoice")
	r.shows("pl1", page, "!Confirm Invoice", "!Pay Invoice")
	r.saves("accountant", "/accounts/partner-invoices/rpinv000001/pay", map[string]string{"payment_method": "Bank Transfer", "payment_reference": "BT-1"})
	r.shows("accountant", page, "!Pay Invoice")
	if status := r.one(`SELECT status FROM partner_invoice WHERE id = 'rpinv000001'`); status != "paid" {
		t.Fatalf("the paid invoice is %q", status)
	}
	if paid := r.one(`SELECT string_agg(amount_paid || ' ' || payment_reference, ',') FROM partner_payment WHERE activity_id = 'rppart'`); paid != "150000 BT-1" {
		t.Fatalf("the payment on record: %s", paid)
	}

	r = openRecords(t)
	r.saves("pl1", "/fund-approvals/invoices/rpinv000001/return", map[string]string{"reason": "One visit is missing"})
	r.shows("partner", page, "One visit is missing")
	r.shows("pl1", page, "!Confirm Invoice")
}

// authenticatorCode is what an authenticator app shows for a secret now.
func authenticatorCode(t *testing.T, secret string) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	var message [8]byte
	binary.BigEndian.PutUint64(message[:], uint64(time.Now().Unix()/30)) // #nosec G115 -- a Unix time step is positive.
	mac := hmac.New(sha1.New, key)
	mac.Write(message[:])
	digest := mac.Sum(nil)
	at := digest[len(digest)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(digest[at:at+4])&0x7fffffff)%1_000_000)
}

// An invoice whose work was cancelled cannot be paid: the accountant voids it
// with a reason, once, and the partner is told (the owner's rule, 2026-12-26).
func TestAnInvoiceWhoseWorkWasCancelledIsVoidedByTheAccountant(t *testing.T) {
	r := openRecords(t)
	const page, pay, void = "/partner-invoices/rpinv000001", "/accounts/partner-invoices/rpinv000001/pay", "/accounts/partner-invoices/rpinv000001/void"
	why := map[string]string{"reason": "The school closed for the term"}
	r.saves("pl1", "/fund-approvals/invoices/rpinv000001/confirm", nil)
	r.shows("accountant", page, "Pay Invoice", "!Void Invoice")
	r.refused(r.press("accountant", void, "", why), "None of this invoice's work was cancelled")

	r.put(`UPDATE activity SET status = 'cancelled' WHERE id = 'rppart'`)
	r.shows("accountant", page, "!Pay Invoice", "Void Invoice", "Work cancelled")
	r.shows("accountant", "/accounts/partner-payments", "WORK CANCELLED", void)
	r.shows("accountant", "/todos", "Void Partner Invoice")
	r.shows("pl1", page, "!Void Invoice")
	r.shows("partner", page, "!Void Invoice")
	for _, who := range []string{"pl1", "partner", "cceo", "cd"} {
		r.declined(r.press(who, void, "", why))
	}
	r.refused(r.press("accountant", void, "", nil), "eason")
	r.is(`SELECT status FROM partner_invoice WHERE id = 'rpinv000001'`, "confirmed_by_pl")

	r.kept(r.fills("accountant", void, why), "voided")
	r.is(`SELECT status || ' ' || pl_note FROM partner_invoice WHERE id = 'rpinv000001'`, "voided The school closed for the term")
	r.is(`SELECT count(*)::text FROM partner_payment WHERE activity_id = 'rppart'`, "0")
	r.is(`SELECT count(*)::text FROM audit_log WHERE action = 'partner_invoice.void' AND subject_id = 'rpinv000001'`, "1")
	r.told("partner", "partner_invoice_voided", "rpinv000001", 1)
	r.shows("partner", page, "The school closed for the term", "Voided")
	r.shows("accountant", "/accounts/partner-payments", "!"+void)
	r.refused(r.press("accountant", void, "", why), "waiting to be paid")
}

func TestAnAuthenticatorAppIsSetUpAndRemovedInGo(t *testing.T) {
	const email = "cceo11@edify.org"
	userID := borrowAccount(t, email)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `UPDATE "user" SET mfa_secret = NULL WHERE id = $1`, userID)
	})
	cfg := config.Config{Env: config.Test, JWTSecret: signingSecret,
		Loans:  config.Loans{PublicBaseURL: publicBaseURL, DevMailboxDir: mailbox, MailFrom: "loans@edify.test", SMSProvider: "dev_file", SMSDevDir: smsbox},
		SignIn: config.SignIn{AppBaseURL: publicBaseURL, FieldEncryptionKey: strings.Repeat("5a", 32)}}
	srv := httptest.NewServer(server.New(cfg, gateway, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(srv.Close)
	bearer := token(t, userID, "CCEO", time.Hour)
	at := srv.URL + "/api/v1/settings/two-step/totp/"

	setup := doAuthJSON(t, at+"setup", bearer, map[string]any{})
	var key struct {
		Secret string `json:"secret"`
		URI    string `json:"otpauth_uri"`
	}
	if err := json.Unmarshal([]byte(setup.Body), &key); err != nil || setup.StatusCode != http.StatusOK || !strings.Contains(key.URI, "secret="+key.Secret) {
		t.Fatalf("the key: %d %s", setup.StatusCode, setup.Body)
	}
	if got := doAuthJSON(t, at+"confirm", bearer, map[string]any{"secret": key.Secret, "code": "12345"}); got.StatusCode != http.StatusBadRequest {
		t.Fatalf("a wrong code: %d %s", got.StatusCode, got.Body)
	}
	if got := doAuthJSON(t, at+"confirm", bearer, map[string]any{"secret": key.Secret, "code": authenticatorCode(t, key.Secret)}); got.StatusCode != http.StatusOK {
		t.Fatalf("the right code: %d %s", got.StatusCode, got.Body)
	}
	state := func() (enabled bool, channel, secret string) {
		if err := admin.QueryRow(context.Background(), `SELECT mfa_enabled, mfa_channel, COALESCE(mfa_secret, '') FROM "user" WHERE id = $1`, userID).
			Scan(&enabled, &channel, &secret); err != nil {
			t.Fatal(err)
		}
		return
	}
	if enabled, channel, secret := state(); !enabled || channel != "app" || !strings.HasPrefix(secret, "v1:") {
		t.Fatalf("after the setup: %v %q %.3q", enabled, channel, secret)
	}
	if got := doAuthJSON(t, at+"remove", bearer, map[string]any{}); got.StatusCode != http.StatusOK {
		t.Fatalf("the removal: %d %s", got.StatusCode, got.Body)
	}
	if _, channel, secret := state(); channel == "app" || secret != "" {
		t.Fatalf("after the removal: %q %.3q", channel, secret)
	}
	if success, _ := lastAudit(t, "auth.mfa_totp_removed", userID, ""); !success {
		t.Fatal("the removal was not audited")
	}
}
