package pty

import (
	"io"
	"sync"
	"time"
)

// ChunkCallback is invoked with coalesced PTY output bytes and the new monotonic offset.
type ChunkCallback func(termID string, offset uint64, data []byte)

// ExitCallback is invoked when the wrapped shell exits.
type ExitCallback func(termID string, exitCode int)

// Session represents a single spawned and wrapped interactive shell.
type Session struct {
	ID         string
	PID        int
	Shell      string
	CWD        string
	Title      string
	Scrollback *RingBuffer

	mu     sync.Mutex
	closed bool
	write  func([]byte) (int, error)
	resize func(cols, rows uint16) error
	close  func() error
}

// NewRemoteSession wraps an external socket-backed PTY (such as `devcockpit wrap-shell`)
// with a 2 MiB circular scrollback buffer.
func NewRemoteSession(
	id, title, cwd string,
	writeFn func([]byte) (int, error),
	resizeFn func(cols, rows uint16) error,
	closeFn func() error,
) *Session {
	return &Session{
		ID:         id,
		Title:      title,
		CWD:        cwd,
		Scrollback: NewRingBuffer(DefaultScrollbackLimit),
		write:      writeFn,
		resize:     resizeFn,
		close:      closeFn,
	}
}

// WriteInput sends keystrokes from a remote client into the wrapped PTY.
func (s *Session) WriteInput(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.write == nil {
		return 0, io.ErrClosedPipe
	}
	return s.write(p)
}

// Resize updates the PTY window dimensions.
func (s *Session) Resize(cols, rows uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.resize == nil {
		return io.ErrClosedPipe
	}
	return s.resize(cols, rows)
}

// Close terminates the PTY session.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	fn := s.close
	s.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}

// streamWithCoalescing reads r in chunks, writes immediately to Scrollback,
// and flushes batched output to onChunk every 16ms to avoid GC & WebSocket churn.
func streamWithCoalescing(termID string, r io.Reader, rb *RingBuffer, onChunk ChunkCallback) {
	buf := make([]byte, 32*1024)
	type readMsg struct {
		data []byte
		err  error
	}
	ch := make(chan readMsg, 16)

	go func() {
		defer close(ch)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				ch <- readMsg{data: cp}
			}
			if err != nil {
				ch <- readMsg{err: err}
				return
			}
		}
	}()

	var pending []byte
	var latestOffset uint64
	ticker := time.NewTicker(16 * time.Millisecond)
	defer ticker.Stop()

	flush := func() {
		if len(pending) == 0 {
			return
		}
		if onChunk != nil {
			out := make([]byte, len(pending))
			copy(out, pending)
			onChunk(termID, latestOffset, out)
		}
		pending = pending[:0]
	}

	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				flush()
				return
			}
			if len(msg.data) > 0 {
				latestOffset = rb.Write(msg.data)
				pending = append(pending, msg.data...)
				if len(pending) >= 64*1024 {
					flush()
				}
			}
			if msg.err != nil {
				flush()
				return
			}
		case <-ticker.C:
			flush()
		}
	}
}
