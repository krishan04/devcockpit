package tunnel

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ClientTransport abstracts a client connection (direct WebSocket or multiplexed relay virtual transport).
type ClientTransport interface {
	ReadMessage() (messageType int, p []byte, err error)
	WriteMessage(messageType int, data []byte) error
	WriteJSON(v any) error
	Close() error
}

// RelayEnvelope wraps multiplexed client frames between relay and daemon.
type RelayEnvelope struct {
	Type   string `json:"type"` // "open", "data", "close"
	ConnID string `json:"conn_id"`
	Data   string `json:"data,omitempty"`
}

// RelayClient maintains an outbound WebSocket tunnel to the stateless relay.
// Handshake and session payloads are protected via Noise NK at the application layer.
type RelayClient struct {
	relayURL        string
	sessionID       string
	onClientSession func(connID string, transport ClientTransport)

	mu         sync.Mutex
	writeMu    sync.Mutex
	conn       *websocket.Conn
	transports map[string]*virtualTransport
}

// NewRelayClient creates an outbound relay client.
func NewRelayClient(relayURL, sessionID string, onClientSession func(string, ClientTransport)) *RelayClient {
	return &RelayClient{
		relayURL:        strings.TrimRight(relayURL, "/"),
		sessionID:       sessionID,
		onClientSession: onClientSession,
		transports:      make(map[string]*virtualTransport),
	}
}

func (r *RelayClient) sendEnvelope(env RelayEnvelope) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	r.mu.Lock()
	conn := r.conn
	r.mu.Unlock()
	if conn == nil {
		return io.ErrClosedPipe
	}
	return conn.WriteJSON(env)
}

func (r *RelayClient) removeTransport(connID string) {
	r.mu.Lock()
	delete(r.transports, connID)
	r.mu.Unlock()
}

// Run connects outbound to the relay with exponential backoff until ctx cancels.
func (r *RelayClient) Run(ctx context.Context) {
	if r.relayURL == "" {
		return
	}
	backoff := 1 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		err := r.connectOnce(ctx)
		if err == nil {
			backoff = 1 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
			if backoff < 30*time.Second {
				backoff *= 2
			}
		}
	}
}

func (r *RelayClient) connectOnce(ctx context.Context) error {
	wsScheme := "wss"
	rawURL := r.relayURL
	if strings.HasPrefix(rawURL, "http://") {
		rawURL = "ws://" + strings.TrimPrefix(rawURL, "http://")
	} else if strings.HasPrefix(rawURL, "https://") {
		rawURL = "wss://" + strings.TrimPrefix(rawURL, "https://")
	} else if !strings.HasPrefix(rawURL, "ws://") && !strings.HasPrefix(rawURL, "wss://") {
		rawURL = wsScheme + "://" + rawURL
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	u.Path = "/ws"
	q := u.Query()
	q.Set("sid", r.sessionID)
	q.Set("role", "daemon")
	u.RawQuery = q.Encode()

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, u.String(), nil)
	if err != nil {
		return err
	}

	r.mu.Lock()
	r.conn = conn
	r.mu.Unlock()

	defer func() {
		_ = conn.Close()
		r.mu.Lock()
		if r.conn == conn {
			r.conn = nil
		}
		for cid, vt := range r.transports {
			_ = vt.closeLocal()
			delete(r.transports, cid)
		}
		r.mu.Unlock()
	}()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	for {
		var env RelayEnvelope
		if err := conn.ReadJSON(&env); err != nil {
			return err
		}
		switch env.Type {
		case "open":
			vt := newVirtualTransport(r, env.ConnID)
			r.mu.Lock()
			r.transports[env.ConnID] = vt
			r.mu.Unlock()
			if r.onClientSession != nil {
				go r.onClientSession(env.ConnID, vt)
			}
		case "data":
			r.mu.Lock()
			vt := r.transports[env.ConnID]
			r.mu.Unlock()
			if vt != nil {
				vt.feed([]byte(env.Data))
			}
		case "close":
			r.mu.Lock()
			vt := r.transports[env.ConnID]
			delete(r.transports, env.ConnID)
			r.mu.Unlock()
			if vt != nil {
				_ = vt.closeLocal()
			}
		}
	}
}

type virtualTransport struct {
	relay  *RelayClient
	connID string
	inCh   chan []byte
	closed chan struct{}
	once   sync.Once
}

func newVirtualTransport(relay *RelayClient, connID string) *virtualTransport {
	return &virtualTransport{
		relay:  relay,
		connID: connID,
		inCh:   make(chan []byte, 128),
		closed: make(chan struct{}),
	}
}

func (v *virtualTransport) feed(data []byte) {
	select {
	case <-v.closed:
	case v.inCh <- data:
	}
}

func (v *virtualTransport) ReadMessage() (int, []byte, error) {
	select {
	case data, ok := <-v.inCh:
		if !ok {
			return 0, nil, io.EOF
		}
		return websocket.TextMessage, data, nil
	case <-v.closed:
		return 0, nil, io.EOF
	}
}

func (v *virtualTransport) WriteMessage(messageType int, data []byte) error {
	select {
	case <-v.closed:
		return io.ErrClosedPipe
	default:
	}
	return v.relay.sendEnvelope(RelayEnvelope{
		Type:   "data",
		ConnID: v.connID,
		Data:   string(data),
	})
}

func (v *virtualTransport) WriteJSON(val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	return v.WriteMessage(websocket.TextMessage, raw)
}

func (v *virtualTransport) Close() error {
	var closed bool
	v.once.Do(func() {
		close(v.closed)
		_ = v.relay.sendEnvelope(RelayEnvelope{
			Type:   "close",
			ConnID: v.connID,
		})
		v.relay.removeTransport(v.connID)
		closed = true
	})
	if closed {
		return nil
	}
	return nil
}

func (v *virtualTransport) closeLocal() error {
	v.once.Do(func() {
		close(v.closed)
	})
	return nil
}
