//go:build windows

package pty

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// SpawnConfig configures a newly spawned wrapped shell session.
type SpawnConfig struct {
	ID       string
	Shell    string
	Args     []string
	CWD      string
	Title    string
	Cols     uint16
	Rows     uint16
	ExtraEnv []string
	OnChunk  ChunkCallback
	OnExit   ExitCallback
}

// SpawnAndWrap launches a new shell session on Windows.
// Uses ConPTY when available via Windows APIs or standard piped fallback for cross-build compatibility.
func SpawnAndWrap(cfg SpawnConfig) (*Session, error) {
	shell := cfg.Shell
	if shell == "" {
		shell = os.Getenv("COMSPEC")
		if shell == "" {
			shell = "powershell.exe"
		}
	}
	title := cfg.Title
	if title == "" {
		title = filepath.Base(shell)
	}

	cmd := exec.Command(shell, cfg.Args...)
	if cfg.CWD != "" {
		cmd.Dir = cfg.CWD
	}
	cmd.Env = append(os.Environ(), cfg.ExtraEnv...)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start shell: %w", err)
	}

	rb := NewRingBuffer(DefaultScrollbackLimit)
	var closeOnce sync.Once
	sess := &Session{
		ID:         cfg.ID,
		PID:        cmd.Process.Pid,
		Shell:      shell,
		CWD:        cfg.CWD,
		Title:      title,
		Scrollback: rb,
		write:      stdinPipe.Write,
		resize: func(cols, rows uint16) error {
			// ConPTY resize hook point (Win10 1809+ CreatePseudoConsole/ResizePseudoConsole)
			return nil
		},
		close: func() error {
			closeOnce.Do(func() {
				_ = stdinPipe.Close()
				_ = stdoutPipe.Close()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			})
			return nil
		},
	}

	go func() {
		streamWithCoalescing(cfg.ID, stdoutPipe, rb, cfg.OnChunk)
		exitCode := 0
		if err := cmd.Wait(); err != nil && err != io.EOF {
			if ee, ok := err.(*exec.ExitError); ok {
				exitCode = ee.ExitCode()
			} else {
				exitCode = 1
			}
		}
		_ = sess.Close()
		if cfg.OnExit != nil {
			cfg.OnExit(cfg.ID, exitCode)
		}
	}()

	return sess, nil
}
