// Package pushdevices is a person's own side of phone and computer
// notifications (docs/migration/202-phone-notifications.md): the devices they
// turned on, their settings, a test, and what a tap on one opens. Each call
// is about the signed-in person only.
package pushdevices

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/noticesettings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pushdelivery"
)

// centre is where a tap ends when there is nowhere else to go.
const centre = "/notifications"

// Service answers for one deployment's push keys.
type Service struct {
	DB      *pgxpool.Pool
	Senders pushdelivery.Senders
	Notices *notificationcenter.Writer
	Now     func() time.Time
}

// Device is one phone or computer the person turned on.
type Device struct {
	ID       string     `json:"id"`
	Label    string     `json:"label"`
	Kind     string     `json:"kind"`
	Added    time.Time  `json:"added"`
	LastTold *time.Time `json:"lastTold"`
	Trouble  string     `json:"trouble"`
}

// Config is what a device needs before it signs up.
type Config struct {
	Enabled bool            `json:"enabled"`
	Key     string          `json:"key"`
	Apps    map[string]bool `json:"apps"`
	Devices int             `json:"devices"`
	// Unread are the live unread notices a device may still be showing.
	Unread []string `json:"unread"`
	Count  int      `json:"count"`
	Sound  bool     `json:"sound"`
}

// Config answers a device.
func (s *Service) Config(ctx context.Context, userID string) (Config, error) {
	c := Config{Key: s.Senders.PublicKey(), Unread: []string{},
		Apps: map[string]bool{"android": s.Senders.AppReady("android"), "ios": s.Senders.AppReady("ios")}}
	c.Enabled = c.Key != ""
	if err := s.DB.QueryRow(ctx, `SELECT
  (SELECT count(*)::int FROM notification_push_subscription WHERE user_id = $1 AND revoked_at IS NULL),
  (SELECT count(*)::int FROM notification WHERE recipient_id = $1 AND status = 'unread' AND resolved_at IS NULL),
  COALESCE((SELECT sound FROM notice_settings.person WHERE user_id = $1), true)`, userID).
		Scan(&c.Devices, &c.Count, &c.Sound); err != nil {
		return c, fmt.Errorf("pushdevices: counting: %w", err)
	}
	rows, err := s.DB.Query(ctx, `SELECT id FROM notification
 WHERE recipient_id = $1 AND status = 'unread' AND resolved_at IS NULL ORDER BY created_at DESC LIMIT 100`, userID)
	if err != nil {
		return c, fmt.Errorf("pushdevices: reading the unread notices: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return c, fmt.Errorf("pushdevices: reading an unread notice: %w", err)
	}
	c.Unread = append(c.Unread, ids...)
	return c, nil
}

// Devices are the person's own live devices, the newest first.
func (s *Service) Devices(ctx context.Context, userID string) ([]Device, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, COALESCE(NULLIF(device_label, ''), 'Device'), kind, created_at, last_success_at,
  CASE WHEN failure_count > 0 THEN last_error ELSE '' END
FROM notification_push_subscription WHERE user_id = $1 AND revoked_at IS NULL ORDER BY created_at DESC, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("pushdevices: reading the devices: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Device, error) {
		var d Device
		err := row.Scan(&d.ID, &d.Label, &d.Kind, &d.Added, &d.LastTold, &d.Trouble)
		return d, err
	})
}

// browserLabel is device_label: "Android · Chrome" from a user agent.
func browserLabel(userAgent string) string {
	first := func(otherwise string, names ...[2]string) string {
		for _, n := range names {
			if strings.Contains(userAgent, n[0]) {
				return n[1]
			}
		}
		return otherwise
	}
	system := first("Device", [2]string{"iPhone", "iPhone"}, [2]string{"iPad", "iPad"}, [2]string{"Android", "Android"},
		[2]string{"Windows", "Windows"}, [2]string{"Mac OS X", "Mac"}, [2]string{"Linux", "Linux"})
	browser := first("Browser", [2]string{"Edg/", "Edge"}, [2]string{"SamsungBrowser", "Samsung Internet"},
		[2]string{"Firefox", "Firefox"}, [2]string{"CriOS", "Chrome"}, [2]string{"Chrome", "Chrome"}, [2]string{"Safari", "Safari"})
	return system + " · " + browser
}

// device is one to turn on.
type device struct{ kind, endpoint, p256dh, auth, userAgent, label string }

// turnOn records the device as the person's. asked is that the person just
// pressed the button, rather than the device keeping its address current:
// then a delivery preference that was off is turned on again, since the
// device would otherwise say On and never be told anything, and a device new
// to them is told so: the first message proves the whole path.
func (s *Service) turnOn(ctx context.Context, userID string, d device, asked bool) (string, error) {
	now := s.Now().UTC()
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return "", fmt.Errorf("pushdevices: opening the save: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	var fresh bool
	err = tx.QueryRow(ctx, `SELECT out_id, out_new FROM gateway_push_devices.turn_on($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		cuid.New(), userID, d.kind, d.endpoint, d.p256dh, d.auth, cut(d.userAgent, 255), d.label, now).Scan(&id, &fresh)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", pushdelivery.ErrNotADevice
	}
	if err != nil {
		return "", fmt.Errorf("pushdevices: turning the device on: %w", err)
	}
	if asked {
		if err := noticesettings.TurnPushOn(ctx, tx, userID, now); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("pushdevices: keeping the device: %w", err)
	}
	if fresh && asked {
		_, err := s.Notices.Deliver(ctx, notificationcenter.Delivery{RecipientID: userID, Title: "Phone notifications are on",
			Body:     "This device (" + d.label + ") will now be told about work that needs you, even when Edify is closed.",
			Category: "system", ContextType: "system", ContextID: "push-" + id, TargetRoute: "/settings/notifications",
			ActionLabel: "Notification settings", Priority: "normal", SourceEventType: "push_enabled", SourceEventID: cuid.New()})
		if err != nil {
			return id, err
		}
	}
	return id, nil
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func (s *Service) turnOff(ctx context.Context, sql string, args ...any) (int, error) {
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return 0, fmt.Errorf("pushdevices: opening the save: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var changed int
	if err := tx.QueryRow(ctx, sql, args...).Scan(&changed); err != nil {
		return 0, fmt.Errorf("pushdevices: turning the device off: %w", err)
	}
	return changed, tx.Commit(ctx)
}

// Try sends the person a test notification on each device they turned on,
// and says how many it was queued for. It goes whatever kinds they chose and
// in quiet hours, since it asks whether the device works; with phone and
// desktop notifications off altogether nothing is sent, and it says so.
func (s *Service) Try(ctx context.Context, userID string) (int, error) {
	devices, err := s.reachable(ctx, userID)
	if err != nil || devices == 0 {
		return 0, err
	}
	settings, err := noticesettings.Load(ctx, s.DB, userID)
	if err != nil {
		return 0, err
	}
	if !settings.PushOn {
		return 0, allOff
	}
	_, err = s.Notices.Deliver(ctx, notificationcenter.Delivery{RecipientID: userID, Title: "Test notification",
		Body: "Notifications from Edify reach this device.", Category: "system", ContextType: "system", ContextID: "push-test",
		TargetRoute: "/settings/notifications", ActionLabel: "Notification settings", Priority: "high",
		SourceEventType: noticesettings.TestEvent, SourceEventID: cuid.New()})
	return devices, err
}

func (s *Service) reachable(ctx context.Context, userID string) (int, error) {
	rows, err := s.DB.Query(ctx, `SELECT kind, endpoint FROM notification_push_subscription WHERE user_id = $1 AND revoked_at IS NULL`, userID)
	if err != nil {
		return 0, fmt.Errorf("pushdevices: reading the devices: %w", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var kind, endpoint string
		if err := rows.Scan(&kind, &endpoint); err != nil {
			return 0, err
		}
		if s.Senders.Ready(kind, endpoint) {
			n++
		}
	}
	return n, rows.Err()
}

// records are push._RECORDS: what a notice can be about, and how to tell
// that it is certainly gone. A kind not listed is taken to exist.
var records = map[string]string{
	"activity":           `SELECT EXISTS (SELECT 1 FROM activity WHERE id = $1 AND deleted_at IS NULL)`,
	"school":             `SELECT EXISTS (SELECT 1 FROM school WHERE (id = $1 OR school_id = $1) AND deleted_at IS NULL)`,
	"cluster":            `SELECT EXISTS (SELECT 1 FROM cluster WHERE id = $1)`,
	"partnerassignment":  `SELECT EXISTS (SELECT 1 FROM partner_assignment WHERE id = $1)`,
	"partner_assignment": `SELECT EXISTS (SELECT 1 FROM partner_assignment WHERE id = $1)`,
}

// Opened is where a tap goes.
type Opened struct {
	URL string `json:"url"`
	// Gone is that the record is no longer there.
	Gone bool `json:"gone"`
}

// Open is push.open_destination: the person's own notice is marked read, and
// the tap goes straight to its record. Nothing is approved or changed by it.
// A record that is gone, or one the person's role cannot open, ends at the
// notification centre. together is a tap on one notification that stood for
// several: they share a page, or the centre lists them.
func (s *Service) Open(ctx context.Context, p auth.Principal, id string, together bool) (Opened, error) {
	var route, kind, about, event string
	var told time.Time
	err := s.DB.QueryRow(ctx, `SELECT COALESCE(target_route, ''), COALESCE(context_type, ''), COALESCE(context_id, ''),
  COALESCE(source_event_type, ''), created_at FROM notification WHERE id = $1 AND recipient_id = $2`, id, p.UserID).
		Scan(&route, &kind, &about, &event, &told)
	if errors.Is(err, pgx.ErrNoRows) {
		return Opened{URL: centre}, nil // not theirs, or never was: say no more
	}
	if err != nil {
		return Opened{}, fmt.Errorf("pushdevices: reading the notice: %w", err)
	}
	if together {
		var routes int
		if err := s.DB.QueryRow(ctx, `SELECT count(DISTINCT COALESCE(target_route, ''))::int FROM notification
 WHERE recipient_id = $1 AND source_event_type = $2 AND status = 'unread' AND created_at BETWEEN $3::timestamptz - interval '1 day' AND $3`,
			p.UserID, event, told).Scan(&routes); err != nil {
			return Opened{}, fmt.Errorf("pushdevices: reading the notices told together: %w", err)
		}
		if routes > 1 || !ownRoute(route) {
			return Opened{URL: centre + "?status=unread"}, nil
		}
	}
	if _, err := s.Notices.MarkRead(ctx, id, p.UserID); err != nil {
		return Opened{}, err
	}
	gone := !ownRoute(route)
	if exists, listed := records[strings.ToLower(kind)]; !gone && listed && about != "" {
		var there bool
		if err := s.DB.QueryRow(ctx, exists, about).Scan(&there); err != nil {
			return Opened{}, fmt.Errorf("pushdevices: reading whether the record is there: %w", err)
		}
		gone = !there
	}
	if gone {
		return Opened{URL: centre + "?gone=1", Gone: true}, nil
	}
	member := false
	if p.ActiveRole == "PartnerAdmin" || p.ActiveRole == "PartnerFieldOfficer" {
		if member, err = partnerassigned.IsTeamMember(ctx, s.DB, p); err != nil {
			return Opened{}, fmt.Errorf("pushdevices: reading whether the reader is a team member: %w", err)
		}
	}
	if !pageaccess.CanOpen(p.ActiveRole, member, route) {
		return Opened{URL: centre + "?role=1"}, nil
	}
	return Opened{URL: route}, nil
}

// ownRoute is whether a route is a page of this application.
func ownRoute(route string) bool {
	if !strings.HasPrefix(route, "/") || strings.HasPrefix(route, "//") || strings.ContainsAny(route, "\\\r\n\t") {
		return false
	}
	u, err := url.Parse(route)
	return err == nil && u.Host == "" && u.Scheme == ""
}
