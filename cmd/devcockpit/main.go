package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/devcockpit/devcockpit/internal/config"
	"github.com/devcockpit/devcockpit/internal/installer"
	"github.com/devcockpit/devcockpit/internal/ipc"
	"github.com/devcockpit/devcockpit/internal/power"
	"github.com/devcockpit/devcockpit/internal/pty"
	"github.com/devcockpit/devcockpit/internal/rtc"
	"github.com/devcockpit/devcockpit/internal/security"
	"github.com/devcockpit/devcockpit/internal/telegram"
	"github.com/devcockpit/devcockpit/internal/tunnel"
	"github.com/devcockpit/devcockpit/internal/web"
	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
)

type clientSession struct {
	mu        sync.Mutex
	transport tunnel.ClientTransport
	deviceID  string
	noise     *security.NoiseChannel
}

func (c *clientSession) sendEncryptedJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	pkt := c.noise.Seal(raw)
	return c.transport.WriteJSON(map[string]string{
		"type":    "nk_data",
		"pkt_b64": base64.RawURLEncoding.EncodeToString(pkt),
	})
}

type daemonState struct {
	mu          sync.RWMutex
	cfg         *config.Config
	identity    *security.IdentityKey
	devices     *security.DeviceStore
	dangerCfg   security.DangerConfig
	pairing     *security.Pairing
	audit       *security.AuditLogger
	wake        *power.WakeManager
	sidecar     *ipc.SidecarBridge
	tgBot       *telegram.Bot
	tgCoalescer *telegram.Coalescer

	terms        map[string]*pty.Session
	activeTerm   string
	workspaceCWD string
	nextTermSeq  int
	clients      map[tunnel.ClientTransport]*clientSession
	peers        map[*rtc.PeerSession]struct{}
	peerByTr     map[tunnel.ClientTransport]*rtc.PeerSession
	plans        map[string]PlanItem
	idePID       uint32
	ideTitle     string
	screenOn     bool
	controlOn    bool
}

type PlanItem struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	Project   string `json:"project,omitempty"`
	Source    string `json:"source,omitempty"`
	Content   string `json:"content"`
	UpdatedAt int64  `json:"updated_at"`
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `devcockpit — Monitor and control your IDE terminals, plans, and screen remotely.

Usage:
  devcockpit [flags]                 Start daemon in foreground for current workspace
  devcockpit <command> [args]        Run a subcommand

Commands:
  pair, code                         Generate a fresh single-use 6-digit pairing code (for adding another device)
  devices                            List paired browser devices and their status
  revoke <device-id>                 Disconnect and revoke a specific paired device
  status                             Show active session, terminal, client, and screen share status
  stop                               Stop the active background daemon
  lock                               Kill switch: stop screen share, disable control, revoke all devices
  wrap-shell                         Attach the current terminal PTY to the active devcockpit session
  online                             Initialize (if needed), start daemon, and open a Cloudflare Quick Tunnel
  init                               Install shell hook, IDE extension, and optional Telegram config
  uninstall                          Remove shell hook and local state
  help                               Show this help message

Flags:
`)
	flag.PrintDefaults()
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "help", "-h", "--help":
			printUsage()
			return
		case "init":
			runInit()
			return
		case "uninstall":
			runUninstall()
			return
		case "lock":
			runLockOfflineOrLive()
			return
		case "status":
			runControlCmd("status")
			return
		case "stop":
			runControlCmd("stop")
			return
		case "devices":
			runListDevices()
			return
		case "pair", "code":
			runControlCmd("pair")
			return
		case "revoke":
			if len(os.Args) < 3 {
				fmt.Fprintln(os.Stderr, "Usage: devcockpit revoke <device-id>")
				os.Exit(1)
			}
			runRevokeDevice(os.Args[2])
			return
		case "wrap-shell":
			runWrapShell()
			return
		case "online":
			runOnline(os.Args[2:])
			return
		}
	}

	flag.Usage = printUsage
	daemonFlag := flag.Bool("daemon", false, "run in background")
	relayFlag := flag.String("relay", config.DefaultRelayURL, "relay WebSocket URL (empty disables relay)")
	listenFlag := flag.String("listen", "127.0.0.1:7433", "local Web UI listen address")
	flag.Parse()

	if *daemonFlag && os.Getenv("DEVCOCKPIT_DAEMONIZED") != "1" {
		args := make([]string, 0, len(os.Args))
		for _, a := range os.Args[1:] {
			if a != "--daemon" {
				args = append(args, a)
			}
		}
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(os.Environ(), "DEVCOCKPIT_DAEMONIZED=1")
		if err := cmd.Start(); err != nil {
			log.Fatalf("failed to start daemon: %v", err)
		}
		fmt.Printf("devcockpit started in background (pid %d)\n", cmd.Process.Pid)
		return
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	runDaemon(ctx, cancel, daemonOptions{
		listenAddr: *listenFlag,
		relayURL:   *relayFlag,
		relaySet:   isFlagPassed("relay"),
	})
}

type daemonOptions struct {
	listenAddr string
	relayURL   string
	relaySet   bool
	onReady    func(ctx context.Context, actualAddr string, pairing *security.Pairing)
}

func runDaemon(ctx context.Context, cancel context.CancelFunc, opts daemonOptions) {
	cfg, err := config.Load("")
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if opts.relaySet {
		cfg.RelayURL = opts.relayURL
	}

	identity, err := security.LoadOrCreateIdentityKey("")
	if err != nil {
		log.Fatalf("identity key: %v", err)
	}
	devices, err := security.LoadDeviceStore("")
	if err != nil {
		log.Fatalf("device store: %v", err)
	}
	dangerCfg, _ := security.LoadDangerConfig("")

	audit, err := security.NewAuditLogger("")
	if err != nil {
		log.Fatalf("audit logger: %v", err)
	}

	pairing, err := security.GeneratePairing(identity, security.PairingTTL)
	if err != nil {
		log.Fatalf("pairing: %v", err)
	}

	wake := power.NewWakeManager(cfg.LowBatteryPct)
	wake.SetEnabled(cfg.KeepAwake)
	go wake.StartMonitor(ctx)

	cwd, _ := os.Getwd()
	st := &daemonState{
		cfg:          cfg,
		identity:     identity,
		devices:      devices,
		dangerCfg:    dangerCfg,
		pairing:      pairing,
		audit:        audit,
		wake:         wake,
		terms:        make(map[string]*pty.Session),
		workspaceCWD: cwd,
		nextTermSeq:  2,
		clients:      make(map[tunnel.ClientTransport]*clientSession),
		peers:        make(map[*rtc.PeerSession]struct{}),
		peerByTr:     make(map[tunnel.ClientTransport]*rtc.PeerSession),
		plans:        make(map[string]PlanItem),
	}

	st.sidecar = ipc.NewSidecarBridge(
		"",
		func(ptsNs uint64, isKey bool, annexB []byte) {
			st.mu.RLock()
			peers := make([]*rtc.PeerSession, 0, len(st.peers))
			for p := range st.peers {
				peers = append(peers, p)
			}
			st.mu.RUnlock()
			for _, p := range peers {
				_ = p.WriteH264Sample(annexB, 33*time.Millisecond)
			}
		},
		func() {
			st.setTakeControl(false)
			st.broadcastJSON(map[string]any{"type": "take_control", "enabled": false})
		},
		func(status byte) {
			if status == 2 {
				st.broadcastJSON(map[string]any{
					"type":  "screen_error",
					"error": "Target IDE window not found. Please ensure Antigravity or VS Code is open.",
				})
				st.stopScreenShare()
			} else if status == 3 {
				st.broadcastJSON(map[string]any{
					"type":  "screen_error",
					"error": "macOS Screen Recording permission required. Please grant permission in System Settings -> Privacy & Security -> Screen Recording.",
				})
				st.stopScreenShare()
			} else if status == 4 {
				st.broadcastJSON(map[string]any{
					"type":  "screen_error",
					"error": "macOS Accessibility permission required for remote control. Please grant permission in System Settings -> Privacy & Security -> Accessibility.",
				})
			} else if status != 1 {
				st.stopScreenShare()
			}
		},
	)

	st.tgCoalescer = telegram.NewCoalescer(telegram.MinEditInterval, func(text string) {
		if st.tgBot != nil {
			st.tgBot.UpsertLiveOutput(text)
		}
	})

	if cfg.TelegramToken != "" {
		st.tgBot = telegram.NewBot(cfg.TelegramToken, cfg.TelegramUserID, telegram.Handlers{
			OnPair: func(chatID, userID int64, code string) error {
				st.mu.RLock()
				p := st.pairing
				st.mu.RUnlock()
				if err := p.ConsumeCode(code); err != nil {
					return err
				}
				cfg.TelegramUserID = userID
				return cfg.Save()
			},
			OnStatus: st.statusText,
			OnStop: func() string {
				st.stopScreenShare()
				return "Screen share stopped."
			},
			OnKeepAwake: func(on bool) string {
				cfg.KeepAwake = on
				_ = cfg.Save()
				wake.SetEnabled(on)
				if on {
					return "Wake lock enabled while remote sessions are connected (releases on low battery)."
				}
				return "Wake lock disabled."
			},
			OnLock: func() string {
				st.lockAll()
				return "Locked: screen share stopped, remote input disabled, all devices revoked."
			},
			OnRevokeAll: func() string {
				st.lockAll()
				return "All paired devices revoked."
			},
			OnScreenStart: func() string {
				if err := st.startScreenShare(); err != nil {
					return "Failed to start screen share: " + err.Error()
				}
				st.mu.RLock()
				sid := st.pairing.SessionID
				st.mu.RUnlock()
				return fmt.Sprintf("Screen share active. Open your paired Web UI: http://%s/s/%s", opts.listenAddr, sid)
			},
			OnScreenStop: func() string {
				st.stopScreenShare()
				return "Screen share stopped."
			},
			OnCommand: func(actor, cmd string, confirmed bool) string {
				st.mu.RLock()
				tid := st.activeTerm
				sess := st.terms[tid]
				st.mu.RUnlock()
				if sess == nil {
					return "No active terminal."
				}
				_, _ = sess.WriteInput([]byte(cmd + "\n"))
				_ = st.audit.Log(security.AuditEntry{
					Channel:   "telegram",
					Actor:     actor,
					TermID:    tid,
					Command:   cmd,
					Confirmed: confirmed,
					Status:    "executed",
				})
				return ""
			},
		})
		st.tgBot.SetDangerConfig(dangerCfg)
		go st.tgBot.Run(ctx)
	}

	// Extension IPC server
	extSrv, extAddr, err := ipc.StartExtServer("127.0.0.1:0", func(ev ipc.ExtensionEvent) {
		switch ev.Type {
		case "ide_window":
			st.mu.Lock()
			st.idePID = ev.PID
			st.ideTitle = ev.WindowTitle
			st.mu.Unlock()
		case "plan_update":
			st.recordPlanUpdate(ev.PlanPath, ev.PlanTitle, ev.PlanContent, ev.Workspace, time.Now().UnixMilli())
		case "approval_needed":
			if st.tgBot != nil {
				st.tgBot.PushText(fmt.Sprintf("Agent %s needs approval: %s", ev.AgentName, ev.Summary))
			}
		}
	})
	if err == nil {
		defer extSrv.Close()
		if dir, err := config.Dir(); err == nil {
			_ = os.MkdirAll(dir, 0o700)
			_ = os.WriteFile(filepath.Join(dir, "ext.addr"), []byte(extAddr), 0o600)
		}
	}

	if err := st.spawnWorkspaceTerm("t1", cwd); err != nil {
		log.Fatalf("spawn shell: %v", err)
	}
	go startPlanScanner(ctx, st, cwd)

	// Local control socket for devcockpit status / stop / lock / devices / revoke / pair
	ctrlSock := controlSocketPath()
	_ = os.MkdirAll(filepath.Dir(ctrlSock), 0o700)
	_ = os.Remove(ctrlSock)
	if ln, err := net.Listen("unix", ctrlSock); err == nil {
		defer func() {
			_ = ln.Close()
			_ = os.Remove(ctrlSock)
		}()
		go st.serveControl(ln, cancel)
	}

	// Local PTY hook socket for `devcockpit wrap-shell` terminals
	ptySock := ptySocketPath()
	_ = os.MkdirAll(filepath.Dir(ptySock), 0o700)
	_ = os.Remove(ptySock)
	if ptyLn, err := net.Listen("unix", ptySock); err == nil {
		defer func() {
			_ = ptyLn.Close()
			_ = os.Remove(ptySock)
		}()
		go st.servePTYHook(ptyLn)
	}

	// Outbound relay tunnel (skipped when --relay "")
	if cfg.RelayURL != "" {
		rc := tunnel.NewRelayClient(cfg.RelayURL, pairing.SessionID, func(connID string, tr tunnel.ClientTransport) {
			st.handleClientTransport(tr)
		})
		go rc.Run(ctx)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/idpub", func(w http.ResponseWriter, r *http.Request) {
		st.mu.RLock()
		sid := st.pairing.SessionID
		st.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id_pub":     base64.RawURLEncoding.EncodeToString(identity.Public[:]),
			"session_id": sid,
		})
	})
	mux.HandleFunc("/ws/client", st.handleClientWS)
	mux.Handle("/", web.StaticHandler())

	ln, err := net.Listen("tcp", opts.listenAddr)
	if err != nil {
		log.Fatalf("listen %s: %v", opts.listenAddr, err)
	}
	actualAddr := ln.Addr().String()
	srv := &http.Server{Handler: mux}
	go func() {
		<-ctx.Done()
		st.stopScreenShare()
		_ = srv.Close()
	}()

	localPairURL := pairing.PairingURL("http://" + actualAddr)
	fmt.Printf("devcockpit workspace: %s\n", cwd)
	fmt.Printf("Local Web UI (Noise NK static pubkey in #fragment): %s\n", localPairURL)
	fmt.Printf("Pairing code (single-use, 5m, 5 attempts max): %s\n", pairing.Code)
	fmt.Println("To pair another device later: run 'devcockpit pair' in another terminal (or click '+ Pair Device' in the Web UI).")
	if cfg.RelayURL != "" {
		relayWebURL := pairing.PairingURL(formatRelayBaseURL(cfg.RelayURL))
		fmt.Printf("Relay Web UI (Noise NK static pubkey in #fragment): %s\n", relayWebURL)
	} else {
		fmt.Println("Relay disabled (local mode)")
	}

	if opts.onReady != nil {
		go opts.onReady(ctx, actualAddr, pairing)
	}

	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatalf("http server: %v", err)
	}
}

func isFlagPassed(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func (s *daemonState) refreshPairingCode() (*security.Pairing, error) {
	p, err := security.GeneratePairing(s.identity, security.PairingTTL)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.pairing != nil && s.pairing.SessionID != "" {
		// Preserve active SessionID so existing relay tunnels and URLs keep routing.
		p.SessionID = s.pairing.SessionID
	}
	s.pairing = p
	s.mu.Unlock()
	return p, nil
}

func (s *daemonState) spawnWorkspaceTerm(id, cwd string) error {
	sess, err := pty.SpawnAndWrap(pty.SpawnConfig{
		ID:  id,
		CWD: cwd,
		OnChunk: func(termID string, offset uint64, data []byte) {
			redacted := security.RedactBytes(data)
			s.broadcastJSON(map[string]any{
				"type":     "term_data",
				"term_id":  termID,
				"offset":   offset,
				"data_b64": base64.StdEncoding.EncodeToString(redacted),
			})
			if s.tgCoalescer != nil {
				s.tgCoalescer.Append(redacted)
			}
		},
		OnExit: func(termID string, code int) {
			s.mu.Lock()
			delete(s.terms, termID)
			if s.activeTerm == termID {
				s.activeTerm = ""
				for tid := range s.terms {
					s.activeTerm = tid
					break
				}
			}
			s.mu.Unlock()
			s.broadcastTerminalsList()
		},
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.terms[id] = sess
	if s.activeTerm == "" {
		s.activeTerm = id
	}
	s.mu.Unlock()
	return nil
}

func formatRelayBaseURL(relayURL string) string {
	raw := relayURL
	if strings.HasPrefix(raw, "wss://") {
		raw = "https://" + strings.TrimPrefix(raw, "wss://")
	} else if strings.HasPrefix(raw, "ws://") {
		raw = "http://" + strings.TrimPrefix(raw, "ws://")
	} else if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		raw = "https://" + raw
	}
	return strings.TrimRight(raw, "/")
}

var wsUpgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

func (s *daemonState) handleClientWS(w http.ResponseWriter, r *http.Request) {
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	s.handleClientTransport(conn)
}

func (s *daemonState) handleClientTransport(tr tunnel.ClientTransport) {
	defer tr.Close()

	// Step 1: Require Noise NK handshake (nk_hello) before accepting any session messages
	_, helloRaw, err := tr.ReadMessage()
	if err != nil {
		return
	}
	var hello struct {
		Type    string `json:"type"`
		Msg1B64 string `json:"msg1_b64"`
	}
	if err := json.Unmarshal(helloRaw, &hello); err != nil || hello.Type != "nk_hello" {
		return
	}
	msg1, err := base64.RawURLEncoding.DecodeString(hello.Msg1B64)
	if err != nil {
		return
	}

	var authedDeviceID string
	msg2, noiseCh, err := security.NoiseNKRespond(s.identity, msg1, func(p1 []byte) ([]byte, error) {
		var authReq struct {
			Code      string `json:"code"`
			Name      string `json:"name"`
			DeviceID  string `json:"device_id"`
			DeviceKey string `json:"device_key"`
		}
		if err := json.Unmarshal(p1, &authReq); err != nil {
			return nil, err
		}
		if authReq.Code != "" {
			s.mu.RLock()
			p := s.pairing
			s.mu.RUnlock()
			if err := p.ConsumeCode(authReq.Code); err != nil {
				return nil, err
			}
			ttl := time.Duration(s.cfg.DeviceTTLDays) * 24 * time.Hour
			rec, err := s.devices.RegisterDevice(authReq.Name, ttl)
			if err != nil {
				return nil, err
			}
			authedDeviceID = rec.ID
			return json.Marshal(map[string]any{
				"device_id":  rec.ID,
				"device_key": rec.KeyHex,
				"expires_at": rec.ExpiresAt,
			})
		}
		rec, err := s.devices.Authenticate(authReq.DeviceID, authReq.DeviceKey, time.Now().UTC())
		if err != nil {
			return nil, err
		}
		authedDeviceID = rec.ID
		return json.Marshal(map[string]any{
			"device_id":  rec.ID,
			"expires_at": rec.ExpiresAt,
		})
	})
	if err != nil {
		_ = tr.WriteJSON(map[string]string{"type": "nk_error", "error": err.Error()})
		return
	}

	if err := tr.WriteJSON(map[string]string{
		"type":     "nk_welcome",
		"msg2_b64": base64.RawURLEncoding.EncodeToString(msg2),
	}); err != nil {
		return
	}

	cs := &clientSession{
		transport: tr,
		deviceID:  authedDeviceID,
		noise:     noiseCh,
	}

	s.mu.Lock()
	s.clients[tr] = cs
	s.wake.SetConnectedSessions(len(s.clients))
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.clients, tr)
		ps := s.peerByTr[tr]
		delete(s.peerByTr, tr)
		if ps != nil {
			delete(s.peers, ps)
			_ = ps.Close()
		}
		activePeers := len(s.peers)
		s.wake.SetConnectedSessions(len(s.clients))
		s.mu.Unlock()
		if activePeers == 0 {
			s.stopScreenShare()
		}
	}()

	s.sendTerminalsList(cs)
	s.sendPlansSnapshot(cs)

	for {
		_, envRaw, err := tr.ReadMessage()
		if err != nil {
			return
		}
		var env struct {
			Type   string `json:"type"`
			PktB64 string `json:"pkt_b64"`
		}
		if err := json.Unmarshal(envRaw, &env); err != nil || env.Type != "nk_data" {
			return
		}
		pkt, err := base64.RawURLEncoding.DecodeString(env.PktB64)
		if err != nil {
			return
		}
		raw, err := cs.noise.Open(pkt)
		if err != nil {
			// Tampered or replayed ciphertext -> terminate connection immediately
			return
		}

		var msg struct {
			Type        string                     `json:"type"`
			TermID      string                     `json:"term_id"`
			Data        string                     `json:"data"`
			Cols        uint16                     `json:"cols"`
			Rows        uint16                     `json:"rows"`
			Offsets     map[string]uint64          `json:"offsets"`
			Enabled     bool                       `json:"enabled"`
			X           float32                    `json:"x"`
			Y           float32                    `json:"y"`
			Button      uint8                      `json:"button"`
			Action      uint8                      `json:"action"`
			KeyCode     uint16                     `json:"key_code"`
			Modifiers   uint8                      `json:"mods"`
			UTF8        string                     `json:"utf8"`
			SDP         *webrtc.SessionDescription `json:"sdp"`
			Fingerprint string                     `json:"fingerprint"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "resume":
			for tid, off := range msg.Offsets {
				s.mu.RLock()
				sess := s.terms[tid]
				s.mu.RUnlock()
				if sess != nil {
					if data, trunc, next := sess.Scrollback.ReadFrom(off); len(data) > 0 || trunc {
						redacted := security.RedactBytes(data)
						_ = cs.sendEncryptedJSON(map[string]any{
							"type":      "term_data",
							"term_id":   tid,
							"offset":    next,
							"truncated": trunc,
							"data_b64":  base64.StdEncoding.EncodeToString(redacted),
						})
					}
				}
			}
		case "term_input":
			s.mu.RLock()
			sess := s.terms[msg.TermID]
			s.mu.RUnlock()
			if sess != nil {
				if _, err := sess.WriteInput([]byte(msg.Data)); err != nil {
					log.Printf("term_input write err (%s): %v", msg.TermID, err)
				}
				_ = s.audit.Log(security.AuditEntry{
					Channel: "web",
					Actor:   cs.deviceID,
					TermID:  msg.TermID,
					Command: msg.Data,
					Status:  "input",
				})
			}
		case "term_resize":
			if msg.Cols > 0 && msg.Rows > 0 {
				s.mu.RLock()
				sess := s.terms[msg.TermID]
				s.mu.RUnlock()
				if sess != nil {
					_ = sess.Resize(msg.Cols, msg.Rows)
				}
			}
		case "term_create":
			s.mu.Lock()
			seq := s.nextTermSeq
			if seq <= 1 {
				seq = 2
			}
			for {
				cand := fmt.Sprintf("t%d", seq)
				if _, exists := s.terms[cand]; !exists {
					s.nextTermSeq = seq + 1
					break
				}
				seq++
			}
			newID := fmt.Sprintf("t%d", seq)
			cwd := s.workspaceCWD
			s.mu.Unlock()
			if err := s.spawnWorkspaceTerm(newID, cwd); err != nil {
				_ = cs.sendEncryptedJSON(map[string]any{
					"type":  "term_error",
					"error": err.Error(),
				})
				continue
			}
			_ = s.audit.Log(security.AuditEntry{
				Channel: "web",
				Actor:   cs.deviceID,
				TermID:  newID,
				Command: "term_create",
				Status:  "created",
			})
			s.broadcastTerminalsList()
			_ = cs.sendEncryptedJSON(map[string]any{
				"type":    "term_created",
				"term_id": newID,
			})
		case "term_close":
			if msg.TermID == "" {
				continue
			}
			s.mu.Lock()
			sess := s.terms[msg.TermID]
			if sess != nil {
				delete(s.terms, msg.TermID)
				if s.activeTerm == msg.TermID {
					s.activeTerm = ""
					for tid := range s.terms {
						s.activeTerm = tid
						break
					}
				}
			}
			s.mu.Unlock()
			if sess != nil {
				_ = sess.Close()
				_ = s.audit.Log(security.AuditEntry{
					Channel: "web",
					Actor:   cs.deviceID,
					TermID:  msg.TermID,
					Command: "term_close",
					Status:  "closed",
				})
				s.broadcastTerminalsList()
			}
		case "request_pair_code":
			p, err := s.refreshPairingCode()
			if err != nil {
				_ = cs.sendEncryptedJSON(map[string]any{
					"type":  "pair_code_error",
					"error": err.Error(),
				})
				continue
			}
			_ = s.audit.Log(security.AuditEntry{
				Channel: "web",
				Actor:   cs.deviceID,
				Command: "request_pair_code",
				Status:  "issued",
			})
			_ = cs.sendEncryptedJSON(map[string]any{
				"type":       "new_pair_code",
				"code":       p.Code,
				"expires_in": int(security.PairingTTL.Seconds()),
			})
		case "screen_start":
			if err := s.startScreenShare(); err != nil {
				_ = cs.sendEncryptedJSON(map[string]any{
					"type":  "screen_error",
					"error": err.Error(),
				})
			}
		case "rtc_offer":
			if msg.SDP == nil {
				continue
			}
			ps, err := rtc.NewPeerSession(cs.deviceID, nil, cs.noise)
			if err != nil {
				_ = cs.sendEncryptedJSON(map[string]any{
					"type":  "screen_error",
					"error": "peer creation failed: " + err.Error(),
				})
				continue
			}
			ansSig, err := ps.AcceptOfferSignal(rtc.SignedSignal{
				Type:        "offer",
				SDP:         msg.SDP,
				Fingerprint: msg.Fingerprint,
			})
			if err != nil {
				_ = ps.Close()
				_ = cs.sendEncryptedJSON(map[string]any{
					"type":  "screen_error",
					"error": "offer rejected: " + err.Error(),
				})
				continue
			}
			s.mu.Lock()
			s.peers[ps] = struct{}{}
			s.peerByTr[tr] = ps
			s.mu.Unlock()

			if err := s.startScreenShare(); err != nil {
				_ = cs.sendEncryptedJSON(map[string]any{
					"type":  "screen_error",
					"error": err.Error(),
				})
			} else {
				_ = s.sidecar.ForceKeyframe()
			}

			_ = cs.sendEncryptedJSON(map[string]any{
				"type":        "rtc_answer",
				"sdp":         ansSig.SDP,
				"fingerprint": ansSig.Fingerprint,
			})
		case "screen_stop":
			s.mu.Lock()
			ps := s.peerByTr[tr]
			delete(s.peerByTr, tr)
			if ps != nil {
				delete(s.peers, ps)
				_ = ps.Close()
			}
			activePeers := len(s.peers)
			s.mu.Unlock()
			if activePeers == 0 {
				s.stopScreenShare()
			}
		case "take_control":
			s.setTakeControl(msg.Enabled)
		case "mouse":
			s.mu.RLock()
			ctrl := s.controlOn
			s.mu.RUnlock()
			if ctrl {
				_ = s.sidecar.SendMouse(msg.X, msg.Y, msg.Button, msg.Action, 0)
			}
		case "key":
			s.mu.RLock()
			ctrl := s.controlOn
			s.mu.RUnlock()
			if ctrl {
				_ = s.sidecar.SendKey(msg.KeyCode, msg.Modifiers, msg.Action, msg.UTF8)
			}
		case "lock":
			s.lockAll()
		}
	}
}

// validateMarkdownPlan verifies that an incoming plan file is a non-empty, valid UTF-8 .md document.
func validateMarkdownPlan(path, content string) error {
	if !strings.HasSuffix(strings.ToLower(strings.TrimSpace(path)), ".md") {
		return fmt.Errorf("plan path %q is not a .md file", path)
	}
	if !utf8.ValidString(content) {
		return fmt.Errorf("plan %q contains invalid UTF-8", path)
	}
	if strings.ContainsRune(content, '\x00') {
		return fmt.Errorf("plan %q contains null bytes", path)
	}
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("plan %q is empty", path)
	}
	return nil
}

func (s *daemonState) recordPlanUpdate(path, title, content, workspaceHint string, updatedAt int64) {
	if err := validateMarkdownPlan(path, content); err != nil {
		log.Printf("skipping invalid plan: %v", err)
		return
	}
	if updatedAt <= 0 {
		updatedAt = time.Now().UnixMilli()
	}
	ws := workspaceHint
	if ws == "" {
		ws = s.workspaceCWD
	}
	project, source := inferPlanProject(path, content, ws)
	redacted := security.RedactSecrets(content)
	planObj := PlanItem{
		Path:      path,
		Title:     title,
		Project:   project,
		Source:    source,
		Content:   redacted,
		UpdatedAt: updatedAt,
	}
	s.mu.Lock()
	if s.plans == nil {
		s.plans = make(map[string]PlanItem)
	}
	s.plans[path] = planObj
	s.mu.Unlock()

	s.broadcastJSON(map[string]any{
		"type": "plan_update",
		"plan": planObj,
	})
}

func (s *daemonState) sendPlansSnapshot(cs *clientSession) {
	s.mu.RLock()
	plansList := make([]PlanItem, 0, len(s.plans))
	for _, p := range s.plans {
		plansList = append(plansList, p)
	}
	s.mu.RUnlock()

	// Sort newest first (descending by UpdatedAt)
	sort.Slice(plansList, func(i, j int) bool {
		return plansList[i].UpdatedAt > plansList[j].UpdatedAt
	})

	// Return up to latest 200 plans
	if len(plansList) > 200 {
		plansList = plansList[:200]
	}

	for _, p := range plansList {
		_ = cs.sendEncryptedJSON(map[string]any{
			"type": "plan_update",
			"plan": p,
		})
	}
}

func startPlanScanner(ctx context.Context, st *daemonState, workspaceDir string) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	seenMtime := make(map[string]time.Time)

	scanDir := func(root string, maxDepth int) {
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			if strings.Count(rel, string(filepath.Separator)) > maxDepth {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if info.IsDir() {
				base := info.Name()
				if base == "node_modules" || base == ".git" || base == ".build" || base == "dist" {
					return filepath.SkipDir
				}
				return nil
			}
			lower := strings.ToLower(info.Name())
			if strings.HasSuffix(lower, ".md") && (strings.Contains(lower, "plan") || strings.Contains(lower, "walkthrough")) {
				if oldMtime, ok := seenMtime[path]; !ok || info.ModTime().After(oldMtime) {
					seenMtime[path] = info.ModTime()
					if data, err := os.ReadFile(path); err == nil {
						content := string(data)
						if len(content) > 64*1024 {
							content = content[:64*1024]
						}
						st.recordPlanUpdate(path, info.Name(), content, workspaceDir, info.ModTime().UnixMilli())
					}
				}
			}
			return nil
		})
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if workspaceDir != "" {
				scanDir(workspaceDir, 4)
			}
			if home, err := os.UserHomeDir(); err == nil {
				brainDir := filepath.Join(home, ".gemini", "antigravity", "brain")
				if fi, err := os.Stat(brainDir); err == nil && fi.IsDir() {
					scanDir(brainDir, 3)
				}
			}
		}
	}
}

func (s *daemonState) terminalsSnapshot() []map[string]any {
	s.mu.RLock()
	ids := make([]string, 0, len(s.terms))
	for id := range s.terms {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	list := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		t := s.terms[id]
		_, end := t.Scrollback.Offsets()
		list = append(list, map[string]any{"id": id, "title": t.Title, "cwd": t.CWD, "offset": end})
	}
	s.mu.RUnlock()
	return list
}

func (s *daemonState) sendTerminalsList(cs *clientSession) {
	_ = cs.sendEncryptedJSON(map[string]any{"type": "terminals", "terminals": s.terminalsSnapshot()})
}

func (s *daemonState) broadcastTerminalsList() {
	s.broadcastJSON(map[string]any{"type": "terminals", "terminals": s.terminalsSnapshot()})
}

func (s *daemonState) servePTYHook(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go s.handleWrappedShellConn(conn)
	}
}

func (s *daemonState) handleWrappedShellConn(conn net.Conn) {
	defer conn.Close()
	hdr := make([]byte, 5)
	if _, err := io.ReadFull(conn, hdr); err != nil || hdr[0] != ptyFrameHello {
		return
	}
	helloLen := binary.BigEndian.Uint32(hdr[1:5])
	if helloLen == 0 || helloLen > 64*1024 {
		return
	}
	helloBuf := make([]byte, helloLen)
	if _, err := io.ReadFull(conn, helloBuf); err != nil {
		return
	}
	parts := strings.SplitN(string(helloBuf), "|", 3)
	termID := parts[0]
	title := termID
	cwd := ""
	if len(parts) == 2 {
		cwd = parts[1]
	} else if len(parts) >= 3 {
		title = parts[1]
		cwd = parts[2]
	}

	var writeMu sync.Mutex
	sess := pty.NewRemoteSession(
		termID,
		title,
		cwd,
		func(p []byte) (int, error) {
			writeMu.Lock()
			defer writeMu.Unlock()
			if err := writePTYFrame(conn, ptyFrameStdin, p); err != nil {
				return 0, err
			}
			return len(p), nil
		},
		func(cols, rows uint16) error {
			writeMu.Lock()
			defer writeMu.Unlock()
			buf := make([]byte, 4)
			binary.BigEndian.PutUint16(buf[0:2], cols)
			binary.BigEndian.PutUint16(buf[2:4], rows)
			return writePTYFrame(conn, ptyFrameResize, buf)
		},
		func() error {
			return conn.Close()
		},
	)

	s.mu.Lock()
	s.terms[termID] = sess
	if s.activeTerm == "" {
		s.activeTerm = termID
	}
	s.mu.Unlock()
	s.broadcastTerminalsList()

	defer func() {
		s.mu.Lock()
		delete(s.terms, termID)
		if s.activeTerm == termID {
			s.activeTerm = ""
			for id := range s.terms {
				s.activeTerm = id
				break
			}
		}
		s.mu.Unlock()
		_ = sess.Close()
		s.broadcastTerminalsList()
	}()

	for {
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		length := binary.BigEndian.Uint32(hdr[1:5])
		if length > 4*1024*1024 {
			return
		}
		body := make([]byte, length)
		if length > 0 {
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
		}
		if hdr[0] == ptyFrameStdout && len(body) > 0 {
			offset := sess.Scrollback.Write(body)
			redacted := security.RedactBytes(body)
			s.broadcastJSON(map[string]any{
				"type":     "term_data",
				"term_id":  termID,
				"offset":   offset,
				"data_b64": base64.StdEncoding.EncodeToString(redacted),
			})
			if s.tgCoalescer != nil {
				s.tgCoalescer.Append(redacted)
			}
		}
	}
}

func (s *daemonState) broadcastJSON(v any) {
	s.mu.RLock()
	clients := make([]*clientSession, 0, len(s.clients))
	for _, cs := range s.clients {
		clients = append(clients, cs)
	}
	s.mu.RUnlock()
	for _, cs := range clients {
		if err := cs.sendEncryptedJSON(v); err != nil {
			log.Printf("broadcast err (%s): %v", cs.deviceID, err)
		}
	}
}

func (s *daemonState) startScreenShare() error {
	s.mu.Lock()
	pid := s.idePID
	title := s.ideTitle
	s.screenOn = true
	s.mu.Unlock()
	return s.sidecar.StartCapture(pid, title, 1600, 1, 30)
}

func (s *daemonState) stopScreenShare() {
	s.mu.Lock()
	s.screenOn = false
	s.controlOn = false
	s.mu.Unlock()
	s.sidecar.StopCapture()
}

func (s *daemonState) setTakeControl(enabled bool) {
	s.mu.Lock()
	s.controlOn = enabled
	s.mu.Unlock()
	_ = s.sidecar.SetControl(enabled)
}

func (s *daemonState) revokeDevice(deviceID string) error {
	if err := s.devices.Revoke(deviceID); err != nil {
		return err
	}
	s.mu.Lock()
	for tr, cs := range s.clients {
		if cs.deviceID == deviceID {
			_ = tr.Close()
			delete(s.clients, tr)
			if ps := s.peerByTr[tr]; ps != nil {
				delete(s.peers, ps)
				delete(s.peerByTr, tr)
				_ = ps.Close()
			}
		}
	}
	for p := range s.peers {
		if p != nil && p.DeviceID == deviceID {
			_ = p.Close()
			delete(s.peers, p)
		}
	}
	s.wake.SetConnectedSessions(len(s.clients))
	s.mu.Unlock()
	return nil
}

func (s *daemonState) lockAll() {
	s.stopScreenShare()
	_ = s.devices.RevokeAll()
	s.mu.Lock()
	for tr := range s.clients {
		_ = tr.Close()
		delete(s.clients, tr)
	}
	for p := range s.peers {
		_ = p.Close()
		delete(s.peers, p)
	}
	s.peerByTr = make(map[tunnel.ClientTransport]*rtc.PeerSession)
	s.wake.SetConnectedSessions(0)
	if p, err := security.GeneratePairing(s.identity, security.PairingTTL); err == nil {
		s.pairing = p
	}
	s.mu.Unlock()
}

func (s *daemonState) statusText() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fmt.Sprintf("Terminals: %d | Clients: %d | ScreenShare: %v | Control: %v | WakeLock: %v",
		len(s.terms), len(s.clients), s.screenOn, s.controlOn, s.wake.IsActive())
}

func controlSocketPath() string {
	home, _ := os.UserHomeDir()
	sum := sha256.Sum256([]byte(home))
	return filepath.Join(os.TempDir(), fmt.Sprintf("dc-%x-ctrl.sock", sum[:6]))
}

func (s *daemonState) serveControl(ln net.Listener, cancel context.CancelFunc) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			line, _ := bufio.NewReader(c).ReadString('\n')
			cmd := strings.TrimSpace(line)
			switch {
			case cmd == "status":
				_, _ = c.Write([]byte(s.statusText() + "\n"))
			case cmd == "pair" || cmd == "code":
				p, err := s.refreshPairingCode()
				if err == nil {
					_, _ = c.Write([]byte(fmt.Sprintf("New pairing code (single-use, 5m): %s\n", p.Code)))
				} else {
					_, _ = c.Write([]byte("error: " + err.Error() + "\n"))
				}
			case cmd == "lock":
				s.lockAll()
				_, _ = c.Write([]byte("locked\n"))
			case cmd == "stop":
				s.stopScreenShare()
				_, _ = c.Write([]byte("stopping\n"))
				cancel()
			case strings.HasPrefix(cmd, "revoke "):
				id := strings.TrimSpace(strings.TrimPrefix(cmd, "revoke "))
				if err := s.revokeDevice(id); err != nil {
					_, _ = c.Write([]byte("error: " + err.Error() + "\n"))
				} else {
					_, _ = c.Write([]byte("revoked " + id + "\n"))
				}
			}
		}(conn)
	}
}

func runControlCmd(cmd string) {
	sock := controlSocketPath()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		if strings.Contains(err.Error(), "connection refused") {
			// Remove orphaned control socket from a previously exited daemon.
			_ = os.Remove(sock)
		}
		fmt.Println("No active devcockpit daemon is running. Start the daemon first with: devcockpit")
		return
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(cmd + "\n"))
	resp, _ := bufio.NewReader(conn).ReadString('\n')
	fmt.Print(resp)
}

func runLockOfflineOrLive() {
	if ds, err := security.LoadDeviceStore(""); err == nil {
		_ = ds.RevokeAll()
	}
	conn, err := net.Dial("unix", controlSocketPath())
	if err == nil {
		defer conn.Close()
		_, _ = conn.Write([]byte("lock\n"))
		resp, _ := bufio.NewReader(conn).ReadString('\n')
		fmt.Print(resp)
		return
	}
	fmt.Println("All stored devices revoked.")
}

func runListDevices() {
	ds, err := security.LoadDeviceStore("")
	if err != nil {
		log.Fatalf("load devices: %v", err)
	}
	list := ds.List()
	if len(list) == 0 {
		fmt.Println("No paired devices.")
		return
	}
	now := time.Now().UTC()
	for _, d := range list {
		state := "active"
		if d.Revoked {
			state = "revoked"
		} else if !now.Before(d.ExpiresAt) {
			state = "expired"
		}
		fmt.Printf("%s\t%s\t%s\texpires=%s\n", d.ID, d.Name, state, d.ExpiresAt.Format(time.RFC3339))
	}
}

func runRevokeDevice(id string) {
	conn, err := net.Dial("unix", controlSocketPath())
	if err == nil {
		defer conn.Close()
		_, _ = conn.Write([]byte("revoke " + id + "\n"))
		resp, _ := bufio.NewReader(conn).ReadString('\n')
		fmt.Print(resp)
		return
	}
	ds, err := security.LoadDeviceStore("")
	if err != nil {
		log.Fatalf("load devices: %v", err)
	}
	if err := ds.Revoke(id); err != nil {
		log.Fatalf("revoke %s: %v", id, err)
	}
	fmt.Printf("revoked %s\n", id)
}

func runInit() {
	cfg, _ := config.Load("")
	reader := bufio.NewReader(os.Stdin)

	fmt.Println("devcockpit init — Setup")
	fmt.Println("Note: Terminals already open before setup will not be captured. Open a fresh terminal after setup.")
	fmt.Print("Add guarded shell hook (only activates inside IDE terminals)? [y/N]: ")
	ans, _ := reader.ReadString('\n')
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ans)), "y") {
		home, _ := os.UserHomeDir()
		if runtime.GOOS == "windows" {
			prof := filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1")
			if err := installer.InstallHook(prof, installer.PowerShellHook()); err != nil {
				fmt.Printf("Shell hook error: %v\n", err)
			} else {
				cfg.ShellHookAdded = true
				fmt.Printf("Added guarded PowerShell hook to %s\n", prof)
			}
		} else {
			zshrc := filepath.Join(home, ".zshrc")
			if err := installer.InstallHook(zshrc, installer.ZshHook()); err != nil {
				fmt.Printf("Shell hook error: %v\n", err)
			} else {
				cfg.ShellHookAdded = true
				fmt.Printf("Added guarded hook to %s\n", zshrc)
			}
		}
	}

	fmt.Print("Optional Telegram Bot Token (leave blank to skip): ")
	tok, _ := reader.ReadString('\n')
	tok = strings.TrimSpace(tok)
	if tok != "" {
		cfg.TelegramToken = tok
		fmt.Println("Warning: Telegram messages are plaintext on Telegram's servers. Use the Web UI for secrets.")
	}
	if err := cfg.Save(); err != nil {
		fmt.Printf("Warning: could not save config: %v\n", err)
	}

	if runtime.GOOS == "darwin" {
		fmt.Println("macOS Permissions: Ensure Screen Recording and Accessibility are granted to your Terminal/IDE app in System Settings -> Privacy & Security.")
	}

	fmt.Println("\nOnline Access (optional — to access from your phone outside localhost/LAN):")
	if _, err := exec.LookPath("cloudflared"); err != nil {
		fmt.Println("  1. Install Cloudflare Tunnel (cloudflared):")
		switch runtime.GOOS {
		case "darwin":
			fmt.Println("     brew install cloudflared")
		case "windows":
			fmt.Println("     winget install Cloudflare.cloudflared")
		default:
			fmt.Println("     See https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/")
		}
		fmt.Println("  2. In a second terminal while devcockpit is running, expose the local port:")
	} else {
		fmt.Println("  In a second terminal while devcockpit is running, expose the local port:")
	}
	fmt.Println("     cloudflared tunnel --url http://127.0.0.1:7433")
	fmt.Println("     Then open https://<random>.trycloudflare.com/pair/<sid>#<pubkey> using the path from devcockpit.")
	fmt.Println("  Alternatives (no Cloudflare): Tailscale ('tailscale funnel 7433'), ngrok ('ngrok http 7433'), or self-hosted 'devcockpit --relay <wss-url>'.")

	fmt.Println("\nSetup complete. Open a fresh IDE terminal and run `devcockpit`.")
}

func runUninstall() {
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1"),
	} {
		if removed, _ := installer.RemoveHook(p); removed {
			fmt.Printf("Removed devcockpit shell hook from %s\n", p)
		}
	}
	if dir, err := config.Dir(); err == nil {
		_ = os.Remove(filepath.Join(dir, "config.json"))
		_ = os.Remove(filepath.Join(dir, "ext.addr"))
		_ = os.Remove(filepath.Join(dir, "devices.json"))
		fmt.Printf("Removed config and devices in %s (identity.key and audit.log preserved unless deleted manually).\n", dir)
	}
}
