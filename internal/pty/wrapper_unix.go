//go:build !windows

package pty

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	creackpty "github.com/creack/pty"
)

// SpawnConfig configures a newly spawned wrapped shell session.
type SpawnConfig struct {
	ID         string
	Shell      string
	Args       []string
	CWD        string
	Title      string
	Cols       uint16
	Rows       uint16
	ExtraEnv   []string
	OnChunk    ChunkCallback
	OnExit     ExitCallback
}

// SpawnAndWrap launches a new interactive shell inside a PTY and streams its output.
func SpawnAndWrap(cfg SpawnConfig) (*Session, error) {
	shell := cfg.Shell
	if shell == "" {
		shell = os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/zsh"
		}
	}
	if cfg.Cols == 0 {
		cfg.Cols = 120
	}
	if cfg.Rows == 0 {
		cfg.Rows = 36
	}
	title := cfg.Title
	if title == "" {
		title = filepath.Base(shell)
	}

	cmd := exec.Command(shell, cfg.Args...)
	if cfg.CWD != "" {
		cmd.Dir = cfg.CWD
	}
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	cmd.Env = append(cmd.Env, cfg.ExtraEnv...)

	ptmx, err := creackpty.StartWithSize(cmd, &creackpty.Winsize{
		Cols: cfg.Cols,
		Rows: cfg.Rows,
	})
	if err != nil {
		return nil, fmt.Errorf("start pty: %w", err)
	}

	rb := NewRingBuffer(DefaultScrollbackLimit)
	sess := &Session{
		ID:         cfg.ID,
		PID:        cmd.Process.Pid,
		Shell:      shell,
		CWD:        cfg.CWD,
		Title:      title,
		Scrollback: rb,
		write:      ptmx.Write,
		resize: func(cols, rows uint16) error {
			return creackpty.Setsize(ptmx, &creackpty.Winsize{Cols: cols, Rows: rows})
		},
		close: func() error {
			_ = ptmx.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			return nil
		},
	}

	go func() {
		streamWithCoalescing(cfg.ID, ptmx, rb, cfg.OnChunk)
		exitCode := 0
		if err := cmd.Wait(); err != nil {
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
