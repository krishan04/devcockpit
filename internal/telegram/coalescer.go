package telegram

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ActiveState/vt10x"
	"github.com/devcockpit/devcockpit/internal/security"
)

const (
	// Telegram editMessageText is limited to ~1 edit/sec per chat.
	MinEditInterval   = 1100 * time.Millisecond
	MaxTelegramRunes  = 3800
	altScreenSequence = "\x1b[?1049h"
)

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07`)

// Coalescer buffers rapid PTY chunks and emits redacted snapshots at >= 1s intervals.
type Coalescer struct {
	mu       sync.Mutex
	buf      strings.Builder
	vstate   *vt10x.State
	inAlt    bool
	lastEmit time.Time
	minEvery time.Duration
	onFlush  func(text string)
}

// NewCoalescer creates a Telegram output coalescer enforcing minEvery >= 1s.
func NewCoalescer(minEvery time.Duration, onFlush func(text string)) *Coalescer {
	if minEvery < time.Second {
		minEvery = MinEditInterval
	}
	return &Coalescer{
		vstate:   &vt10x.State{},
		minEvery: minEvery,
		onFlush:  onFlush,
	}
}

// Append ingests raw PTY bytes, strips/renders TUI state, redacts secrets, and schedules flush.
func (c *Coalescer) Append(raw []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	s := string(raw)
	if strings.Contains(s, altScreenSequence) {
		c.inAlt = true
	}
	if strings.Contains(s, "\x1b[?1049l") {
		c.inAlt = false
	}

	if c.inAlt {
		c.vstate.Lock()
		c.vstate.WriteString(s, 30, 100)
		c.vstate.Unlock()
	} else {
		clean := ansiEscapeRe.ReplaceAllString(s, "")
		c.buf.WriteString(clean)
		if c.buf.Len() > MaxTelegramRunes*2 {
			tail := c.buf.String()
			c.buf.Reset()
			c.buf.WriteString(tail[len(tail)-MaxTelegramRunes:])
		}
	}

	if time.Since(c.lastEmit) >= c.minEvery {
		c.flushLocked()
	}
}

// Tick should be called periodically (e.g. every 1s) to emit pending buffered output.
func (c *Coalescer) Tick() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.lastEmit) >= c.minEvery {
		c.flushLocked()
	}
}

func (c *Coalescer) flushLocked() {
	var text string
	if c.inAlt {
		text = c.vstate.String()
	} else {
		text = c.buf.String()
	}
	text = strings.TrimSpace(security.RedactSecrets(text))
	if text == "" {
		return
	}
	if len(text) > MaxTelegramRunes {
		text = "...\n" + text[len(text)-MaxTelegramRunes:]
	}
	c.lastEmit = time.Now()
	if c.onFlush != nil {
		c.onFlush(text)
	}
}
