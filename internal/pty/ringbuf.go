package pty

import "sync"

// DefaultScrollbackLimit is the fixed 2 MiB scrollback buffer per terminal.
const DefaultScrollbackLimit = 2 * 1024 * 1024

// RingBuffer stores a bounded circular byte history with monotonic offsets
// so disconnected clients can resume without duplicating or dropping output.
type RingBuffer struct {
	mu         sync.RWMutex
	buf        []byte
	cap        int
	baseOffset uint64
	endOffset  uint64
}

// NewRingBuffer creates a RingBuffer with the given byte capacity.
// If capacity <= 0, DefaultScrollbackLimit (2 MiB) is used.
func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = DefaultScrollbackLimit
	}
	return &RingBuffer{
		buf: make([]byte, capacity),
		cap: capacity,
	}
}

// Write appends p to the ring buffer, overwriting oldest bytes if full,
// and returns the new monotonic end offset.
func (r *RingBuffer) Write(p []byte) uint64 {
	if len(p) == 0 {
		r.mu.RLock()
		defer r.mu.RUnlock()
		return r.endOffset
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(p) >= r.cap {
		// Only the final cap bytes fit, aligned to baseOffset % cap.
		tail := p[len(p)-r.cap:]
		r.endOffset += uint64(len(p))
		r.baseOffset = r.endOffset - uint64(r.cap)
		startPos := int(r.baseOffset % uint64(r.cap))
		first := r.cap - startPos
		copy(r.buf[startPos:], tail[:first])
		copy(r.buf[:r.cap-first], tail[first:])
		return r.endOffset
	}

	n := len(p)
	writePos := int(r.endOffset % uint64(r.cap))
	first := r.cap - writePos
	if first >= n {
		copy(r.buf[writePos:writePos+n], p)
	} else {
		copy(r.buf[writePos:], p[:first])
		copy(r.buf[:n-first], p[first:])
	}

	r.endOffset += uint64(n)
	if r.endOffset-r.baseOffset > uint64(r.cap) {
		r.baseOffset = r.endOffset - uint64(r.cap)
	}
	return r.endOffset
}

// ReadFrom returns all available bytes from offset `since` up to current endOffset.
// If `since` predates baseOffset, truncated is true and replay starts at baseOffset.
func (r *RingBuffer) ReadFrom(since uint64) (data []byte, truncated bool, nextOffset uint64) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if since >= r.endOffset {
		return nil, false, r.endOffset
	}
	if since < r.baseOffset {
		truncated = true
		since = r.baseOffset
	}

	count := int(r.endOffset - since)
	out := make([]byte, count)
	startPos := int(since % uint64(r.cap))
	first := r.cap - startPos
	if first >= count {
		copy(out, r.buf[startPos:startPos+count])
	} else {
		copy(out[:first], r.buf[startPos:])
		copy(out[first:], r.buf[:count-first])
	}
	return out, truncated, r.endOffset
}

// Offsets returns the current [baseOffset, endOffset) window.
func (r *RingBuffer) Offsets() (base, end uint64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.baseOffset, r.endOffset
}
