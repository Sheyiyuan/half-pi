package llm

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// ErrStreamIdleTimeout 表示流式模型响应在空闲超时窗口内未产生有效进展。
var ErrStreamIdleTimeout = errors.New("LLM stream idle timeout")

// DefaultStreamIdleTimeout 是流式模型响应默认的空闲超时时间。
const DefaultStreamIdleTimeout = 90 * time.Second

type streamIdleTimeoutKey struct{}

// WithStreamIdleTimeout 在上下文中配置流式空闲超时时间，供调用方或测试覆写默认值。
func WithStreamIdleTimeout(ctx context.Context, timeout time.Duration) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, streamIdleTimeoutKey{}, timeout)
}

func resolveStreamIdleTimeout(ctx context.Context, req *LLMRequest) time.Duration {
	if req != nil && req.StreamIdleTimeout > 0 {
		return req.StreamIdleTimeout
	}
	if ctx != nil {
		if d, ok := ctx.Value(streamIdleTimeoutKey{}).(time.Duration); ok && d > 0 {
			return d
		}
	}
	return DefaultStreamIdleTimeout
}

type streamIdleWatchdog struct {
	timeout  time.Duration
	cancel   context.CancelCauseFunc
	resetCh  chan struct{}
	stopCh   chan struct{}
	doneCh   chan struct{}
	timedOut atomic.Bool
	stopOnce sync.Once
}

func newStreamIdleWatchdog(parent context.Context, timeout time.Duration) (context.Context, *streamIdleWatchdog) {
	if parent == nil {
		parent = context.Background()
	}
	if timeout <= 0 {
		timeout = DefaultStreamIdleTimeout
	}
	streamCtx, cancel := context.WithCancelCause(parent)
	w := &streamIdleWatchdog{
		timeout: timeout,
		cancel:  cancel,
		resetCh: make(chan struct{}, 1),
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	go w.run(parent)
	return streamCtx, w
}

func (w *streamIdleWatchdog) run(parent context.Context) {
	timer := time.NewTimer(w.timeout)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		close(w.doneCh)
	}()
	for {
		select {
		case <-w.stopCh:
			return
		case <-parent.Done():
			return
		case <-w.resetCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(w.timeout)
		case <-timer.C:
			w.timedOut.Store(true)
			w.cancel(fmt.Errorf("%w: no model progress for %s", ErrStreamIdleTimeout, w.timeout))
			return
		}
	}
}

// Touch 在收到真正推进模型输出的 chunk 时重置空闲计时器。
func (w *streamIdleWatchdog) Touch() {
	if w == nil {
		return
	}
	select {
	case w.resetCh <- struct{}{}:
	default:
	}
}

// Stop 停止看门狗并等待后台协程退出，保证无 goroutine 泄漏。
func (w *streamIdleWatchdog) Stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		close(w.stopCh)
	})
	<-w.doneCh
	w.cancel(nil)
}

// WrapErr 在看门狗触发超时时统一包装为 ErrStreamIdleTimeout。
func (w *streamIdleWatchdog) WrapErr(err error) error {
	if w != nil && w.timedOut.Load() {
		if err != nil {
			return fmt.Errorf("%w: %v", ErrStreamIdleTimeout, err)
		}
		return fmt.Errorf("%w: no model progress for %s", ErrStreamIdleTimeout, w.timeout)
	}
	return err
}
