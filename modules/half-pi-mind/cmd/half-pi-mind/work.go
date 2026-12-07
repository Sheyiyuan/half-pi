package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func runWork(ctx context.Context, db *store.Store, evidence delegationEvidence, enabled bool, logs io.Writer) {
	interval := 250 * time.Millisecond
	if !enabled {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := db.AdvanceWorkDelegations(ctx, time.Now(), 32, enabled, evidence.allowsWork); err != nil && ctx.Err() == nil {
			fmt.Fprintf(logs, "advance work: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
