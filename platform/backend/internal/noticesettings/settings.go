package noticesettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// Querier reads the settings, from the pool or inside a caller's save.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Settings is what one person chose, or the defaults.
type Settings struct {
	// PushOn and EmailOn are the whole channel (notification_preference,
	// which the existing application reads too).
	PushOn, EmailOn bool
	Sound           bool
	Vibration       bool
	Previews        bool
	DailySummary    bool
	QuietOn         bool
	// QuietFrom and QuietTo are minutes after midnight in Zone.
	QuietFrom, QuietTo int
	Zone               string

	choices map[string]map[Channel]bool
	// muted are the kinds whose email was muted by category before this
	// table; they count until the person saves it.
	muted map[string]bool
}

// Defaults are the settings of a person who has chosen nothing.
func Defaults() Settings {
	return Settings{PushOn: true, EmailOn: true, Sound: true, Vibration: true, DailySummary: true,
		QuietFrom: 21 * 60, QuietTo: 6 * 60, Zone: homecountry.ZoneName,
		choices: map[string]map[Channel]bool{}, muted: map[string]bool{}}
}

// Wants is whether the kind reaches the channel for this person.
func (s Settings) Wants(kind string, c Channel) bool {
	if on, ok := s.choices[kind][c]; ok {
		return on
	}
	if c == Email && s.muted[kind] {
		return false
	}
	return kindByKey[kind].Default(c)
}

// Choose sets one tick of the table.
func (s *Settings) Choose(kind string, c Channel, on bool) {
	if s.choices[kind] == nil {
		s.choices[kind] = map[Channel]bool{}
	}
	s.choices[kind][c] = on
}

// QuietUntil is when the person's quiet hours end, if now is inside them.
func (s Settings) QuietUntil(now time.Time) (time.Time, bool) {
	if !s.QuietOn || s.QuietFrom == s.QuietTo {
		return time.Time{}, false
	}
	zone, err := time.LoadLocation(s.Zone)
	if err != nil {
		if zone, err = time.LoadLocation(homecountry.ZoneName); err != nil {
			zone = time.FixedZone("EAT", 3*3600)
		}
	}
	local := now.In(zone)
	minute := local.Hour()*60 + local.Minute()
	end := func(days int) time.Time {
		return time.Date(local.Year(), local.Month(), local.Day()+days, s.QuietTo/60, s.QuietTo%60, 0, 0, zone)
	}
	switch {
	case s.QuietFrom < s.QuietTo:
		if minute >= s.QuietFrom && minute < s.QuietTo {
			return end(0), true
		}
	case minute >= s.QuietFrom:
		return end(1), true
	case minute < s.QuietTo:
		return end(0), true
	}
	return time.Time{}, false
}

// Load reads one person's settings.
func Load(ctx context.Context, q Querier, userID string) (Settings, error) {
	s := Defaults()
	var muted []byte
	err := q.QueryRow(ctx, `SELECT email_enabled, push_enabled, email_muted_categories
  FROM notification_preference WHERE user_id = $1 ORDER BY id LIMIT 1`, userID).Scan(&s.EmailOn, &s.PushOn, &muted)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, fmt.Errorf("noticesettings: reading the delivery preference: %w", err)
	}
	var categories []string
	if len(muted) > 0 {
		if err := json.Unmarshal(muted, &categories); err != nil {
			return s, fmt.Errorf("noticesettings: the muted categories are not a list of words: %w", err)
		}
	}
	for _, c := range categories {
		s.muted[KindOf(c, "")] = true
	}
	err = q.QueryRow(ctx, `SELECT sound, vibration, previews, daily_summary, quiet_on, quiet_from, quiet_to, zone
  FROM notice_settings.person WHERE user_id = $1`, userID).
		Scan(&s.Sound, &s.Vibration, &s.Previews, &s.DailySummary, &s.QuietOn, &s.QuietFrom, &s.QuietTo, &s.Zone)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, fmt.Errorf("noticesettings: reading the settings: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT kind, channel, is_on FROM notice_settings.choice WHERE user_id = $1`, userID)
	if err != nil {
		return s, fmt.Errorf("noticesettings: reading the choices: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, channel string
		var on bool
		if err := rows.Scan(&kind, &channel, &on); err != nil {
			return s, fmt.Errorf("noticesettings: reading a choice: %w", err)
		}
		s.Choose(kind, Channel(channel), on)
	}
	return s, rows.Err()
}

// ErrInvalid is a setting that cannot be kept; its words are for the person.
var ErrInvalid = errors.New("those settings can't be saved")

// Check refuses settings no form sends.
func (s Settings) Check() error {
	day := 24 * 60
	if s.QuietFrom < 0 || s.QuietFrom >= day || s.QuietTo < 0 || s.QuietTo >= day {
		return fmt.Errorf("%w: choose a start and an end for quiet hours", ErrInvalid)
	}
	if s.QuietOn && s.QuietFrom == s.QuietTo {
		return fmt.Errorf("%w: quiet hours need a different start and end", ErrInvalid)
	}
	if _, err := time.LoadLocation(s.Zone); err != nil || s.Zone == "" || len(s.Zone) > 64 {
		return fmt.Errorf("%w: that time zone isn't known", ErrInvalid)
	}
	return nil
}

// Save keeps a person's settings, every tick of the table as it stands, so
// an older mute no longer decides anything.
func Save(ctx context.Context, tx pgx.Tx, userID string, s Settings, now time.Time) error {
	if err := s.Check(); err != nil {
		return err
	}
	var saved bool
	if err := tx.QueryRow(ctx, `SELECT gateway_notifications.update_preferences($1, $2, $3, '[]'::jsonb, $4)`,
		userID, s.EmailOn, s.PushOn, now).Scan(&saved); err != nil {
		return fmt.Errorf("noticesettings: saving the delivery preference: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO notice_settings.person
  (user_id, sound, vibration, previews, daily_summary, quiet_on, quiet_from, quiet_to, zone, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (user_id) DO UPDATE SET sound = EXCLUDED.sound, vibration = EXCLUDED.vibration, previews = EXCLUDED.previews,
  daily_summary = EXCLUDED.daily_summary, quiet_on = EXCLUDED.quiet_on, quiet_from = EXCLUDED.quiet_from,
  quiet_to = EXCLUDED.quiet_to, zone = EXCLUDED.zone, updated_at = EXCLUDED.updated_at`,
		userID, s.Sound, s.Vibration, s.Previews, s.DailySummary, s.QuietOn, s.QuietFrom, s.QuietTo, s.Zone, now); err != nil {
		return fmt.Errorf("noticesettings: saving the settings: %w", err)
	}
	for _, k := range Kinds {
		for _, c := range Channels {
			if _, err := tx.Exec(ctx, `INSERT INTO notice_settings.choice (user_id, kind, channel, is_on, updated_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (user_id, kind, channel) DO UPDATE SET is_on = EXCLUDED.is_on, updated_at = EXCLUDED.updated_at`,
				userID, k.Key, string(c), s.Wants(k.Key, c), now); err != nil {
				return fmt.Errorf("noticesettings: saving a choice: %w", err)
			}
		}
	}
	return nil
}

// TurnPushOn undoes a delivery preference that had phone and desktop
// notifications off altogether; the rest of it stays as it was.
func TurnPushOn(ctx context.Context, tx pgx.Tx, userID string, now time.Time) error {
	var saved bool
	err := tx.QueryRow(ctx, `SELECT gateway_notifications.update_preferences(user_id, email_enabled, true, email_muted_categories, $2)
  FROM notification_preference WHERE user_id = $1 AND NOT push_enabled ORDER BY id LIMIT 1`, userID, now).Scan(&saved)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("noticesettings: turning phone notifications on: %w", err)
	}
	return nil
}

// daily are the notices that are the day's summary: one switch turns them
// all off.
var daily = map[string]bool{"daily_plan_today": true, "pl_team_daily_monitor": true, "daily_digest": true}

// IsDaily is whether an event is a daily summary.
func IsDaily(event string) bool { return daily[event] }

// EmailsNotice is whether a notice's kind is one its recipient has by
// email. An urgent one always is; turning email off altogether, or muting
// a category, is decided where the copy is queued.
func EmailsNotice(ctx context.Context, q Querier, notificationID string) (bool, error) {
	var recipient, category, event, priority string
	err := q.QueryRow(ctx, `SELECT recipient_id, COALESCE(category, ''), COALESCE(source_event_type, ''), COALESCE(priority, '')
  FROM notification WHERE id = $1`, notificationID).Scan(&recipient, &category, &event, &priority)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("noticesettings: reading the notice: %w", err)
	}
	if priority == "urgent" {
		return true, nil
	}
	s, err := Load(ctx, q, recipient)
	if err != nil {
		return false, err
	}
	if IsDaily(event) && !s.DailySummary {
		return false, nil
	}
	kind := KindOf(category, event)
	if on, ok := s.choices[kind][Email]; ok {
		return on, nil
	}
	return kindByKey[kind].Default(Email), nil
}
