package realtime

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestMultiReplicaRedisPubSubFanoutAndIsolation(t *testing.T) {
	redisURL := "redis://" + miniredis.RunT(t).Addr()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	nodeA := NewBroker(time.Now)
	nodeA.nodeID = "node-A"
	nodeB := NewBroker(time.Now)
	nodeB.nodeID = "node-B"

	if err := nodeA.WithRedisPubSub(ctx, redisURL, nil); err != nil {
		t.Fatalf("nodeA redis: %v", err)
	}
	if err := nodeB.WithRedisPubSub(ctx, redisURL, nil); err != nil {
		t.Fatalf("nodeB redis: %v", err)
	}
	// Give both subscribers a moment to establish SUBSCRIBE.
	time.Sleep(100 * time.Millisecond)

	ugPL := principal("pl-ug-1", "Program Lead", "UG")
	kePL := principal("pl-ke-1", "Program Lead", "KE")
	_, chUG, unsubUG := nodeB.Subscribe(ugPL, 0)
	defer unsubUG()
	_, chKE, unsubKE := nodeB.Subscribe(kePL, 0)
	defer unsubKE()

	_, chLocalA, unsubA := nodeA.Subscribe(ugPL, 0)
	defer unsubA()

	nodeA.Publish(Event{
		Type:        "escalation.created",
		EntityType:  "escalation",
		EntityID:    "esc-42",
		CountryCode: "UG",
		TargetRoles: []string{"Program Lead", "Admin"},
		ActorUserID: "cceo-ug-1",
		Summary:     "New escalation in Uganda",
	})

	// 1. Local subscriber on Node A receives exactly once (no echo loop).
	select {
	case ev := <-chLocalA:
		if ev.EntityID != "esc-42" {
			t.Fatalf("nodeA unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for local event on nodeA")
	}

	// 2. Remote Uganda subscriber on Node B receives event via Redis Pub/Sub.
	select {
	case ev := <-chUG:
		if ev.EntityID != "esc-42" || ev.CountryCode != "UG" {
			t.Fatalf("nodeB unexpected event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bridged event on nodeB")
	}

	// 3. Remote Kenya subscriber on Node B MUST NOT receive Uganda event, and Node A must not echo.
	select {
	case ev := <-chKE:
		t.Fatalf("cross-country leak to KE subscriber: %+v", ev)
	case ev := <-chLocalA:
		t.Fatalf("echo loop detected on nodeA: %+v", ev)
	case <-time.After(150 * time.Millisecond):
	}
}
