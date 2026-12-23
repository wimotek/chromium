package cdprouter

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStrategiesAndCircuitBreaker(t *testing.T) {
	cfg := DefaultConfig()
	cfg.FailureThreshold = 2
	cfg.OpenCooldown = 50 * time.Millisecond
	r := NewRouter(cfg, nil)

	pool := []Candidate{
		{ID: 1, Name: "n1", Online: true, Weight: 1, ActiveConns: 5},
		{ID: 2, Name: "n2", Online: true, Weight: 3, ActiveConns: 1},
		{ID: 3, Name: "n3", Online: true, Weight: 2, ActiveConns: 0},
	}

	// Least connections picks node 3
	res, err := r.Select(context.Background(), SelectRequest{Candidates: pool, Strategy: StrategyLeastConnections})
	if err != nil || res.Node.ID != 3 {
		t.Fatalf("expected least_connections to pick #3, got %v err=%v", res, err)
	}

	// Trip circuit breaker on node 3
	r.RecordFailure(3, "timeout")
	if st := r.RecordFailure(3, "timeout"); st != CircuitOpen {
		t.Fatalf("expected node #3 circuit open, got %s", st)
	}

	// With node 3 open, least_connections must skip #3 and pick #2
	res, err = r.Select(context.Background(), SelectRequest{Candidates: pool, Strategy: StrategyLeastConnections})
	if err != nil || res.Node.ID != 2 {
		t.Fatalf("expected failover to #2 when #3 is circuit_open, got %v err=%v", res, err)
	}

	// Sticky session pins to #2 across calls
	ctx := context.Background()
	res1, err := r.Select(ctx, SelectRequest{Candidates: pool, SessionID: "task-abc", Strategy: StrategyRoundRobin})
	if err != nil {
		t.Fatalf("sticky select 1 failed: %v", err)
	}
	res2, err := r.Select(ctx, SelectRequest{Candidates: pool, SessionID: "task-abc", Strategy: StrategyRoundRobin})
	if err != nil || !res2.StickyHit || res2.Node.ID != res1.Node.ID {
		t.Fatalf("expected sticky hit on node #%d, got %+v", res1.Node.ID, res2)
	}

	// Pre-connect probe failure skips node and fails over
	res3, err := r.Select(ctx, SelectRequest{
		Candidates:    pool,
		SessionID:     "task-failover",
		Strategy:      StrategyHealthFirst,
		AllowFailover: true,
		ProbeFn: func(_ context.Context, c Candidate) (int64, error) {
			if c.ID == 2 {
				return 0, errors.New("probe refused")
			}
			return 12, nil
		},
	})
	if err != nil || res3.Node.ID == 2 {
		t.Fatalf("expected pre-probe to skip #2, got %+v err=%v", res3, err)
	}
}
