package main

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/devcockpit/devcockpit/internal/pty"
	"golang.org/x/term"
)

const (
	ptyFrameHello  byte = 0x01
	ptyFrameStdout byte = 0x02
	ptyFrameStdin  byte = 0x03
	ptyFrameResize byte = 0x04
)

func ptySocketPath() string {
	home, _ := os.UserHomeDir()
	sum := sha256.Sum256([]byte(home))
	return filepath.Join(os.TempDir(), fmt.Sprintf("dc-%x-pty.sock", sum[:6]))
}

// runWrapShell is invoked by the consented shell hook (or directly via `devcockpit wrap-shell`).
// It spawns and wraps an interactive shell, keeps the local terminal interactive,
// and streams I/O to the active devcockpit daemon if running.
func runWrapShell() {
	cwd, _ := os.Getwd()
	termID := fmt.Sprintf("ide-%d", os.Getpid())
	shellPath := os.Getenv("SHELL")
	if shellPath == "" {
		shellPath = "/bin/zsh"
	}
	title := fmt.Sprintf("%s (%s)", filepath.Base(shellPath), filepath.Base(cwd))

	var cols, rows uint16 = 120, 36
	stdinFd := int(os.Stdin.Fd())
	isTTY := term.IsTerminal(stdinFd)
	if isTTY {
		if c, r, err := term.GetSize(stdinFd); err == nil && c > 0 && r > 0 {
			cols, rows = uint16(c), uint16(r)
		}
		if oldState, err := term.MakeRaw(stdinFd); err == nil {
			defer func() { _ = term.Restore(stdinFd, oldState) }()
		}
	}

	var daemonMu sync.Mutex
	var daemonConn net.Conn
	if c, err := net.Dial("unix", ptySocketPath()); err == nil {
		daemonConn = c
		defer func() {
			daemonMu.Lock()
			if daemonConn != nil {
				_ = daemonConn.Close()
				daemonConn = nil
			}
			daemonMu.Unlock()
		}()
		hello := []byte(fmt.Sprintf("%s|%s|%s", termID, title, cwd))
		_ = writePTYFrame(daemonConn, ptyFrameHello, hello)
	}

	done := make(chan struct{})
	var closeOnce sync.Once
	markDone := func() {
		closeOnce.Do(func() { close(done) })
	}

	sess, err := pty.SpawnAndWrap(pty.SpawnConfig{
		ID:    termID,
		CWD:   cwd,
		Title: title,
		Cols:  cols,
		Rows:  rows,
		OnChunk: func(id string, offset uint64, data []byte) {
			_, _ = os.Stdout.Write(data)
			daemonMu.Lock()
			c := daemonConn
			if c != nil {
				if err := writePTYFrame(c, ptyFrameStdout, data); err != nil {
					_ = c.Close()
					daemonConn = nil
				}
			}
			daemonMu.Unlock()
		},
		OnExit: func(id string, exitCode int) {
			markDone()
		},
	})
	if err != nil {
		os.Exit(1)
	}
	defer sess.Close()

	if isTTY {
		winchCh := make(chan os.Signal, 4)
		signal.Notify(winchCh, syscall.SIGWINCH)
		defer signal.Stop(winchCh)
		go func() {
			for {
				select {
				case <-done:
					return
				case <-winchCh:
					if c, r, err := term.GetSize(stdinFd); err == nil && c > 0 && r > 0 {
						_ = sess.Resize(uint16(c), uint16(r))
					}
				}
			}
		}()
	}

	if daemonConn != nil {
		go func() {
			hdr := make([]byte, 5)
			for {
				if _, err := io.ReadFull(daemonConn, hdr); err != nil {
					return
				}
				length := binary.BigEndian.Uint32(hdr[1:5])
				if length > 1024*1024 {
					return
				}
				body := make([]byte, length)
				if length > 0 {
					if _, err := io.ReadFull(daemonConn, body); err != nil {
						return
					}
				}
				switch hdr[0] {
				case ptyFrameStdin:
					_, _ = sess.WriteInput(body)
				case ptyFrameResize:
					if len(body) >= 4 {
						c := binary.BigEndian.Uint16(body[0:2])
						r := binary.BigEndian.Uint16(body[2:4])
						_ = sess.Resize(c, r)
					}
				}
			}
		}()
	}

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				_, _ = sess.WriteInput(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	<-done
}

func writePTYFrame(w io.Writer, frameType byte, payload []byte) error {
	hdr := make([]byte, 5)
	hdr[0] = frameType
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}
