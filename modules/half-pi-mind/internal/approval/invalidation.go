package approval

import (
	"errors"
	"fmt"
	"log/slog"
	"time"
)

const (
	invalidationRetryInterval = 250 * time.Millisecond
	invalidationRetryBatch    = 8
	maxInvalidationRetries    = 4
	maxInvalidationQueue      = 128
)

type invalidationRetry struct {
	status     Status
	resolution Resolution
	attempts   int
}

func (b *Broker) expirePending(item *entry) time.Duration {
	b.mu.Lock()
	if item.status != StatusPending {
		b.mu.Unlock()
		return 0
	}
	now := b.now()
	if remaining := item.request.ExpiresAt.Sub(now); remaining > 0 {
		b.mu.Unlock()
		return remaining
	}
	resolution := Resolution{ResolvedAt: now}
	_ = b.forceFinishLocked(item, StatusExpired, resolution)
	b.mu.Unlock()
	b.notifyFinished(item.request, item.meta, StatusExpired, resolution)
	close(item.done)
	return 0
}

func (b *Broker) deferInvalidationLocked(id string, status Status, resolution Resolution, err error) {
	slog.Warn("persist approval invalidation", "approval_id", id, "status", status, "error", err)
	if b.closed || len(b.retries) >= maxInvalidationQueue {
		return
	}
	if b.retries == nil {
		b.retries = make(map[string]invalidationRetry)
	}
	b.retries[id] = invalidationRetry{status: status, resolution: resolution}
	if b.retryTimer == nil {
		b.retryTimer = time.AfterFunc(invalidationRetryInterval, b.retryInvalidations)
	}
}

func (b *Broker) retryInvalidations() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.retryTimer = nil
	if b.closed {
		return
	}
	_ = b.flushInvalidationRetriesLocked(invalidationRetryBatch)
	if len(b.retries) > 0 {
		b.retryTimer = time.AfterFunc(invalidationRetryInterval, b.retryInvalidations)
	}
}

func (b *Broker) stopInvalidationRetriesLocked() error {
	if b.retryTimer != nil {
		b.retryTimer.Stop()
		b.retryTimer = nil
	}
	err := b.flushInvalidationRetriesLocked(maxInvalidationQueue)
	clear(b.retries)
	return err
}

func (b *Broker) flushInvalidationRetriesLocked(limit int) error {
	var result error
	for id, retry := range b.retries {
		if limit == 0 {
			break
		}
		limit--
		err := b.auditor.FinishApproval(id, retry.status, retry.resolution)
		if err == nil {
			delete(b.retries, id)
			continue
		}
		retry.attempts++
		if retry.attempts == maxInvalidationRetries {
			delete(b.retries, id)
			slog.Error("approval invalidation retry exhausted", "approval_id", id, "status", retry.status, "error", err)
		} else {
			b.retries[id] = retry
		}
		result = errors.Join(result, fmt.Errorf("retry approval invalidation %q: %w", id, err))
	}
	return result
}
