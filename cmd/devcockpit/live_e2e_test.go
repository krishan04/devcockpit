//go:build livee2e

package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	creackpty "github.com/creack/pty"
	"github.com/gorilla/websocket"
	"github.com/devcockpit/devcockpit/internal/rtc"
	"github.com/devcockpit/devcockpit/internal/security"
	"github.com/pion/webrtc/v4"
)

type liveWSClient struct {
	conn  *websocket.Conn
	noise *security.NoiseChannel
	devID string
	key   string
}

func dialLiveWS(wsURL string, idPub [32]byte, authPayload map[string]any) (*liveWSClient, error) {
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		return nil, err
	}
	rawAuth, _ := json.Marshal(authPayload)
	msg1, ist, err := security.NoiseNKInitiate(idPub, rawAuth)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := conn.WriteJSON(map[string]string{
		"type":     "nk_hello",
		"msg1_b64": base64.RawURLEncoding.EncodeToString(msg1),
	}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_, envRaw, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	var env struct {
		Type    string `json:"type"`
		Msg2B64 string `json:"msg2_b64"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(envRaw, &env); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if env.Type != "nk_welcome" {
		_ = conn.Close()
		return nil, fmt.Errorf("handshake rejected: %s (%s)", env.Type, env.Error)
	}
	msg2, err := base64.RawURLEncoding.DecodeString(env.Msg2B64)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	p2, ch, err := ist.NoiseNKFinalize(msg2)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	var resp struct {
		DeviceID  string `json:"device_id"`
		DeviceKey string `json:"device_key"`
	}
	_ = json.Unmarshal(p2, &resp)
	return &liveWSClient{conn: conn, noise: ch, devID: resp.DeviceID, key: resp.DeviceKey}, nil
}

func (c *liveWSClient) send(v any) error {
	raw, _ := json.Marshal(v)
	pkt := c.noise.Seal(raw)
	return c.conn.WriteJSON(map[string]string{
		"type":    "nk_data",
		"pkt_b64": base64.RawURLEncoding.EncodeToString(pkt),
	})
}

func (c *liveWSClient) readMsg(timeout time.Duration) (map[string]any, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	_, raw, err := c.conn.ReadMessage()
	if err != nil {
		return nil, err
	}
	var env struct {
		Type   string `json:"type"`
		PktB64 string `json:"pkt_b64"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Type != "nk_data" {
		return nil, fmt.Errorf("unexpected envelope: %s", string(raw))
	}
	pkt, err := base64.RawURLEncoding.DecodeString(env.PktB64)
	if err != nil {
		return nil, err
	}
	pt, err := c.noise.Open(pkt)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	err = json.Unmarshal(pt, &m)
	return m, err
}

func startTestDaemon(t *testing.T, binPath, tmpHome string) (pid int, wsURL string, idPub [32]byte, code string, stop func()) {
	t.Helper()
	cmd := exec.Command(binPath, "--relay", "", "--listen", "127.0.0.1:0")
	cmd.Env = append(os.Environ(), "HOME="+tmpHome)
	cmd.Dir = tmpHome
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	scanner := bufio.NewScanner(stdout)
	var pairURL string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "Local Web UI") {
			parts := strings.SplitN(line, ": ", 2)
			if len(parts) == 2 {
				pairURL = strings.TrimSpace(parts[1])
			}
		}
		if strings.Contains(line, "Pairing code") {
			parts := strings.SplitN(line, ": ", 2)
			if len(parts) == 2 {
				code = strings.TrimSpace(parts[1])
			}
		}
		if pairURL != "" && code != "" {
			break
		}
	}
	go func() {
		for scanner.Scan() {
		}
	}()

	u, err := url.Parse(pairURL)
	if err != nil {
		t.Fatalf("parse pair URL %q: %v", pairURL, err)
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(u.Fragment)
	if err != nil {
		t.Fatal(err)
	}
	copy(idPub[:], pubBytes)
	wsURL = fmt.Sprintf("ws://%s/ws/client", u.Host)
	return cmd.Process.Pid, wsURL, idPub, code, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
}

func buildMockSidecarBin(t *testing.T, dir, logFile string) {
	t.Helper()
	src := filepath.Join(dir, "mock_sidecar.go")
	out := filepath.Join(dir, "devcockpit-helper-macos")
	code := fmt.Sprintf(`package main
import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
)
func main() {
	var sock string
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "--socket" && i+1 < len(os.Args) {
			sock = os.Args[i+1]
		}
	}
	conn, err := net.Dial("unix", sock)
	if err != nil { os.Exit(1) }
	defer conn.Close()
	hdr := make([]byte, 5)
	for {
		if _, err := io.ReadFull(conn, hdr); err != nil { return }
		ln := binary.BigEndian.Uint32(hdr[1:5])
		body := make([]byte, ln)
		if ln > 0 { _, _ = io.ReadFull(conn, body) }
		f, _ := os.OpenFile(%q, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if f != nil {
			_, _ = fmt.Fprintf(f, "0x%%02x\n", hdr[0])
			_ = f.Close()
		}
		if hdr[0] == 0x01 {
			_, _ = conn.Write([]byte{0x12, 0, 0, 0, 1, 1})
		}
	}
}
`, logFile)
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("/opt/homebrew/bin/go", "build", "-buildvcs=false", "-o", out, src)
	c.Env = append(os.Environ(), "GOPATH=/tmp/gopath", "GOMODCACHE=/tmp/gopath/pkg/mod", "GOCACHE=/tmp/gocache", "CGO_ENABLED=0")
	if outBytes, err := c.CombinedOutput(); err != nil {
		t.Fatalf("build mock sidecar: %v\n%s", err, string(outBytes))
	}
}

func TestHeadlessLiveEndToEnd(t *testing.T) {
	tmpRoot := t.TempDir()
	binDir := filepath.Join(tmpRoot, "bin")
	homeDir := filepath.Join(tmpRoot, "home")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	binPath := filepath.Join(binDir, "devcockpit")
	buildCmd := exec.Command("/opt/homebrew/bin/go", "build", "-buildvcs=false", "-o", binPath, ".")
	buildCmd.Env = append(os.Environ(), "GOPATH=/tmp/gopath", "GOMODCACHE=/tmp/gopath/pkg/mod", "GOCACHE=/tmp/gocache", "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build devcockpit: %v\n%s", err, string(out))
	}

	sidecarLog := filepath.Join(homeDir, "sidecar.log")
	buildMockSidecarBin(t, binDir, sidecarLog)

	_, wsURL, idPub, code, stop := startTestDaemon(t, binPath, homeDir)
	defer stop()

	// Wrong pairing code rejected
	if _, err := dialLiveWS(wsURL, idPub, map[string]any{"code": "000001", "name": "bad"}); err == nil {
		t.Fatal("expected wrong code rejection")
	}

	// Valid Noise NK pairing
	client, err := dialLiveWS(wsURL, idPub, map[string]any{"code": code, "name": "test-ws"})
	if err != nil {
		t.Fatalf("valid pair failed: %v", err)
	}

	// Reused pairing code rejected
	if _, err := dialLiveWS(wsURL, idPub, map[string]any{"code": code, "name": "reuse"}); err == nil {
		t.Fatal("expected reused pairing code rejection")
	}

	// Check devcockpit devices CLI lists paired device
	devCmd := exec.Command(binPath, "devices")
	devCmd.Env = append(os.Environ(), "HOME="+homeDir)
	devOut, err := devCmd.CombinedOutput()
	if err != nil || !strings.Contains(string(devOut), client.devID) {
		t.Fatalf("devcockpit devices missing %s: %v\n%s", client.devID, err, string(devOut))
	}

	m, err := client.readMsg(3 * time.Second)
	if err != nil || m["type"] != "terminals" {
		t.Fatalf("expected terminals, got %v (err=%v)", m, err)
	}

	// Input/output round-trip
	_ = client.send(map[string]any{"type": "term_input", "term_id": "t1", "data": "echo LIVE_ROUNDTRIP_OK\n"})
	var acc bytes.Buffer
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		msg, err := client.readMsg(2 * time.Second)
		if err != nil {
			break
		}
		if msg["type"] == "term_data" {
			b, _ := base64.StdEncoding.DecodeString(msg["data_b64"].(string))
			acc.Write(b)
			if strings.Contains(acc.String(), "LIVE_ROUNDTRIP_OK") {
				break
			}
		}
	}
	if !strings.Contains(acc.String(), "LIVE_ROUNDTRIP_OK") {
		t.Fatalf("round-trip missing output: %q", acc.String())
	}

	// Audit log 0600 + secret redaction
	_ = client.send(map[string]any{"type": "term_input", "term_id": "t1", "data": "echo sk-proj1234567890abcdefghijklmnop >/dev/null\n"})
	time.Sleep(150 * time.Millisecond)
	auditPath := filepath.Join(homeDir, ".devcockpit", "audit.log")
	ainfo, err := os.Stat(auditPath)
	if err != nil || ainfo.Mode().Perm() != 0o600 {
		t.Fatalf("audit.log mode = %v (err=%v), want 0600", ainfo.Mode().Perm(), err)
	}
	adata, _ := os.ReadFile(auditPath)
	if strings.Contains(string(adata), "sk-proj1234567890") {
		t.Fatalf("unredacted secret found in audit.log")
	}

	// Reconnect seq 1..5000 mid-stream with 0 missing and 0 duplicates
	_ = client.send(map[string]any{"type": "term_input", "term_id": "t1", "data": "echo SEQ_START; seq 1 2500; sleep 0.6; seq 2501 5000; echo SEQ_FINISHED\n"})
	var beforeBuf bytes.Buffer
	var lastOffset uint64
	seqDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(seqDeadline) {
		msg, err := client.readMsg(3 * time.Second)
		if err != nil {
			t.Fatalf("read seq chunk: %v", err)
		}
		if msg["type"] == "term_data" {
			b, _ := base64.StdEncoding.DecodeString(msg["data_b64"].(string))
			beforeBuf.Write(b)
			lastOffset = uint64(msg["offset"].(float64))
			if strings.Contains(beforeBuf.String(), "\n2500") {
				break
			}
		}
	}
	_ = client.conn.Close()
	time.Sleep(1100 * time.Millisecond)

	client2, err := dialLiveWS(wsURL, idPub, map[string]any{"device_id": client.devID, "device_key": client.key})
	if err != nil {
		t.Fatalf("reconnect failed: %v", err)
	}
	_, _ = client2.readMsg(2 * time.Second)
	_ = client2.send(map[string]any{"type": "resume", "offsets": map[string]uint64{"t1": lastOffset}})

	var afterBuf bytes.Buffer
	for i := 0; i < 60; i++ {
		msg, err := client2.readMsg(3 * time.Second)
		if err != nil {
			break
		}
		if msg["type"] == "term_data" {
			b, _ := base64.StdEncoding.DecodeString(msg["data_b64"].(string))
			afterBuf.Write(b)
			if strings.Contains(afterBuf.String(), "SEQ_FINISHED") {
				break
			}
		}
	}
	combined := beforeBuf.String() + afterBuf.String()
	idxStart := strings.Index(combined, "SEQ_START")
	idxEnd := strings.LastIndex(combined, "SEQ_FINISHED")
	if idxStart < 0 || idxEnd <= idxStart {
		t.Fatalf("missing SEQ_START/SEQ_FINISHED markers")
	}
	segment := combined[idxStart:idxEnd]
	numRe := regexp.MustCompile(`(?m)^(\d+)\r?$`)
	matches := numRe.FindAllStringSubmatch(segment, -1)
	seen := make([]int, 5001)
	for _, mm := range matches {
		if v, err := strconv.Atoi(mm[1]); err == nil && v >= 1 && v <= 5000 {
			seen[v]++
		}
	}
	for v := 1; v <= 5000; v++ {
		if seen[v] != 1 {
			pos := strings.Index(segment, fmt.Sprintf("%d", v-1))
			ctxStr := ""
			if pos >= 0 {
				end := pos + 60
				if end > len(segment) {
					end = len(segment)
				}
				ctxStr = segment[pos:end]
			}
			t.Fatalf("seq 1..5000 failed at %d: count=%d (beforeLen=%d afterLen=%d lastOff=%d ctx=%q)", v, seen[v], beforeBuf.Len(), afterBuf.Len(), lastOffset, ctxStr)
		}
	}

	// >2 MB overflow wrap + truncated=true replay (split marker in awk so PTY echo doesn't match early)
	if err := client2.send(map[string]any{"type": "term_input", "term_id": "t1", "data": "echo PING_WRAP\n"}); err != nil {
		t.Fatalf("send ping failed: %v", err)
	}
	if err := client2.send(map[string]any{"type": "term_input", "term_id": "t1", "data": "awk 'BEGIN{for(i=1;i<=32000;i++) printf \"WRAP_%05d_0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ\\n\", i; printf \"WRAP_\" \"FINISHED\\n\"}'\n"}); err != nil {
		t.Fatalf("send awk failed: %v", err)
	}
	var wrapBuf bytes.Buffer
	wrapDone := false
	var wrapErr error
	for i := 0; i < 600; i++ {
		msg, err := client2.readMsg(3 * time.Second)
		if err != nil {
			wrapErr = err
			break
		}
		if msg["type"] == "term_data" {
			b, _ := base64.StdEncoding.DecodeString(msg["data_b64"].(string))
			wrapBuf.Write(b)
			if strings.Contains(wrapBuf.String(), "WRAP_FINISHED") {
				wrapDone = true
				break
			}
		}
	}
	if !wrapDone {
		t.Fatalf("did not see WRAP_FINISHED after >2MB output (got %d bytes, err=%v)", wrapBuf.Len(), wrapErr)
	}
	_ = client2.conn.Close()

	client3, err := dialLiveWS(wsURL, idPub, map[string]any{"device_id": client.devID, "device_key": client.key})
	if err != nil {
		t.Fatalf("reconnect after >2MB failed: %v", err)
	}
	_, _ = client3.readMsg(2 * time.Second)
	_ = client3.send(map[string]any{"type": "resume", "offsets": map[string]uint64{"t1": 0}})
	msgTrunc, err := client3.readMsg(3 * time.Second)
	if err != nil {
		t.Fatalf("read truncated replay: %v", err)
	}
	if trunc, _ := msgTrunc["truncated"].(bool); !trunc {
		t.Fatalf("expected truncated=true, got %v", msgTrunc["truncated"])
	}
	tb, _ := base64.StdEncoding.DecodeString(msgTrunc["data_b64"].(string))
	if !strings.Contains(string(tb), "WRAP_32000") || strings.Contains(string(tb), "WRAP_00001") {
		t.Fatal("expected tail replay containing WRAP_32000 and dropping overwritten WRAP_00001")
	}

	// Take Control gate drops mouse & key before sidecar
	_ = client3.send(map[string]any{"type": "screen_start"})
	time.Sleep(400 * time.Millisecond)
	_ = client3.send(map[string]any{"type": "mouse", "x": 0.5, "y": 0.5, "button": 0, "action": 3})
	_ = client3.send(map[string]any{"type": "key", "key_code": 0, "mods": 0, "action": 2, "utf8": "a"})
	time.Sleep(250 * time.Millisecond)
	slog1, _ := os.ReadFile(sidecarLog)
	if strings.Contains(string(slog1), "0x04") || strings.Contains(string(slog1), "0x05") {
		t.Fatalf("Take Control gate leaked input to sidecar: %s", string(slog1))
	}
	_ = client3.send(map[string]any{"type": "take_control", "enabled": true})
	time.Sleep(100 * time.Millisecond)
	_ = client3.send(map[string]any{"type": "mouse", "x": 0.5, "y": 0.5, "button": 0, "action": 3})
	_ = client3.send(map[string]any{"type": "key", "key_code": 0, "mods": 0, "action": 2, "utf8": "a"})
	time.Sleep(250 * time.Millisecond)
	slog2, _ := os.ReadFile(sidecarLog)
	if !strings.Contains(string(slog2), "0x04") || !strings.Contains(string(slog2), "0x05") {
		t.Fatalf("expected mouse/key at sidecar when Take Control on: %s", string(slog2))
	}
	_ = client3.send(map[string]any{"type": "screen_stop"})

	// Revoke closes live connection immediately & blocks reconnect
	revCmd := exec.Command(binPath, "revoke", client.devID)
	revCmd.Env = append(os.Environ(), "HOME="+homeDir)
	if err := revCmd.Run(); err != nil {
		t.Fatalf("devcockpit revoke: %v", err)
	}
	if _, err := client3.readMsg(1500 * time.Millisecond); err == nil {
		t.Fatal("expected revoked device live WS to close immediately")
	}
	if _, err := dialLiveWS(wsURL, idPub, map[string]any{"device_id": client.devID, "device_key": client.key}); err == nil {
		t.Fatal("expected revoked device reconnect rejection")
	}
	stop()

	// Daemon 2: Pairing lockout after 5 wrong attempts
	home2 := filepath.Join(tmpRoot, "home2")
	_ = os.MkdirAll(home2, 0o755)
	_, wsURL2, idPub2, code2, stop2 := startTestDaemon(t, binPath, home2)
	defer stop2()
	badCode := "111111"
	if code2 == badCode {
		badCode = "222222"
	}
	for i := 0; i < 5; i++ {
		if _, err := dialLiveWS(wsURL2, idPub2, map[string]any{"code": badCode, "name": "brute"}); err == nil {
			t.Fatal("wrong code succeeded")
		}
	}
	if _, err := dialLiveWS(wsURL2, idPub2, map[string]any{"code": code2, "name": "locked"}); err == nil {
		t.Fatal("expected lockout after 5 wrong attempts")
	}
	stop2()

	// Daemon 3: Tampered ciphertext + expired device
	home3 := filepath.Join(tmpRoot, "home3")
	_ = os.MkdirAll(home3, 0o755)
	_, wsURL3, idPub3, code3, stop3 := startTestDaemon(t, binPath, home3)
	defer stop3()

	cTamper, err := dialLiveWS(wsURL3, idPub3, map[string]any{"code": code3, "name": "tamper"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = cTamper.readMsg(1500 * time.Millisecond) // drain terminals
	pkt := cTamper.noise.Seal([]byte(`{"type":"lock"}`))
	pkt[len(pkt)-1] ^= 0xff
	_ = cTamper.conn.WriteJSON(map[string]string{
		"type":    "nk_data",
		"pkt_b64": base64.RawURLEncoding.EncodeToString(pkt),
	})
	tamperClosed := false
	for i := 0; i < 10; i++ {
		if _, err := cTamper.readMsg(1500 * time.Millisecond); err != nil {
			tamperClosed = true
			break
		}
	}
	if !tamperClosed {
		t.Fatal("expected tampered ciphertext to be rejected and connection closed")
	}

	ds, err := security.LoadDeviceStore(filepath.Join(home3, ".devcockpit", "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	expRec, err := ds.RegisterDevice("expired-phone", 1*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, err := dialLiveWS(wsURL3, idPub3, map[string]any{"device_id": expRec.ID, "device_key": expRec.KeyHex}); err == nil {
		t.Fatal("expected expired device rejection")
	}
	stop3()

	// Shell hook lifecycle against fixture rc file in temp HOME
	homeHook := filepath.Join(tmpRoot, "home_hook")
	_ = os.MkdirAll(homeHook, 0o755)
	zshrc := filepath.Join(homeHook, ".zshrc")
	_ = os.WriteFile(zshrc, []byte("export PATH=$PATH:/custom\n"), 0o644)

	for i := 0; i < 2; i++ {
		ic := exec.Command(binPath, "init")
		ic.Env = append(os.Environ(), "HOME="+homeHook)
		ic.Stdin = strings.NewReader("y\n\n")
		if err := ic.Run(); err != nil {
			t.Fatalf("devcockpit init: %v", err)
		}
	}
	zData, _ := os.ReadFile(zshrc)
	if strings.Count(string(zData), "# >>> devcockpit >>>") != 1 {
		t.Fatal("shell hook not idempotent")
	}

	outNoHook, err := exec.Command("zsh", "-c", fmt.Sprintf("HOME=%q PATH=%q:$PATH; source %q; echo HOOK_NOOP", homeHook, binDir, zshrc)).CombinedOutput()
	if err != nil || !strings.Contains(string(outNoHook), "HOOK_NOOP") {
		t.Fatalf("hook should no-op without DEVCOCKPIT_IDE_HOOK=1: %v %s", err, string(outNoHook))
	}

	stubDir := filepath.Join(tmpRoot, "stubbin")
	_ = os.MkdirAll(stubDir, 0o755)
	_ = os.WriteFile(filepath.Join(stubDir, "devcockpit"), []byte("#!/bin/sh\necho WRAP_SHELL_TRIGGERED:$1\n"), 0o755)
	outWithHook, err := exec.Command("zsh", "-c", fmt.Sprintf("HOME=%q PATH=%q:$PATH DEVCOCKPIT_IDE_HOOK=1; source %q; echo SHOULD_NOT_REACH", homeHook, stubDir, zshrc)).CombinedOutput()
	if err != nil || !strings.Contains(string(outWithHook), "WRAP_SHELL_TRIGGERED:wrap-shell") {
		t.Fatalf("expected hook to exec devcockpit wrap-shell: %v %q", err, string(outWithHook))
	}

	uc := exec.Command(binPath, "uninstall")
	uc.Env = append(os.Environ(), "HOME="+homeHook)
	if err := uc.Run(); err != nil {
		t.Fatalf("devcockpit uninstall: %v", err)
	}
	zAfter, _ := os.ReadFile(zshrc)
	if strings.Contains(string(zAfter), "devcockpit") || !strings.Contains(string(zAfter), "/custom") {
		t.Fatalf("uninstall failed to clean zshrc: %q", string(zAfter))
	}
}

func TestLiveMultiTerminalWrapShell(t *testing.T) {
	tmpRoot := t.TempDir()
	binDir := filepath.Join(tmpRoot, "bin")
	homeDir := filepath.Join(tmpRoot, "home")
	dirA := filepath.Join(tmpRoot, "projA")
	dirB := filepath.Join(tmpRoot, "projB")
	for _, d := range []string{binDir, homeDir, dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	binPath := filepath.Join(binDir, "devcockpit")
	buildCmd := exec.Command("/opt/homebrew/bin/go", "build", "-buildvcs=false", "-o", binPath, ".")
	buildCmd.Env = append(os.Environ(), "GOPATH=/tmp/gopath", "GOMODCACHE=/tmp/gopath/pkg/mod", "GOCACHE=/tmp/gocache", "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build devcockpit: %v\n%s", err, string(out))
	}

	_, wsURL, idPub, code, stop := startTestDaemon(t, binPath, homeDir)
	defer stop()

	client, err := dialLiveWS(wsURL, idPub, map[string]any{"code": code, "name": "multi-term-test"})
	if err != nil {
		t.Fatalf("dial devcockpit: %v", err)
	}
	defer client.conn.Close()

	// Drain initial terminals list ("t1")
	m, err := client.readMsg(3 * time.Second)
	if err != nil || m["type"] != "terminals" {
		t.Fatalf("expected initial terminals, got %v (err=%v)", m, err)
	}

	// Start two real `devcockpit wrap-shell` processes inside real PTYs (simulating 2 Terminal windows)
	spawnWrap := func(cwd string) (*exec.Cmd, *os.File) {
		c := exec.Command(binPath, "wrap-shell")
		c.Dir = cwd
		c.Env = append(os.Environ(), "HOME="+homeDir, "SHELL=/bin/zsh")
		ptmx, err := creackpty.StartWithSize(c, &creackpty.Winsize{Cols: 100, Rows: 30})
		if err != nil {
			t.Fatalf("start wrap-shell in %s: %v", cwd, err)
		}
		go func() {
			buf := make([]byte, 4096)
			for {
				if _, err := ptmx.Read(buf); err != nil {
					return
				}
			}
		}()
		return c, ptmx
	}

	cmdA, ptmxA := spawnWrap(dirA)
	defer func() { _ = ptmxA.Close(); _ = cmdA.Process.Kill(); _ = cmdA.Wait() }()
	cmdB, ptmxB := spawnWrap(dirB)
	defer func() { _ = ptmxB.Close(); _ = cmdB.Process.Kill(); _ = cmdB.Wait() }()

	// Wait for daemon to broadcast all 3 terminals (t1 + 2 wrapped shells)
	var termA, termB string
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		msg, err := client.readMsg(3 * time.Second)
		if err != nil {
			t.Fatalf("waiting for 3 terminals: %v", err)
		}
		if msg["type"] == "terminals" {
			rawList, _ := msg["terminals"].([]any)
			var wrapIDs []string
			for _, item := range rawList {
				row, _ := item.(map[string]any)
				id, _ := row["id"].(string)
				if strings.HasPrefix(id, "ide-") {
					wrapIDs = append(wrapIDs, id)
				}
			}
			if len(wrapIDs) == 2 {
				termA = wrapIDs[0]
				termB = wrapIDs[1]
				break
			}
		}
	}
	if termA == "" || termB == "" || termA == termB {
		t.Fatalf("expected two distinct ide-* wrapped terminals, got A=%q B=%q", termA, termB)
	}

	// Send distinct commands to each wrapped terminal via WebSocket and verify isolated output
	_ = client.send(map[string]any{"type": "term_input", "term_id": termA, "data": "echo MARKER_TERM_A\n"})
	_ = client.send(map[string]any{"type": "term_input", "term_id": termB, "data": "echo MARKER_TERM_B\n"})

	outByTerm := map[string]*bytes.Buffer{
		termA: {},
		termB: {},
	}
	outDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(outDeadline) {
		if strings.Contains(outByTerm[termA].String(), "MARKER_TERM_A") &&
			strings.Contains(outByTerm[termB].String(), "MARKER_TERM_B") {
			break
		}
		msg, err := client.readMsg(3 * time.Second)
		if err != nil {
			t.Fatalf("reading multi-terminal output: %v", err)
		}
		if msg["type"] == "term_data" {
			tid, _ := msg["term_id"].(string)
			if buf, ok := outByTerm[tid]; ok {
				b, _ := base64.StdEncoding.DecodeString(msg["data_b64"].(string))
				buf.Write(b)
			}
		}
	}

	if !strings.Contains(outByTerm[termA].String(), "MARKER_TERM_A") || strings.Contains(outByTerm[termA].String(), "MARKER_TERM_B") {
		t.Fatalf("termA output isolation failed: %q", outByTerm[termA].String())
	}
	if !strings.Contains(outByTerm[termB].String(), "MARKER_TERM_B") || strings.Contains(outByTerm[termB].String(), "MARKER_TERM_A") {
		t.Fatalf("termB output isolation failed: %q", outByTerm[termB].String())
	}

	// Close termA via `exit` and verify daemon removes it and broadcasts 2 remaining terminals
	_ = client.send(map[string]any{"type": "term_input", "term_id": termA, "data": "exit\n"})
	exitDeadline := time.Now().Add(5 * time.Second)
	removed := false
	for time.Now().Before(exitDeadline) {
		msg, err := client.readMsg(3 * time.Second)
		if err != nil {
			break
		}
		if msg["type"] == "terminals" {
			rawList, _ := msg["terminals"].([]any)
			if len(rawList) == 2 {
				removed = true
				break
			}
		}
	}
	if !removed {
		t.Fatal("expected closing wrap-shell A to update terminals list to 2")
	}
}

func TestLiveRelayEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	binLiveup := filepath.Join(tmpDir, "devcockpit")
	binRelay := filepath.Join(tmpDir, "devcockpit-relay")

	// 1. Build real binaries
	buildCmd := exec.Command("go", "build", "-o", binLiveup, "./cmd/devcockpit")
	buildCmd.Dir = filepath.Join("..", "..")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build devcockpit failed: %v\n%s", err, string(out))
	}

	buildRelayCmd := exec.Command("go", "build", "-o", binRelay, "./cmd/devcockpit-relay")
	buildRelayCmd.Dir = filepath.Join("..", "..")
	if out, err := buildRelayCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build devcockpit-relay failed: %v\n%s", err, string(out))
	}

	// 2. Find a free port for the relay
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	relayAddr := ln.Addr().String()
	_ = ln.Close()

	// 3. Start devcockpit-relay
	relayProc := exec.Command(binRelay, "-addr", relayAddr)
	relayProc.Stdout = os.Stdout
	relayProc.Stderr = os.Stderr
	if err := relayProc.Start(); err != nil {
		t.Fatalf("start devcockpit-relay: %v", err)
	}
	defer func() {
		_ = relayProc.Process.Kill()
		_ = relayProc.Wait()
	}()

	// Wait for relay to be reachable
	time.Sleep(200 * time.Millisecond)

	// 4. Start devcockpit daemon pointing to relay
	daemonHome := filepath.Join(tmpDir, "daemon_home")
	_ = os.MkdirAll(daemonHome, 0o700)
	relayWSURL := "ws://" + relayAddr

	cmdDaemon := exec.Command(binLiveup, "--relay", relayWSURL, "--listen", "127.0.0.1:0")
	cmdDaemon.Env = append(os.Environ(), "HOME="+daemonHome)
	stdout, err := cmdDaemon.StdoutPipe()
	if err != nil {
		t.Fatalf("daemon stdout pipe: %v", err)
	}
	cmdDaemon.Stderr = os.Stderr

	if err := cmdDaemon.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer func() {
		_ = cmdDaemon.Process.Kill()
		_ = cmdDaemon.Wait()
	}()

	reader := bufio.NewReader(stdout)
	var relayPairURL, pairCode string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("reading daemon output: %v", err)
		}
		if strings.Contains(line, "Relay Web UI (Noise NK static pubkey in #fragment):") {
			parts := strings.Split(line, ": ")
			if len(parts) >= 2 {
				relayPairURL = strings.TrimSpace(strings.Join(parts[1:], ": "))
			}
		}
		if strings.Contains(line, "Pairing code (single-use, 5m, 5 attempts max):") {
			parts := strings.Split(line, ": ")
			if len(parts) >= 2 {
				pairCode = strings.TrimSpace(parts[1])
			}
		}
		if relayPairURL != "" && pairCode != "" {
			break
		}
	}

	u, err := url.Parse(relayPairURL)
	if err != nil {
		t.Fatalf("parse relay pairing URL %q: %v", relayPairURL, err)
	}
	rawFrag := u.Fragment
	idPubBytes, err := base64.RawURLEncoding.DecodeString(rawFrag)
	if err != nil || len(idPubBytes) != 32 {
		t.Fatalf("invalid pubkey fragment %q: %v", rawFrag, err)
	}
	var idPub [32]byte
	copy(idPub[:], idPubBytes)

	sid := strings.TrimPrefix(u.Path, "/pair/")

	// 5. Verify the relay serves the Web UI over HTTP (like a phone loading the page)
	resp, err := http.Get(fmt.Sprintf("http://%s/pair/%s", relayAddr, sid))
	if err != nil {
		t.Fatalf("GET relay pair html: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 from relay Web UI, got %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// 6. Connect WebSocket client through the relay at /ws/client?sid=<sid>
	relayClientWS := fmt.Sprintf("ws://%s/ws/client?sid=%s", relayAddr, sid)
	client, err := dialLiveWS(relayClientWS, idPub, map[string]any{"code": pairCode, "name": "phone-browser"})
	if err != nil {
		t.Fatalf("Noise NK handshake through relay failed: %v", err)
	}
	defer client.conn.Close()

	// 7. Receive initial terminals list through relay
	termMsg, err := client.readMsg(5 * time.Second)
	if err != nil {
		t.Fatalf("reading terminals over relay: %v", err)
	}
	if termMsg["type"] != "terminals" {
		t.Fatalf("expected terminals message over relay, got %v", termMsg)
	}
	terms, ok := termMsg["terminals"].([]any)
	if !ok || len(terms) == 0 {
		t.Fatalf("expected at least one default terminal, got %v", termMsg)
	}
	term0 := terms[0].(map[string]any)
	termID := term0["id"].(string)

	// 8. Send input through relay and verify output returns
	if err := client.send(map[string]any{
		"type":    "term_input",
		"term_id": termID,
		"data":    "echo RELAY_ROUNDTRIP_SUCCESS\n",
	}); err != nil {
		t.Fatalf("send term_input over relay: %v", err)
	}

	deadline := time.Now().Add(6 * time.Second)
	var outputBuf bytes.Buffer
	for time.Now().Before(deadline) {
		msg, err := client.readMsg(3 * time.Second)
		if err != nil {
			break
		}
		if msg["type"] == "term_data" {
			b, _ := base64.StdEncoding.DecodeString(msg["data_b64"].(string))
			outputBuf.Write(b)
			if strings.Contains(outputBuf.String(), "RELAY_ROUNDTRIP_SUCCESS") {
				break
			}
		}
	}

	if !strings.Contains(outputBuf.String(), "RELAY_ROUNDTRIP_SUCCESS") {
		t.Fatalf("expected RELAY_ROUNDTRIP_SUCCESS in output, got: %q", outputBuf.String())
	}
}

func TestLiveScreenShareSignaling(t *testing.T) {
	tmpDir := t.TempDir()
	binLiveup := filepath.Join(tmpDir, "devcockpit")

	// 1. Build devcockpit binary
	buildCmd := exec.Command("go", "build", "-o", binLiveup, "./cmd/devcockpit")
	buildCmd.Dir = filepath.Join("..", "..")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build devcockpit failed: %v\n%s", err, string(out))
	}

	// 2. Prepare daemon home & test workspace plan file
	daemonHome := filepath.Join(tmpDir, "daemon_home")
	workspace := filepath.Join(tmpDir, "test_ws")
	_ = os.MkdirAll(daemonHome, 0o700)
	_ = os.MkdirAll(workspace, 0o755)

	planFile := filepath.Join(workspace, "sample_plan.md")
	_ = os.WriteFile(planFile, []byte("# Test AI Agent Plan\n\n- Task 1: Complete WebRTC signaling\n"), 0o644)

	// 3. Start devcockpit daemon locally
	cmdDaemon := exec.Command(binLiveup, "--listen", "127.0.0.1:0")
	cmdDaemon.Dir = workspace
	cmdDaemon.Env = append(os.Environ(), "HOME="+daemonHome)
	stdout, err := cmdDaemon.StdoutPipe()
	if err != nil {
		t.Fatalf("daemon stdout pipe: %v", err)
	}
	cmdDaemon.Stderr = os.Stderr

	if err := cmdDaemon.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer func() {
		_ = cmdDaemon.Process.Kill()
		_ = cmdDaemon.Wait()
	}()

	reader := bufio.NewReader(stdout)
	var localPairURL, pairCode string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("reading daemon output: %v", err)
		}
		if strings.Contains(line, "Local Web UI (Noise NK static pubkey in #fragment):") {
			parts := strings.Split(line, ": ")
			if len(parts) >= 2 {
				localPairURL = strings.TrimSpace(strings.Join(parts[1:], ": "))
			}
		}
		if strings.Contains(line, "Pairing code (single-use, 5m, 5 attempts max):") {
			parts := strings.Split(line, ": ")
			if len(parts) >= 2 {
				pairCode = strings.TrimSpace(parts[1])
			}
		}
		if localPairURL != "" && pairCode != "" {
			break
		}
	}

	u, err := url.Parse(localPairURL)
	if err != nil {
		t.Fatalf("parse pairing url: %v", err)
	}
	idPubBytes, _ := base64.RawURLEncoding.DecodeString(u.Fragment)
	var idPub [32]byte
	copy(idPub[:], idPubBytes)

	// 4. Connect WebSocket client
	wsURL := fmt.Sprintf("ws://%s/ws/client", u.Host)
	client, err := dialLiveWS(wsURL, idPub, map[string]any{"code": pairCode, "name": "browser-test"})
	if err != nil {
		t.Fatalf("Noise NK handshake failed: %v", err)
	}
	defer client.conn.Close()

	// 5. Read messages until plan_update arrives from background scanner
	planReceived := false
	planDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(planDeadline) {
		msg, err := client.readMsg(2 * time.Second)
		if err != nil {
			continue
		}
		if msg["type"] == "plan_update" {
			planObj, ok := msg["plan"].(map[string]any)
			if ok && strings.Contains(fmt.Sprintf("%v", planObj["content"]), "Test AI Agent Plan") {
				planReceived = true
				break
			}
		}
	}
	if !planReceived {
		t.Fatal("expected plan_update to arrive from background plan scanner")
	}

	// 6. Test WebRTC Signaling: create client PeerConnection & SDP offer
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("create test peerconnection: %v", err)
	}
	defer pc.Close()

	_, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	})
	if err != nil {
		t.Fatalf("add transceiver: %v", err)
	}

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	gatherDone := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local description: %v", err)
	}
	<-gatherDone

	localSDP := pc.LocalDescription()
	localFP := rtc.ExtractDTLSFingerprint(localSDP.SDP)
	if localFP == "" {
		t.Fatal("missing DTLS fingerprint in client offer SDP")
	}

	// 7. Send rtc_offer over Noise-encrypted WebSocket
	if err := client.send(map[string]any{
		"type":        "rtc_offer",
		"sdp":         localSDP,
		"fingerprint": localFP,
	}); err != nil {
		t.Fatalf("send rtc_offer: %v", err)
	}

	// 8. Await rtc_answer over Noise-encrypted WebSocket
	var rtcAnswerMsg map[string]any
	answerDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(answerDeadline) {
		msg, err := client.readMsg(2 * time.Second)
		if err != nil {
			continue
		}
		if msg["type"] == "rtc_answer" {
			rtcAnswerMsg = msg
			break
		}
	}
	if rtcAnswerMsg == nil {
		t.Fatal("expected rtc_answer from daemon, timed out")
	}

	sdpRaw, _ := rtcAnswerMsg["sdp"].(map[string]any)
	ansSDPStr, _ := sdpRaw["sdp"].(string)
	remoteFP, _ := rtcAnswerMsg["fingerprint"].(string)
	actualAnsFP := rtc.ExtractDTLSFingerprint(ansSDPStr)

	if actualAnsFP == "" || !strings.EqualFold(actualAnsFP, remoteFP) {
		t.Fatalf("remote DTLS fingerprint mismatch: expected %q, got %q", remoteFP, actualAnsFP)
	}

	// Set remote description on test client PC
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  ansSDPStr,
	}); err != nil {
		t.Fatalf("set remote description failed: %v", err)
	}

	// 9. Send screen_stop and verify clean shutdown
	if err := client.send(map[string]any{"type": "screen_stop"}); err != nil {
		t.Fatalf("send screen_stop: %v", err)
	}
}

func TestLiveUITerminalAndPairCommand(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	homeDir := filepath.Join(tmp, "home")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(homeDir, 0o700)

	binPath := filepath.Join(binDir, "devcockpit")
	build := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build devcockpit: %v\n%s", err, string(out))
	}

	// 1. Verify --help lists `pair` command
	helpCmd := exec.Command(binPath, "--help")
	helpOut, _ := helpCmd.CombinedOutput()
	if !strings.Contains(string(helpOut), "pair, code") {
		t.Fatalf("expected --help to document pair command, got:\n%s", string(helpOut))
	}

	// 2. Verify `pair` when no daemon is active prints clear guidance (not raw dial error)
	offlinePair := exec.Command(binPath, "pair")
	offlinePair.Env = append(os.Environ(), "HOME="+homeDir)
	offlineOut, err := offlinePair.CombinedOutput()
	if err != nil {
		t.Fatalf("offline pair command failed unexpectedly: %v\n%s", err, string(offlineOut))
	}
	if !strings.Contains(string(offlineOut), "No active devcockpit daemon is running") {
		t.Fatalf("expected friendly daemon-not-running message, got:\n%s", string(offlineOut))
	}

	// 3. Start daemon and connect first client
	_, wsURL, idPub, code, stop := startTestDaemon(t, binPath, homeDir)
	defer stop()

	c1, err := dialLiveWS(wsURL, idPub, map[string]any{"code": code, "name": "client-one"})
	if err != nil {
		t.Fatalf("client 1 pair failed: %v", err)
	}
	defer c1.conn.Close()

	// Drain initial terminals message
	if msg, err := c1.readMsg(5 * time.Second); err != nil || msg["type"] != "terminals" {
		t.Fatalf("expected initial terminals, got %v err=%v", msg, err)
	}

	// 4. Create a second terminal from WebSocket (`term_create`)
	if err := c1.send(map[string]any{"type": "term_create"}); err != nil {
		t.Fatalf("send term_create: %v", err)
	}

	var createdID string
	var sawTwoTerms bool
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) && (createdID == "" || !sawTwoTerms) {
		msg, err := c1.readMsg(3 * time.Second)
		if err != nil {
			t.Fatalf("read after term_create: %v", err)
		}
		if msg["type"] == "term_created" {
			createdID, _ = msg["term_id"].(string)
		} else if msg["type"] == "terminals" {
			if list, ok := msg["terminals"].([]any); ok && len(list) == 2 {
				sawTwoTerms = true
			}
		}
	}
	if createdID == "" || !sawTwoTerms {
		t.Fatalf("expected term_created and 2 terminals, createdID=%q sawTwoTerms=%v", createdID, sawTwoTerms)
	}

	// Verify command runs inside the newly created terminal
	if err := c1.send(map[string]any{
		"type":    "term_input",
		"term_id": createdID,
		"data":    "echo UI_CREATED_TERM_OK\n",
	}); err != nil {
		t.Fatalf("send term_input to %s: %v", createdID, err)
	}
	var outBuf bytes.Buffer
	outDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(outDeadline) {
		msg, err := c1.readMsg(3 * time.Second)
		if err != nil {
			t.Fatalf("read output from %s: %v", createdID, err)
		}
		if msg["type"] == "term_data" && msg["term_id"] == createdID {
			b, _ := base64.StdEncoding.DecodeString(msg["data_b64"].(string))
			outBuf.Write(b)
			if strings.Contains(outBuf.String(), "UI_CREATED_TERM_OK") {
				break
			}
		}
	}
	if !strings.Contains(outBuf.String(), "UI_CREATED_TERM_OK") {
		t.Fatalf("missing UI_CREATED_TERM_OK in %s output: %q", createdID, outBuf.String())
	}

	// 5. Close the created terminal (`term_close`) and confirm terminals returns to 1
	if err := c1.send(map[string]any{"type": "term_close", "term_id": createdID}); err != nil {
		t.Fatalf("send term_close: %v", err)
	}
	var sawOneTerm bool
	closeDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(closeDeadline) {
		msg, err := c1.readMsg(2 * time.Second)
		if err != nil {
			break
		}
		if msg["type"] == "terminals" {
			if list, ok := msg["terminals"].([]any); ok && len(list) == 1 {
				sawOneTerm = true
				break
			}
		}
	}
	if !sawOneTerm {
		t.Fatal("expected terminals count to return to 1 after term_close")
	}

	// 6. Request a fresh pairing code via WebSocket (`request_pair_code`) and pair a 2nd device simultaneously
	if err := c1.send(map[string]any{"type": "request_pair_code"}); err != nil {
		t.Fatalf("send request_pair_code: %v", err)
	}
	var secondCode string
	pairDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(pairDeadline) {
		msg, err := c1.readMsg(2 * time.Second)
		if err != nil {
			t.Fatalf("read after request_pair_code: %v", err)
		}
		if msg["type"] == "new_pair_code" {
			secondCode, _ = msg["code"].(string)
			break
		}
	}
	if len(secondCode) != 6 {
		t.Fatalf("expected 6-digit new_pair_code, got %q", secondCode)
	}

	c2, err := dialLiveWS(wsURL, idPub, map[string]any{"code": secondCode, "name": "client-two"})
	if err != nil {
		t.Fatalf("client 2 simultaneous pair failed: %v", err)
	}
	defer c2.conn.Close()
}
