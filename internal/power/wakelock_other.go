//go:build !darwin && !windows

package power

func (w *WakeManager) osAcquire() error { return nil }
func (w *WakeManager) osRelease()       {}
func readBatteryStatus() (int, bool, bool) {
	return 100, true, false
}
