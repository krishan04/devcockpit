package power

import (
	"context"
	"sync"
	"time"
)

// WakeManager maintains an OS wake lock only while remote sessions are active
// and releases it automatically when battery drops below LowBatteryPct.
type WakeManager struct {
	mu            sync.Mutex
	enabled       bool
	sessions      int
	lowBatteryPct int
	active        bool
	stopCh        chan struct{}
	acquireFn     func() error
	releaseFn     func()
	batteryFn     func() (pct int, onAC bool, ok bool)
}

// NewWakeManager creates a WakeManager with default OS hooks.
func NewWakeManager(lowBatteryPct int) *WakeManager {
	if lowBatteryPct <= 0 {
		lowBatteryPct = 20
	}
	wm := &WakeManager{
		enabled:       true,
		lowBatteryPct: lowBatteryPct,
		batteryFn:     readBatteryStatus,
	}
	wm.acquireFn = wm.osAcquire
	wm.releaseFn = wm.osRelease
	return wm
}

// SetEnabled toggles user preference (/keepawake on|off).
func (w *WakeManager) SetEnabled(enabled bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.enabled = enabled
	w.reconcileLocked()
}

// SetConnectedSessions updates the active remote client count.
func (w *WakeManager) SetConnectedSessions(count int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sessions = count
	w.reconcileLocked()
}

// IsActive reports whether an OS wake lock is currently held.
func (w *WakeManager) IsActive() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.active
}

// StartMonitor polls battery state every 30s to enforce the low-battery guard.
func (w *WakeManager) StartMonitor(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			w.mu.Lock()
			if w.active {
				w.releaseFn()
				w.active = false
			}
			w.mu.Unlock()
			return
		case <-ticker.C:
			w.mu.Lock()
			w.reconcileLocked()
			w.mu.Unlock()
		}
	}
}

func (w *WakeManager) reconcileLocked() {
	want := w.enabled && w.sessions > 0
	if want && w.batteryFn != nil {
		if pct, onAC, ok := w.batteryFn(); ok && !onAC && pct <= w.lowBatteryPct {
			want = false
		}
	}
	if want && !w.active {
		if err := w.acquireFn(); err == nil {
			w.active = true
		}
	} else if !want && w.active {
		w.releaseFn()
		w.active = false
	}
}
