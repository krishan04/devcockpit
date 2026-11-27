package power

import (
	"testing"
)

func TestWakeManagerLowBatteryGuard(t *testing.T) {
	acquired := false
	pct := 80
	onAC := false

	wm := &WakeManager{
		enabled:       true,
		lowBatteryPct: 20,
		acquireFn:     func() error { acquired = true; return nil },
		releaseFn:     func() { acquired = false },
		batteryFn:     func() (int, bool, bool) { return pct, onAC, true },
	}

	// No session connected -> no wake lock
	wm.SetConnectedSessions(0)
	if wm.IsActive() || acquired {
		t.Fatal("wake lock should not be active without connected sessions")
	}

	// Session connected + 80% battery -> active
	wm.SetConnectedSessions(1)
	if !wm.IsActive() || !acquired {
		t.Fatal("expected wake lock active when connected and battery ok")
	}

	// Battery drops to 15% on battery -> guard releases wake lock
	pct = 15
	wm.mu.Lock()
	wm.reconcileLocked()
	wm.mu.Unlock()
	if wm.IsActive() || acquired {
		t.Fatal("expected low-battery guard to release wake lock")
	}

	// Plugged into AC at 15% -> allowed again
	onAC = true
	wm.mu.Lock()
	wm.reconcileLocked()
	wm.mu.Unlock()
	if !wm.IsActive() || !acquired {
		t.Fatal("expected wake lock active on AC power")
	}
}
