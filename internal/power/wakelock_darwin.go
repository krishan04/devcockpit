//go:build darwin

package power

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

var (
	pmsetBattRe = regexp.MustCompile(`(\d+)%`)
	caffeinate  *exec.Cmd
)

func (w *WakeManager) osAcquire() error {
	if caffeinate != nil && caffeinate.Process != nil {
		return nil
	}
	pid := strconv.Itoa(os.Getpid())
	cmd := exec.Command("caffeinate", "-di", "-w", pid)
	if err := cmd.Start(); err != nil {
		return err
	}
	caffeinate = cmd
	go func() { _ = cmd.Wait() }()
	return nil
}

func (w *WakeManager) osRelease() {
	if caffeinate != nil && caffeinate.Process != nil {
		_ = caffeinate.Process.Kill()
	}
	caffeinate = nil
}

func readBatteryStatus() (pct int, onAC bool, ok bool) {
	out, err := exec.Command("pmset", "-g", "batt").Output()
	if err != nil {
		return 0, true, false
	}
	s := string(out)
	onAC = strings.Contains(s, "AC Power")
	m := pmsetBattRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return 100, onAC, false
	}
	v, err := strconv.Atoi(m[1])
	if err != nil {
		return 100, onAC, false
	}
	return v, onAC, true
}
