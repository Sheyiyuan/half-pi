package rules

import (
	"context"
	"time"
)

// EvaluationBatch 是一次事务读取的源报告数量上限。
const EvaluationBatch = 32

// Evaluator 按已持久化规则水位处理一批来源报告。
type Evaluator interface {
	EvaluateRule(ctx context.Context, now time.Time, limit int) (int, error)
}

// RunEvaluator 通过定时补查和可选唤醒追赶已提交来源报告，直到 ctx 取消。
func RunEvaluator(ctx context.Context, store Evaluator, wake <-chan struct{}, onError func(error)) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		processed, err := store.EvaluateRule(ctx, time.Now().UTC(), EvaluationBatch)
		if err != nil && ctx.Err() == nil && onError != nil {
			onError(err)
		}
		if err == nil && processed == EvaluationBatch {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case _, ok := <-wake:
			if !ok {
				wake = nil
			}
		}
	}
}
