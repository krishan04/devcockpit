package ipc

import (
	"bufio"
	"encoding/json"
	"net"
	"sync"
)

// ExtensionEvent carries workspace metadata, agent plan updates, and approval alerts
// from the lightweight IDE companion extension to the Go daemon.
type ExtensionEvent struct {
	Type             string `json:"type"` // "ide_window" | "plan_update" | "approval_needed" | "terminal_meta"
	Workspace        string `json:"workspace,omitempty"`
	PID              uint32 `json:"pid,omitempty"`
	WindowTitle      string `json:"window_title,omitempty"`
	PlanPath         string `json:"plan_path,omitempty"`
	PlanTitle        string `json:"plan_title,omitempty"`
	PlanContent      string `json:"plan_content,omitempty"`
	AgentName        string `json:"agent_name,omitempty"`
	Summary          string `json:"summary,omitempty"`
	CanApproveViaCmd bool   `json:"can_approve_via_cmd,omitempty"`
	TermPID          int    `json:"term_pid,omitempty"`
	TermName         string `json:"term_name,omitempty"`
}

// ExtServer accepts JSON-lines metadata events from the IDE companion extension on localhost.
type ExtServer struct {
	mu      sync.Mutex
	ln      net.Listener
	onEvent func(ExtensionEvent)
}

// StartExtServer listens on 127.0.0.1:<port> (0 = ephemeral) for the IDE companion extension.
func StartExtServer(addr string, onEvent func(ExtensionEvent)) (*ExtServer, string, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, "", err
	}
	srv := &ExtServer{ln: ln, onEvent: onEvent}
	go srv.acceptLoop()
	return srv, ln.Addr().String(), nil
}

// Close shuts down the extension IPC listener.
func (s *ExtServer) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		return s.ln.Close()
	}
	return nil
}

func (s *ExtServer) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *ExtServer) handleConn(conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		var ev ExtensionEvent
		if err := json.Unmarshal(scanner.Bytes(), &ev); err == nil && s.onEvent != nil {
			s.onEvent(ev)
		}
	}
}
