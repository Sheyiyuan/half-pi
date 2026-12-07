package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func runWork(ctx context.Context, db *store.Store, evidence delegationEvidence, logs io.Writer) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := db.AdvanceWorkDelegations(ctx, time.Now(), 32, evidence.allowsWork); err != nil && ctx.Err() == nil {
			fmt.Fprintf(logs, "advance work: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
