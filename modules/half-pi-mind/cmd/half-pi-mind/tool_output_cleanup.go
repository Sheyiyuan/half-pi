package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func startToolOutputCleanup(db *store.Store, logs io.Writer) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			cleanupCtx, finish := context.WithTimeout(ctx, 5*time.Second)
			err := db.ExpireToolOutputs(cleanupCtx, time.Now())
			finish()
			if err != nil && ctx.Err() == nil {
				fmt.Fprintf(logs, "tool output cleanup: %v\n", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
