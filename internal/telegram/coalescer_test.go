package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCoalescerRateLimitAndVT10XTextOnly(t *testing.T) {
	var flushes []string
	c := NewCoalescer(1100*time.Millisecond, func(text string) {
		flushes = append(flushes, text)
	})
	c.lastEmit = time.Now().Add(-2 * time.Second)

	c.Append([]byte("\x1b[32mAPI_KEY=sk-1234567890abcdefghijklmnop\x1b[0m\n"))
	c.Append([]byte("second line immediately\n"))

	if len(flushes) != 1 {
		t.Fatalf("expected exactly 1 coalesced flush within 1s window, got %d", len(flushes))
	}
	if strings.Contains(flushes[0], "sk-1234567890") {
		t.Fatalf("expected secret redacted, got %q", flushes[0])
	}
	if strings.Contains(flushes[0], "\x1b[") {
		t.Fatalf("expected ANSI stripped, got %q", flushes[0])
	}

	// Confirm vt10x alt-screen renders text snapshot only (UTF-8 text, no images)
	c.lastEmit = time.Now().Add(-2 * time.Second)
	c.Append([]byte("\x1b[?1049h\x1b[Hhtop-text-screen"))
	if len(flushes) != 2 || !strings.Contains(flushes[1], "htop-text-screen") {
		t.Fatalf("expected text snapshot from vt10x alt screen, got %v", flushes)
	}
}

func TestBotMockedAPIAuthConfirmAndEditRate(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	var editTimes []time.Time
	var sentTexts []string
	var executed []string
	var updatesDelivered bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]
		methods = append(methods, method)

		switch method {
		case "getUpdates":
			if !updatesDelivered {
				updatesDelivered = true
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"result": []map[string]any{
						// Non-paired user -> must be ignored
						{"update_id": 1, "message": map[string]any{"message_id": 10, "from": map[string]any{"id": 99999}, "chat": map[string]any{"id": 99999}, "text": "whoami"}},
						// Paired user sending rm -rf -> must trigger confirmation
						{"update_id": 2, "message": map[string]any{"message_id": 11, "from": map[string]any{"id": 42}, "chat": map[string]any{"id": 42}, "text": "rm -rf /tmp/test"}},
					},
				})
				return
			}
			mu.Unlock()
			<-r.Context().Done()
			mu.Lock()
			return
		case "sendMessage":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if txt, ok := body["text"].(string); ok {
				sentTexts = append(sentTexts, txt)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 100}})
		case "editMessageText":
			editTimes = append(editTimes, time.Now())
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 100}})
		}
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()

	bot := NewBot("test-token", 42, Handlers{
		OnCommand: func(actor, cmd string, confirmed bool) string {
			mu.Lock()
			executed = append(executed, cmd)
			mu.Unlock()
			return ""
		},
	})
	bot.SetAPIBase(srv.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	go bot.Run(ctx)

	// Drive rapid terminal writes through coalescer over 2.2s and confirm <= 1 edit/sec
	c := NewCoalescer(MinEditInterval, func(text string) {
		bot.UpsertLiveOutput(text)
	})
	bot.mu.Lock()
	bot.chatID = 42
	bot.liveMessageID = 100
	bot.mu.Unlock()

	for i := 0; i < 10; i++ {
		c.Append([]byte("rapid output line\n"))
		time.Sleep(220 * time.Millisecond)
	}
	<-ctx.Done()

	mu.Lock()
	defer mu.Unlock()
	if len(executed) != 0 {
		t.Fatalf("expected non-paired user & unconfirmed rm -rf NOT executed, got %v", executed)
	}
	foundConfirm := false
	for _, s := range sentTexts {
		if strings.Contains(s, "Dangerous command detected") {
			foundConfirm = true
		}
	}
	if !foundConfirm {
		t.Fatalf("expected confirmation prompt for rm -rf, got %v (methods=%v, edits=%d)", sentTexts, methods, len(editTimes))
	}
	for _, m := range methods {
		if m == "sendPhoto" || m == "sendDocument" {
			t.Fatalf("unexpected image/file method %s; Telegram must be text-only", m)
		}
	}
	for i := 1; i < len(editTimes); i++ {
		if editTimes[i].Sub(editTimes[i-1]) < 950*time.Millisecond {
			t.Fatalf("editMessageText sent faster than 1/sec: %v", editTimes[i].Sub(editTimes[i-1]))
		}
	}
}
