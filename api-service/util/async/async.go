// Package async provides panic-safe, tracked background goroutines for services.
package async

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"coffeemode-api/common/logger"
)

var (
	pendingWG    sync.WaitGroup
	runningTasks atomic.Int64
)

// Go starts a tracked goroutine with panic recovery.
func Go(ctx context.Context, taskName string, fn func(ctx context.Context)) {
	startTask(ctx, taskName, 0, fn)
}

// GoWithTimeout starts a tracked goroutine with panic recovery and an explicit timeout.
func GoWithTimeout(ctx context.Context, taskName string, timeout time.Duration, fn func(ctx context.Context)) {
	startTask(ctx, taskName, timeout, fn)
}

func startTask(ctx context.Context, taskName string, taskTimeout time.Duration, fn func(ctx context.Context)) {
	if ctx == nil {
		ctx = context.Background()
	}

	runningTasks.Add(1)
	pendingWG.Add(1)

	if taskTimeout > 0 {
		logger.CtxInfof(ctx, "[async] starting task %s timeout=%s", taskName, taskTimeout)
	} else {
		logger.CtxInfof(ctx, "[async] starting task %s", taskName)
	}

	go func(parent context.Context, timeout time.Duration) {
		start := time.Now()
		taskCtx := parent
		cancel := func() {}
		if timeout > 0 {
			taskCtx, cancel = context.WithTimeout(parent, timeout)
		}

		var panicked bool
		defer func() {
			defer cancel()

			if r := recover(); r != nil {
				panicked = true
				buf := make([]byte, 2048)
				n := runtime.Stack(buf, false)
				logger.CtxErrorf(taskCtx, "[async] panic in task %s: %v\n%s", taskName, r, buf[:n])
			}

			duration := time.Since(start)
			runningTasks.Add(-1)
			pendingWG.Done()

			if !panicked {
				logger.CtxInfof(taskCtx, "[async] task %s finished duration=%s", taskName, duration)
			}
		}()

		fn(taskCtx)
	}(ctx, taskTimeout)
}

// WaitForPending blocks until all pending async tasks finish.
func WaitForPending() {
	pendingWG.Wait()
}

// WaitForPendingWithContext blocks until all pending async tasks finish or ctx is canceled.
func WaitForPendingWithContext(ctx context.Context) error {
	if ctx == nil {
		WaitForPending()
		return nil
	}

	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()

	for {
		if runningTasks.Load() == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
