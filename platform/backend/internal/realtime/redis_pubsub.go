package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cache"
)

// redisChannel is this country's own: another country's copies on the same
// Redis neither hear nor say anything there.
func redisChannel() string { return cache.Prefix() + "realtime:events" }

// wireEnvelope carries the full authorization routing metadata across gateway
// replicas over Redis Pub/Sub so remote nodes enforce identical country, user,
// and role isolation while avoiding self-echo loops via NodeID.
type wireEnvelope struct {
	NodeID       string   `json:"node_id"`
	EventID      string   `json:"event_id"`
	Type         string   `json:"type"`
	EntityType   string   `json:"entity_type"`
	EntityID     string   `json:"entity_id"`
	CountryCode  string   `json:"country_code,omitempty"`
	TargetUserID string   `json:"target_user_id,omitempty"`
	TargetRoles  []string `json:"target_roles,omitempty"`
	ActorUserID  string   `json:"actor_user_id,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	OccurredAt   string   `json:"occurred_at"`
}

type redisPubSub struct {
	client  redis.UniversalClient
	timeout time.Duration
	logger  *slog.Logger
}

// WithRedisPubSub bridges b's events to the country's other gateways through
// Redis. When rawURL is empty it is a no-op (one gateway). The subscriber
// ends when ctx does.
func (b *Broker) WithRedisPubSub(ctx context.Context, rawURL string, logger *slog.Logger) error {
	if strings.TrimSpace(rawURL) == "" {
		return nil
	}
	client, err := cache.Client(rawURL)
	if err != nil {
		return err
	}
	ps := &redisPubSub{client: client, timeout: 3 * time.Second, logger: logger}
	b.mu.Lock()
	b.pubsub = ps
	b.mu.Unlock()
	go b.runRedisSubscriber(ctx, ps)
	return nil
}

func (ps *redisPubSub) publish(nodeID string, ev Event) {
	ctx, cancel := context.WithTimeout(context.Background(), ps.timeout)
	defer cancel()
	payload, err := json.Marshal(wireEnvelope{
		NodeID:       nodeID,
		EventID:      ev.EventID,
		Type:         ev.Type,
		EntityType:   ev.EntityType,
		EntityID:     ev.EntityID,
		CountryCode:  ev.CountryCode,
		TargetUserID: ev.TargetUserID,
		TargetRoles:  ev.TargetRoles,
		ActorUserID:  ev.ActorUserID,
		Summary:      ev.Summary,
		OccurredAt:   ev.OccurredAt,
	})
	if err != nil {
		return
	}
	if err := ps.client.Publish(ctx, redisChannel(), payload).Err(); err != nil && ps.logger != nil {
		ps.logger.Warn("realtime: an event was not passed on through redis", slog.String("error", err.Error()))
	}
}

func (b *Broker) runRedisSubscriber(ctx context.Context, ps *redisPubSub) {
	backoff := 200 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		err := b.subscribeOnce(ctx, ps)
		if ctx.Err() != nil {
			return
		}
		if err != nil && ps.logger != nil {
			ps.logger.Warn("realtime: redis pubsub disconnected, reconnecting", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

func (b *Broker) subscribeOnce(ctx context.Context, ps *redisPubSub) error {
	sub := ps.client.Subscribe(ctx, redisChannel())
	defer func() { _ = sub.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = sub.Close() })
	defer stop()
	for {
		message, err := sub.ReceiveMessage(ctx)
		if err != nil {
			return err
		}
		var env wireEnvelope
		if err := json.Unmarshal([]byte(message.Payload), &env); err != nil {
			continue
		}
		if env.NodeID == b.nodeID {
			continue
		}
		b.publishLocal(Event{
			EventID:      env.EventID,
			Type:         env.Type,
			EntityType:   env.EntityType,
			EntityID:     env.EntityID,
			CountryCode:  env.CountryCode,
			TargetUserID: env.TargetUserID,
			TargetRoles:  env.TargetRoles,
			ActorUserID:  env.ActorUserID,
			Summary:      env.Summary,
			OccurredAt:   env.OccurredAt,
		})
	}
}
