// Package deliveryhealth is Notification delivery health
// (/system-health/notifications, notification_health_views): for
// administrators, whether each way a notification reaches people is set up,
// what became of the last week's copies, and a test notification to oneself
// through all of them. It says whether a credential is set, never what it is.
package deliveryhealth

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// Path is the page.
const Path = "/system-health/notifications"

const (
	testPath     = Path + "/test"
	week         = 7 * 24 * time.Hour
	stamp        = "2 Jan 15:04"
	problemsPage = "problems_page"
	notSet       = "Not set"
)

// statuses are DeliveryStatus, in its order.
var statuses = desk.Choices{
	{"queued", "Queued"}, {"sending", "Sending"}, {"retry_scheduled", "Retry scheduled"}, {"accepted", "Accepted by provider"},
	{"delivered", "Delivered"}, {"bounced", "Bounced"}, {"complained", "Marked as spam"}, {"failed", "Failed"},
	{"suppressed", "Turned off by recipient"}, {"skipped", "Not sent"}, {"not_configured", "Email not set up"},
}

// troubled are the statuses the page lists one by one.
var troubled = []string{"failed", "bounced", "complained", "retry_scheduled", "not_configured"}

// Channels is what this deployment is set up with.
type Channels struct {
	// Email: the provider can send; its sender; whether its key and its
	// signed delivery events are set.
	Email, EmailKey, EmailEvents bool
	EmailFrom                    string
	// Browsers and Phones: the services that carry the phone copies.
	Browsers, Phones bool
}

// Service shows the page and sends the test.
type Service struct {
	db       schooldirectory.Querier
	now      func() time.Time
	zone     *time.Location
	channels Channels
}

// NewService is the page over db.
func NewService(db schooldirectory.Querier, now func() time.Time, zone *time.Location, channels Channels) *Service {
	return &Service{db: db, now: now, zone: zone, channels: channels}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// Build answers the page; every other path is not its own.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if strings.TrimSuffix(path, "/") != Path {
		return nil, false, nil
	}
	if !pageaccess.CanOpen(p.ActiveRole, false, Path) {
		return nil, true, pagegate.ErrNotAvailable
	}
	page, err := s.page(ctx, query)
	return page, true, err
}

func (s *Service) page(ctx context.Context, query url.Values) (*screensv1.GetPageResponse, error) {
	since := s.now().Add(-week)
	var inApp, appDevices, devices, people, failing, gone, pending, dead int
	var last *time.Time
	if err := s.db.QueryRow(ctx, `
SELECT (SELECT count(*) FROM notification WHERE created_at >= $1),
  count(*) FILTER (WHERE revoked_at IS NULL AND kind <> 'web'), count(*) FILTER (WHERE revoked_at IS NULL),
  count(DISTINCT user_id) FILTER (WHERE revoked_at IS NULL), count(*) FILTER (WHERE revoked_at IS NULL AND failure_count > 0),
  count(*) FILTER (WHERE revoked_at >= $1 AND revoked_reason = 'gone'), max(last_success_at) FILTER (WHERE revoked_at IS NULL),
  (SELECT count(*) FROM outbox_event WHERE event_type IN ('notification.email', 'notification.push') AND status IN ('pending', 'processing')),
  (SELECT count(*) FROM outbox_event WHERE event_type IN ('notification.email', 'notification.push') AND status = 'dead')
FROM notification_push_subscription`, since).Scan(&inApp, &appDevices, &devices, &people, &failing, &gone, &last, &pending, &dead); err != nil {
		return nil, fmt.Errorf("deliveryhealth: reading the channels: %w", err)
	}
	copies, err := s.copies(ctx, since, pending, dead)
	if err != nil {
		return nil, err
	}
	problems, err := s.problems(ctx, query)
	if err != nil {
		return nil, err
	}
	return pagedraw.Page(Path, &screensv1.PageHeader{BackLabel: "System Health", BackHref: "/system-health", Title: "Delivery health",
		Description: "How notifications reach people: in the app, on their devices and by email. The last 7 days.",
		Actions:     []*screensv1.PageAction{desk.Button("Send me a test notification", testPath, true)}},
		pagedraw.Card("In the app", "", pagedraw.Text("On for everyone. Always the full record.", "good"),
			pagedraw.Text(plural(inApp, "notification", "notifications")+" this week.", "")),
		s.phones(appDevices, devices, people, failing, gone, last), s.email(), copies, problems), nil
}

func (s *Service) phones(app, devices, people, failing, gone int, last *time.Time) *screensv1.PageBlock {
	const title = "Phone and desktop"
	if !s.channels.Browsers && !s.channels.Phones {
		return pagedraw.Card(title, "", pagedraw.Text("Not set up. Set WEBPUSH_VAPID_PUBLIC_KEY and WEBPUSH_VAPID_PRIVATE_KEY for browsers, and "+
			"FCM_SERVICE_ACCOUNT_JSON for the Edify app.", "caution"))
	}
	delivered := "Never"
	if last != nil {
		delivered = last.In(s.zone).Format(stamp)
	}
	browsers, phones := "Set up", "Set up, "+plural(app, "phone", "phones")
	if !s.channels.Browsers {
		browsers = "Not set up (WEBPUSH_VAPID_PUBLIC_KEY, WEBPUSH_VAPID_PRIVATE_KEY)"
	}
	if !s.channels.Phones {
		phones = "Not set up (FCM_SERVICE_ACCOUNT_JSON)"
	}
	return pagedraw.Card(title, "", pagedraw.Text("Set up. "+plural(devices, "device", "devices")+" for "+plural(people, "person", "people")+".", "good"),
		pagedraw.Facts("Failing", strconv.Itoa(failing), "Removed this week (permission withdrawn or app removed)", strconv.Itoa(gone),
			"Last delivered", delivered, "Browsers", browsers, "Edify app", phones))
}

func (s *Service) email() *screensv1.PageBlock {
	state := pagedraw.Text("Set up with Resend.", "good")
	if !s.channels.Email {
		state = pagedraw.Text("Not set up. Emails are recorded as “Email not set up” and nothing is sent.", "caution")
	}
	from, key, events := s.channels.EmailFrom, notSet, "Not set. Sent emails stop at “Accepted by provider”."
	if from == "" {
		from = notSet
	}
	if s.channels.EmailKey {
		key = "Set"
	}
	if s.channels.EmailEvents {
		events = "Signed events accepted"
	}
	return pagedraw.Card("Email", "", state, pagedraw.Facts("Sender", from, "API key", key, "Delivery events", events))
}

func (s *Service) copies(ctx context.Context, since time.Time, pending, dead int) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT status, count(*) FROM notification_delivery WHERE channel = 'email' AND created_at >= $1 GROUP BY status`, since)
	if err != nil {
		return nil, fmt.Errorf("deliveryhealth: counting the email copies: %w", err)
	}
	counted, status, n := map[string]int{}, "", 0
	if _, err := pgx.ForEachRow(rows, []any{&status, &n}, func() error { counted[status] = n; return nil }); err != nil {
		return nil, fmt.Errorf("deliveryhealth: counting the email copies: %w", err)
	}
	t := pagedraw.Table("Email copies this week", "", "Status", "Emails")
	t.Columns[1].Numeric = true
	for _, x := range statuses {
		t.Rows = append(t.Rows, pagedraw.Row(x[1], strconv.Itoa(counted[x[0]])))
	}
	t.Footnote = fmt.Sprintf("Queue: %d waiting to be sent · %d given up after every retry.", pending, dead)
	return pagedraw.Block(t), nil
}

// problems are the email copies in trouble, newest first, a page at a time.
func (s *Service) problems(ctx context.Context, query url.Values) (*screensv1.PageBlock, error) {
	const from = `FROM notification_delivery d WHERE d.channel = 'email' AND d.status = ANY($1)`
	total := 0
	if err := s.db.QueryRow(ctx, `SELECT count(*) `+from, troubled).Scan(&total); err != nil {
		return nil, fmt.Errorf("deliveryhealth: counting the email problems: %w", err)
	}
	shown := tablepager.Paginate(total, pagedraw.Rows, query, problemsPage)
	rows, err := s.db.Query(ctx, `SELECT d.updated_at, COALESCE((SELECT name FROM "user" u WHERE u.id = d.recipient_id), ''), d.status, d.attempts, d.last_error `+from+
		` ORDER BY d.updated_at DESC, d.id DESC LIMIT $2 OFFSET $3`, troubled, shown.End-shown.Start, shown.Start)
	if err != nil {
		return nil, fmt.Errorf("deliveryhealth: reading the email problems: %w", err)
	}
	t := pagedraw.Table("Recent email problems", "None.", "When", "Recipient", "Status", "Tries", "Reason")
	t.Rows, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (*screensv1.PageRow, error) {
		var at time.Time
		var name, status, reason string
		var tries int
		if err := r.Scan(&at, &name, &status, &tries, &reason); err != nil {
			return nil, err
		}
		if name == "" {
			name = "Unknown"
		}
		if reason == "" {
			reason = "—"
		}
		return pagedraw.Row(at.In(s.zone).Format(stamp), name, statuses.Label(status), strconv.Itoa(tries), reason), nil
	})
	if err != nil {
		return nil, fmt.Errorf("deliveryhealth: reading the email problems: %w", err)
	}
	t.Pager = shown.Pager
	return pagedraw.Block(t), nil
}

// Routes are the page's test.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{{Path: testPath, Gate: Path, Save: s.test,
		Drawer: desk.Confirm("Send me a test notification", "", "You receive one notification in the app, on your devices and by email, wherever each is set up.",
			"Send me a test notification")}}
}

// test is send_test_notification_view: a new notice each time, so each is sent.
func (s *Service) test(c *desk.Call) (desk.Answer, error) {
	_, _, err := c.Tell(activities.PersonNotice{Recipient: c.Person.UserID, ContextType: "system", ContextID: cuid.New(), Event: "notification_delivery_test",
		Sender: c.Person.UserID, Fields: map[string]any{
			"recipient_role": c.Person.ActiveRole, "title": "Test notification",
			"body":     "You sent this from Notification delivery health to check that the bell, your devices and your email all receive it.",
			"category": "system", "target_route": Path, "action_label": "Open delivery health", "priority": "normal", "status": "unread"}})
	words := "A test notification is on its way to your bell"
	if s.channels.Browsers || s.channels.Phones {
		words += ", your devices"
	}
	if s.channels.Email {
		words += " and your inbox"
	}
	return desk.Answer{Message: words + ". Its email copy appears in the table below.", Redirect: Path}, err
}
