package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/devcockpit/devcockpit/internal/web"
)

// Stateless relay server: forwards opaque E2EE frames between daemon and browser by sessionID.
// The relay never receives the URL #fragment pairing key or decrypted Noise payloads.

type browserConn struct {
	mu   sync.Mutex
	conn *websocket.Conn
}

type relaySession struct {
	mu       sync.Mutex
	daemonMu sync.Mutex
	daemon   *websocket.Conn
	browsers map[string]*browserConn
	daemonCh chan struct{}
}

func newRelaySession() *relaySession {
	return &relaySession{
		browsers: make(map[string]*browserConn),
		daemonCh: make(chan struct{}),
	}
}

type relayHub struct {
	mu       sync.Mutex
	sessions map[string]*relaySession
	upgrader websocket.Upgrader
}

func newRelayHub() *relayHub {
	return &relayHub{
		sessions: make(map[string]*relaySession),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
	}
}

func (h *relayHub) getOrCreate(sid string) *relaySession {
	h.mu.Lock()
	defer h.mu.Unlock()
	sp, ok := h.sessions[sid]
	if !ok {
		sp = newRelaySession()
		h.sessions[sid] = sp
	}
	return sp
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (h *relayHub) handleWS(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sid")
	role := r.URL.Query().Get("role")
	if sid == "" {
		http.Error(w, "missing sid", http.StatusBadRequest)
		return
	}
	if role == "daemon" {
		h.handleDaemonWS(w, r, sid)
		return
	}
	h.handleBrowserWS(w, r, sid)
}

func (h *relayHub) handleClientWS(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("sid")
	if sid == "" {
		http.Error(w, "missing sid", http.StatusBadRequest)
		return
	}
	h.handleBrowserWS(w, r, sid)
}

func (h *relayHub) handleDaemonWS(w http.ResponseWriter, r *http.Request, sid string) {
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	sp := h.getOrCreate(sid)

	sp.mu.Lock()
	if sp.daemon != nil {
		_ = sp.daemon.Close()
	}
	sp.daemon = conn
	select {
	case <-sp.daemonCh:
	default:
		close(sp.daemonCh)
	}
	sp.mu.Unlock()

	defer func() {
		_ = conn.Close()
		sp.mu.Lock()
		if sp.daemon == conn {
			sp.daemon = nil
			sp.daemonCh = make(chan struct{})
			for cid, bc := range sp.browsers {
				bc.mu.Lock()
				_ = bc.conn.Close()
				bc.mu.Unlock()
				delete(sp.browsers, cid)
			}
		}
		empty := sp.daemon == nil && len(sp.browsers) == 0
		sp.mu.Unlock()
		if empty {
			h.mu.Lock()
			delete(h.sessions, sid)
			h.mu.Unlock()
		}
	}()

	for {
		var env struct {
			Type   string `json:"type"`
			ConnID string `json:"conn_id"`
			Data   string `json:"data"`
		}
		if err := conn.ReadJSON(&env); err != nil {
			return
		}
		switch env.Type {
		case "data":
			sp.mu.Lock()
			bc := sp.browsers[env.ConnID]
			sp.mu.Unlock()
			if bc != nil {
				bc.mu.Lock()
				_ = bc.conn.WriteMessage(websocket.TextMessage, []byte(env.Data))
				bc.mu.Unlock()
			}
		case "close":
			sp.mu.Lock()
			bc := sp.browsers[env.ConnID]
			delete(sp.browsers, env.ConnID)
			sp.mu.Unlock()
			if bc != nil {
				bc.mu.Lock()
				_ = bc.conn.Close()
				bc.mu.Unlock()
			}
		}
	}
}

func (h *relayHub) handleBrowserWS(w http.ResponseWriter, r *http.Request, sid string) {
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	sp := h.getOrCreate(sid)

	// Wait up to 5s if daemon is currently connecting
	sp.mu.Lock()
	daemonReady := sp.daemon != nil
	dCh := sp.daemonCh
	sp.mu.Unlock()

	if !daemonReady {
		select {
		case <-dCh:
		case <-time.After(5 * time.Second):
			_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "daemon offline"))
			_ = conn.Close()
			return
		}
	}

	connID := randomHex(16)
	bc := &browserConn{conn: conn}

	sp.mu.Lock()
	sp.browsers[connID] = bc
	daemon := sp.daemon
	sp.mu.Unlock()

	if daemon != nil {
		sp.daemonMu.Lock()
		_ = daemon.WriteJSON(map[string]string{
			"type":    "open",
			"conn_id": connID,
		})
		sp.daemonMu.Unlock()
	}

	defer func() {
		_ = conn.Close()
		sp.mu.Lock()
		delete(sp.browsers, connID)
		d := sp.daemon
		empty := d == nil && len(sp.browsers) == 0
		sp.mu.Unlock()

		if d != nil {
			sp.daemonMu.Lock()
			_ = d.WriteJSON(map[string]string{
				"type":    "close",
				"conn_id": connID,
			})
			sp.daemonMu.Unlock()
		}

		if empty {
			h.mu.Lock()
			delete(h.sessions, sid)
			h.mu.Unlock()
		}
	}()

	for {
		mt, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = mt
		sp.mu.Lock()
		d := sp.daemon
		sp.mu.Unlock()
		if d == nil {
			return
		}

		sp.daemonMu.Lock()
		err = d.WriteJSON(map[string]string{
			"type":    "data",
			"conn_id": connID,
			"data":    string(msg),
		})
		sp.daemonMu.Unlock()
		if err != nil {
			return
		}
	}
}

func main() {
	addr := flag.String("addr", ":8443", "listen address")
	waVerify := flag.String("wa-verify-token", "", "WhatsApp Cloud API webhook verify token (Phase 6)")
	flag.Parse()

	hub := newRelayHub()
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", hub.handleWS)
	mux.HandleFunc("/ws/client", hub.handleClientWS)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/webhooks/whatsapp", whatsappWebhookHandler(*waVerify))
	mux.Handle("/", web.StaticHandler())

	log.Printf("devcockpit-relay listening on %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
