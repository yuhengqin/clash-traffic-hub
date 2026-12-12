package replication

import (
	"context"
	"sync"
	"time"
)

// 等待中的 Agent 共用一次唤醒通知。看板停止刷新后，租期自动到期。
type Watch struct {
	mu    sync.Mutex
	until time.Time
	wake  chan struct{}
}

const WatchLease = 25 * time.Second
const MaxWait = 10 * time.Minute

func (v *Watch) Touch(now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.until = now.Add(WatchLease)
	if v.wake != nil {
		close(v.wake)
		v.wake = nil
	}
}

func (v *Watch) Active(now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return now.Before(v.until)
}

func (v *Watch) Wait(ctx context.Context, now time.Time, delay time.Duration) error {
	v.mu.Lock()
	if delay <= 0 || now.Before(v.until) {
		v.mu.Unlock()
		return nil
	}
	if v.wake == nil {
		v.wake = make(chan struct{})
	}
	wake := v.wake
	v.mu.Unlock()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-wake:
	case <-timer.C:
	}
	return nil
}
