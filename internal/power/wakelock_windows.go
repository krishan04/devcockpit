//go:build windows

package power

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
	esDisplayRequired = 0x00000002
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procSetThreadExecState   = kernel32.NewProc("SetThreadExecutionState")
	procGetSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")
)

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

func (w *WakeManager) osAcquire() error {
	ret, _, err := procSetThreadExecState.Call(uintptr(esContinuous | esSystemRequired | esDisplayRequired))
	if ret == 0 {
		return err
	}
	return nil
}

func (w *WakeManager) osRelease() {
	_, _, _ = procSetThreadExecState.Call(uintptr(esContinuous))
}

func readBatteryStatus() (pct int, onAC bool, ok bool) {
	var s systemPowerStatus
	ret, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s)))
	if ret == 0 || s.BatteryLifePercent == 255 {
		return 100, true, false
	}
	return int(s.BatteryLifePercent), s.ACLineStatus == 1, true
}
