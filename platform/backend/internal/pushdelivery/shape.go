package pushdelivery

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/noticesettings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/outbox"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/peopledirectory"
)

const (
	// togetherWithin is how close notices of one event are raised to be one
	// burst, and togetherFrom how many make one notification of them.
	togetherWithin = 2 * time.Minute
	togetherFrom   = 4
	// togetherSettles is how long the newest waits for the rest of its burst.
	togetherSettles = 10 * time.Second
	// late is how long after a notice was raised it counts as held back.
	late = 5 * time.Minute
)

// shape is what a copy becomes once the recipient's settings are applied:
// what to send, or the status and sentence of one that is not sent.
type shape struct {
	status, why string
	payload     orderedObject
}

func held(status, why string) (shape, error) { return shape{status: status, why: why}, nil }

// shapeOf applies the recipient's settings to one copy, when it is about to
// be sent, so a setting changed since the notice was raised counts. An
// *outbox.Later is a copy that waits: for the end of quiet hours, or for the
// rest of a burst.
func shapeOf(ctx context.Context, pool *pgxpool.Pool, n pushNotice, s subscription, now time.Time) (shape, error) {
	settings, err := noticesettings.Load(ctx, pool, n.recipient)
	if err != nil {
		return shape{}, err
	}
	kind := noticesettings.KindOf(n.category, n.event)
	urgent, trying := n.priority == "urgent", n.event == noticesettings.TestEvent
	if !urgent && !trying {
		switch {
		case !settings.PushOn:
			return held(statusSupressed, "Turned off by the recipient.")
		case n.priority == "low":
			return held(statusSkipped, "Low priority: it waits for the daily summary.")
		case n.priority == "info" || n.priority == "informational":
			return held(statusSkipped, "For information: it stays in the notification centre.")
		case noticesettings.IsDaily(n.event) && !settings.DailySummary:
			return held(statusSupressed, "The recipient turned the daily summary off.")
		case n.event != "push_enabled" && !settings.Wants(kind, s.channel()):
			return held(statusSupressed, "The recipient turned this kind off on this kind of device.")
		}
		if until, quiet := settings.QuietUntil(now); quiet {
			return shape{}, &outbox.Later{Until: until}
		}
	}

	role := ""
	if n.senderRole != "" {
		role = peopledirectory.RoleLabel(n.senderRole)
	}
	words := noticesettings.Notice{Title: n.title, Body: n.body, Category: n.category, Event: n.event, Priority: n.priority,
		Sender: n.sender, SenderRole: role}
	title, body := noticesettings.Shown(words, settings.Previews)
	url := openURL(n.id)
	if !urgent && !trying && n.event != "" && kind != noticesettings.Messages {
		count, newest, err := burst(ctx, pool, n, settings.QuietOn && now.Sub(n.told) > late, now)
		if err != nil {
			return shape{}, err
		}
		if count >= togetherFrom {
			if newest != n.id {
				return held(statusSkipped, "Told together with the others raised with it.")
			}
			if now.Sub(n.told) < togetherSettles {
				return shape{}, &outbox.Later{Until: n.told.Add(togetherSettles)}
			}
			title, body = noticesettings.Together(words, count)
			url += "?together=1"
		}
	}

	var unread int
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM notification
 WHERE recipient_id = $1 AND status = 'unread' AND resolved_at IS NULL`, n.recipient).Scan(&unread); err != nil {
		return shape{}, fmt.Errorf("pushdelivery: counting the unread notices: %w", err)
	}
	shown := n.notice
	shown.title, shown.body = title, body
	payload := payloadFor(shown)
	for i := range payload {
		switch {
		case payload[i].name == "url":
			payload[i].value = url
		case payload[i].name == "body" && strings.Contains(body, "\n"):
			payload[i].value = body // who, then what, on lines of their own
		}
	}
	payload = append(payload, jwtField{"unread", unread})
	if !settings.Sound {
		payload = append(payload, jwtField{"sound", false})
	}
	if !settings.Vibration {
		payload = append(payload, jwtField{"vibrate", false})
	}
	return shape{payload: payload}, nil
}

// burst is how many live notices of one event were raised for the person
// with this one, and the newest of them. After quiet hours it counts
// everything of the last day still unread.
func burst(ctx context.Context, pool *pgxpool.Pool, n pushNotice, heldBack bool, now time.Time) (int, string, error) {
	from, to := n.told.Add(-togetherWithin), n.told.Add(togetherWithin)
	if heldBack {
		from, to = now.Add(-freshFor), now
	}
	var count int
	var newest *string
	err := pool.QueryRow(ctx, `SELECT count(*)::int, (array_agg(id ORDER BY COALESCE(last_reminded_at, created_at) DESC, id DESC))[1]
  FROM notification
 WHERE recipient_id = $1 AND source_event_type = $2 AND status = 'unread' AND resolved_at IS NULL
   AND COALESCE(last_reminded_at, created_at) BETWEEN $3 AND $4`, n.recipient, n.event, from, to).Scan(&count, &newest)
	if err != nil {
		return 0, "", fmt.Errorf("pushdelivery: reading the notices raised together: %w", err)
	}
	if newest == nil {
		return count, "", nil
	}
	return count, *newest, nil
}

// off is whether the payload turns something off ("sound", "vibrate").
func (o orderedObject) off(name string) bool {
	on, set := o.field(name).(bool)
	return set && !on
}

// channelFor is the Android channel a copy arrives on: a channel's sound and
// vibration are the phone's to keep, so each pair is a channel of its own,
// which the app makes (platform/mobile/src/push).
func channelFor(payload orderedObject) string {
	parts := []string{androidChannel}
	if payload.off("sound") {
		parts = append(parts, "silent")
	}
	if payload.off("vibrate") {
		parts = append(parts, "still")
	}
	return strings.Join(parts, "-")
}
