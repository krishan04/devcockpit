package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/devcockpit/devcockpit/internal/security"
)

const DefaultAPIBase = "https://api.telegram.org"

// Handlers defines daemon callbacks invoked by Telegram commands.
type Handlers struct {
	OnPair           func(chatID, userID int64, code string) error
	OnStatus         func() string
	OnStop           func() string
	OnKeepAwake      func(on bool) string
	OnLock           func() string
	OnRevokeAll      func() string
	OnScreenStart    func() string
	OnScreenStop     func() string
	OnSwitchTerminal func(termID string) string
	OnCommand        func(actor string, cmd string, confirmed bool) string
}

// Bot implements outbound long-polling against the Telegram Bot API.
type Bot struct {
	token       string
	apiBase     string
	allowUserID int64
	client      *http.Client
	handlers    Handlers
	dangerCfg   security.DangerConfig

	mu             sync.Mutex
	chatID         int64
	liveMessageID  int64
	pendingConfirm map[string]string // confirmID -> command
}

// NewBot creates a Telegram Bot adapter.
func NewBot(token string, allowUserID int64, handlers Handlers) *Bot {
	dangerCfg, _ := security.LoadDangerConfig("")
	return &Bot{
		token:          token,
		apiBase:        DefaultAPIBase,
		allowUserID:    allowUserID,
		client:         &http.Client{Timeout: 40 * time.Second},
		handlers:       handlers,
		dangerCfg:      dangerCfg,
		pendingConfirm: make(map[string]string),
	}
}

// SetAPIBase overrides the Telegram Bot API base URL (used for local httptest mocks).
func (b *Bot) SetAPIBase(base string) {
	b.apiBase = strings.TrimRight(base, "/")
}

// SetDangerConfig sets the dangerous command configuration used for chat confirmations.
func (b *Bot) SetDangerConfig(cfg security.DangerConfig) {
	b.mu.Lock()
	b.dangerCfg = cfg
	b.mu.Unlock()
}

// Run starts outbound getUpdates long-polling until ctx is cancelled.
func (b *Bot) Run(ctx context.Context) {
	if b.token == "" {
		return
	}
	var offset int64
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		updates, err := b.getUpdates(ctx, offset)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
				continue
			}
		}
		for _, u := range updates {
			offset = u.UpdateID + 1
			b.handleUpdate(u)
		}
	}
}

// PushText sends a plain notification (e.g., agent approval alert).
func (b *Bot) PushText(text string) {
	b.mu.Lock()
	chatID := b.chatID
	b.mu.Unlock()
	if b.token == "" || chatID == 0 {
		return
	}
	_ = b.sendMessage(chatID, security.RedactSecrets(text), nil)
}

// UpsertLiveOutput edits the pinned live terminal message in-place (>=1s coalesced, text-only).
func (b *Bot) UpsertLiveOutput(text string) {
	b.mu.Lock()
	chatID := b.chatID
	msgID := b.liveMessageID
	b.mu.Unlock()
	if b.token == "" || chatID == 0 {
		return
	}
	formatted := "```\n" + text + "\n```"
	if msgID == 0 {
		id, err := b.sendMessageReturningID(chatID, formatted)
		if err == nil {
			b.mu.Lock()
			b.liveMessageID = id
			b.mu.Unlock()
		}
		return
	}
	_ = b.editMessageText(chatID, msgID, formatted)
}

func (b *Bot) handleUpdate(u tgUpdate) {
	if u.CallbackQuery != nil {
		b.handleCallback(u.CallbackQuery)
		return
	}
	msg := u.Message
	if msg == nil || msg.From == nil {
		return
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}

	if strings.HasPrefix(text, "/pair ") {
		code := strings.TrimSpace(strings.TrimPrefix(text, "/pair "))
		if b.handlers.OnPair != nil {
			if err := b.handlers.OnPair(msg.Chat.ID, msg.From.ID, code); err != nil {
				_ = b.sendMessage(msg.Chat.ID, "Pairing failed: "+err.Error(), nil)
				return
			}
			b.mu.Lock()
			b.allowUserID = msg.From.ID
			b.chatID = msg.Chat.ID
			b.mu.Unlock()
			_ = b.sendMessage(msg.Chat.ID, "Paired! Note: Telegram messages are plaintext on Telegram servers. Use the E2EE Web UI for sensitive secrets.", nil)
		}
		return
	}

	if b.allowUserID == 0 || msg.From.ID != b.allowUserID {
		return
	}
	b.mu.Lock()
	b.chatID = msg.Chat.ID
	dangerCfg := b.dangerCfg
	b.mu.Unlock()

	switch {
	case text == "/status" && b.handlers.OnStatus != nil:
		_ = b.sendMessage(msg.Chat.ID, b.handlers.OnStatus(), nil)
	case text == "/stop" && b.handlers.OnStop != nil:
		_ = b.sendMessage(msg.Chat.ID, b.handlers.OnStop(), nil)
	case strings.HasPrefix(text, "/keepawake") && b.handlers.OnKeepAwake != nil:
		arg := strings.TrimSpace(strings.TrimPrefix(text, "/keepawake"))
		_ = b.sendMessage(msg.Chat.ID, b.handlers.OnKeepAwake(arg != "off"), nil)
	case text == "/lock" && b.handlers.OnLock != nil:
		_ = b.sendMessage(msg.Chat.ID, b.handlers.OnLock(), nil)
	case text == "/revoke" && b.handlers.OnRevokeAll != nil:
		_ = b.sendMessage(msg.Chat.ID, b.handlers.OnRevokeAll(), nil)
	case text == "/screen start" && b.handlers.OnScreenStart != nil:
		_ = b.sendMessage(msg.Chat.ID, b.handlers.OnScreenStart(), nil)
	case text == "/screen stop" && b.handlers.OnScreenStop != nil:
		_ = b.sendMessage(msg.Chat.ID, b.handlers.OnScreenStop(), nil)
	default:
		if dangerous, reason := dangerCfg.Check(text); dangerous {
			cid := fmt.Sprintf("c%d", time.Now().UnixNano())
			b.mu.Lock()
			b.pendingConfirm[cid] = text
			b.mu.Unlock()
			kb := map[string]any{
				"inline_keyboard": [][]map[string]string{{
					{"text": "Confirm Run", "callback_data": "confirm:" + cid},
					{"text": "Cancel", "callback_data": "cancel:" + cid},
				}},
			}
			_ = b.sendMessage(msg.Chat.ID, fmt.Sprintf("Dangerous command detected (%s):\n`%s`\nConfirm execution?", reason, text), kb)
			return
		}
		if b.handlers.OnCommand != nil {
			reply := b.handlers.OnCommand(fmt.Sprintf("tg:%d", msg.From.ID), text, false)
			if reply != "" {
				_ = b.sendMessage(msg.Chat.ID, reply, nil)
			}
		}
	}
}

func (b *Bot) handleCallback(cq *tgCallbackQuery) {
	if cq.From.ID != b.allowUserID {
		return
	}
	data := cq.Data
	switch {
	case strings.HasPrefix(data, "term:") && b.handlers.OnSwitchTerminal != nil:
		reply := b.handlers.OnSwitchTerminal(strings.TrimPrefix(data, "term:"))
		_ = b.sendMessage(cq.Message.Chat.ID, reply, nil)
	case strings.HasPrefix(data, "confirm:"):
		cid := strings.TrimPrefix(data, "confirm:")
		b.mu.Lock()
		cmd, ok := b.pendingConfirm[cid]
		delete(b.pendingConfirm, cid)
		b.mu.Unlock()
		if ok && b.handlers.OnCommand != nil {
			reply := b.handlers.OnCommand(fmt.Sprintf("tg:%d", cq.From.ID), cmd, true)
			_ = b.sendMessage(cq.Message.Chat.ID, reply, nil)
		}
	case strings.HasPrefix(data, "cancel:"):
		cid := strings.TrimPrefix(data, "cancel:")
		b.mu.Lock()
		delete(b.pendingConfirm, cid)
		b.mu.Unlock()
		_ = b.sendMessage(cq.Message.Chat.ID, "Cancelled.", nil)
	}
}

type tgUpdate struct {
	UpdateID      int64            `json:"update_id"`
	Message       *tgMessage       `json:"message"`
	CallbackQuery *tgCallbackQuery `json:"callback_query"`
}

type tgMessage struct {
	MessageID int64   `json:"message_id"`
	From      *tgUser `json:"from"`
	Chat      tgChat  `json:"chat"`
	Text      string  `json:"text"`
}

type tgCallbackQuery struct {
	ID      string     `json:"id"`
	From    tgUser     `json:"from"`
	Message *tgMessage `json:"message"`
	Data    string     `json:"data"`
}

type tgUser struct {
	ID int64 `json:"id"`
}

type tgChat struct {
	ID int64 `json:"id"`
}

func (b *Bot) getUpdates(ctx context.Context, offset int64) ([]tgUpdate, error) {
	url := fmt.Sprintf("%s/bot%s/getUpdates?timeout=25&offset=%d", b.apiBase, b.token, offset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var parsed struct {
		OK     bool       `json:"ok"`
		Result []tgUpdate `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	return parsed.Result, nil
}

func (b *Bot) sendMessage(chatID int64, text string, replyMarkup any) error {
	_, err := b.postJSON("sendMessage", map[string]any{
		"chat_id":      chatID,
		"text":         text,
		"reply_markup": replyMarkup,
	})
	return err
}

func (b *Bot) sendMessageReturningID(chatID int64, text string) (int64, error) {
	raw, err := b.postJSON("sendMessage", map[string]any{
		"chat_id":    chatID,
		"text":       text,
		"parse_mode": "Markdown",
	})
	if err != nil {
		return 0, err
	}
	var res struct {
		Result struct {
			MessageID int64 `json:"message_id"`
		} `json:"result"`
	}
	_ = json.Unmarshal(raw, &res)
	return res.Result.MessageID, nil
}

func (b *Bot) editMessageText(chatID, msgID int64, text string) error {
	_, err := b.postJSON("editMessageText", map[string]any{
		"chat_id":    chatID,
		"message_id": msgID,
		"text":       text,
		"parse_mode": "Markdown",
	})
	return err
}

func (b *Bot) postJSON(method string, body map[string]any) ([]byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/bot%s/%s", b.apiBase, b.token, method)
	resp, err := b.client.Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return buf.Bytes(), nil
}
