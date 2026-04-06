package workers

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/InvestNetwork/investnet-blockchain/types/v1"
	"github.com/InvestNetwork/investnet-go-sdk/libs/log"

	"github.com/InvestNetwork/investnet-dvpnhealthx/core"
)

type Inspector struct {
	ctx      *core.Context
	interval time.Duration
	sem      chan struct{}
}

func NewInspector(ctx *core.Context, interval time.Duration) *Inspector {
	return &Inspector{
		ctx:      ctx,
		interval: interval,
		sem:      make(chan struct{}, 5), // Default batch size of 5
	}
}

func (w *Inspector) WithBatchSize(size int) *Inspector {
	if size > 0 {
		w.sem = make(chan struct{}, size)
	}

	return w
}

func (w *Inspector) Run(ctx context.Context) error {
	log.Info("Starting native node health inspector worker", "interval", w.interval)

	// Perform initial scan immediately
	w.inspectAll(ctx)

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			w.inspectAll(ctx)
		}
	}
}

func (w *Inspector) inspectAll(ctx context.Context) {
	log.Info("Scanning for active nodes on blockchain")

	// 1. Fetch all STATUS_ACTIVE nodes from blockchain
	nodes, _, err := w.ctx.Client().Nodes(ctx, v1.StatusActive, nil)
	if err != nil {
		log.Error("Failed to fetch active nodes", "cause", err)
		return
	}

	log.Info("Found active nodes", "count", len(nodes))

	// 2. Concurrently inspect each node with semaphore control
	var wg sync.WaitGroup
	for _, n := range nodes {
		w.sem <- struct{}{} // Acquire slot
		wg.Add(1)

		go func(addr string) {
			defer wg.Done()
			defer func() { <-w.sem }() // Release slot

			log.Info("Worker: starting native test", "node", addr)

			output, inspectErr := w.ctx.NativeInspect(ctx, addr)
			if err := w.ctx.SaveInspectionResult(ctx, addr, "worker", output, inspectErr); err != nil {
				log.Error("Failed to persist worker health check", "node", addr, "cause", err)
			}

			if inspectErr != nil {
				log.Error("Native test failed", "node", addr, "cause", inspectErr)
				if len(output) > 0 {
					log.Warn("Native test returned payload with error", "node", addr, "payload", string(output))
				}
				return
			}
			if len(output) == 0 {
				log.Warn("Native test returned empty payload", "node", addr)
				return
			}

			var health map[string]interface{}
			if err := json.Unmarshal(output, &health); err != nil {
				log.Error("Failed to unmarshal native test output", "node", addr, "cause", err, "payload", string(output))
				return
			}

			status, _ := health["status"].(string)
			failurePhase, _ := health["failure_phase"].(string)

			log.Info(
				"Native test completed",
				"node", addr,
				"status", status,
				"failure_phase", failurePhase,
				"payload", string(output),
			)
		}(n.Address)
	}

	wg.Wait()
}
