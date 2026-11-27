package ipc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
)

const (
	msgStartCapture  byte = 0x01
	msgStopCapture   byte = 0x02
	msgSetControl    byte = 0x03
	msgInputMouse    byte = 0x04
	msgInputKey      byte = 0x05
	msgForceKeyframe byte = 0x06
	msgVideoNAL      byte = 0x10
	msgLocalActivity byte = 0x11
	msgWindowState   byte = 0x12
)

// SidecarBridge manages the lazy native capture/input helper process over a local socket.
type SidecarBridge struct {
	mu          sync.Mutex
	helperPath  string
	sockPath    string
	listener    net.Listener
	conn        net.Conn
	cmd         *exec.Cmd
	onNAL       func(ptsNs uint64, isKeyframe bool, annexB []byte)
	onActivity  func()
	onWinStatus func(status byte)
}

// NewSidecarBridge creates a lazy bridge; no native helper is spawned until StartCapture.
func NewSidecarBridge(helperPath string, onNAL func(uint64, bool, []byte), onActivity func(), onWinStatus func(byte)) *SidecarBridge {
	return &SidecarBridge{
		helperPath:  helperPath,
		onNAL:       onNAL,
		onActivity:  onActivity,
		onWinStatus: onWinStatus,
	}
}

// ResolveHelperPath locates the platform capture sidecar next to the devcockpit binary, in cwd, or in PATH.
func ResolveHelperPath() (string, error) {
	name := "devcockpit-helper-macos"
	if runtime.GOOS == "windows" {
		name = "devcockpit-helper-win.exe"
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), name)
		if _, err := os.Stat(cand); err == nil {
			return cand, nil
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		cand := filepath.Join(cwd, name)
		if _, err := os.Stat(cand); err == nil {
			return cand, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("native capture helper %s not found", name)
}

// StartCapture lazily spawns the native helper and begins capturing the target IDE window.
func (b *SidecarBridge) StartCapture(pid uint32, titleHint string, maxWidth uint16, idleFps, activeFps uint8) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.conn == nil {
		if err := b.spawnLocked(); err != nil {
			return err
		}
	}

	titleBytes := []byte(titleHint)
	payload := make([]byte, 10+len(titleBytes))
	binary.BigEndian.PutUint32(payload[0:4], pid)
	binary.BigEndian.PutUint16(payload[4:6], maxWidth)
	payload[6] = idleFps
	payload[7] = activeFps
	binary.BigEndian.PutUint16(payload[8:10], uint16(len(titleBytes)))
	copy(payload[10:], titleBytes)
	return b.sendLocked(msgStartCapture, payload)
}

// StopCapture stops capture and tears down the lazy native helper to free RAM/GPU resources.
func (b *SidecarBridge) StopCapture() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil {
		_ = b.sendLocked(msgStopCapture, nil)
		_ = b.conn.Close()
		b.conn = nil
	}
	if b.listener != nil {
		_ = b.listener.Close()
		b.listener = nil
	}
	if b.sockPath != "" {
		_ = os.Remove(b.sockPath)
		b.sockPath = ""
	}
	if b.cmd != nil && b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
		b.cmd = nil
	}
}

// ForceKeyframe requests an immediate IDR keyframe from the native encoder.
func (b *SidecarBridge) ForceKeyframe() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn == nil {
		return nil
	}
	return b.sendLocked(msgForceKeyframe, nil)
}

// SetControl toggles remote mouse/keyboard injection and the persistent on-screen indicator.
func (b *SidecarBridge) SetControl(enabled bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn == nil {
		return errors.New("screen share not active")
	}
	v := byte(0)
	if enabled {
		v = 1
	}
	return b.sendLocked(msgSetControl, []byte{v})
}

// SendMouse forwards a normalized mouse event to the native helper.
func (b *SidecarBridge) SendMouse(xNorm, yNorm float32, button, action byte, wheelDelta float32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn == nil {
		return nil
	}
	buf := make([]byte, 14)
	binary.BigEndian.PutUint32(buf[0:4], math.Float32bits(xNorm))
	binary.BigEndian.PutUint32(buf[4:8], math.Float32bits(yNorm))
	buf[8] = button
	buf[9] = action
	binary.BigEndian.PutUint32(buf[10:14], math.Float32bits(wheelDelta))
	return b.sendLocked(msgInputMouse, buf)
}

// SendKey forwards a key event to the native helper.
func (b *SidecarBridge) SendKey(keyCode uint16, modifiers, action byte, utf8Text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn == nil {
		return nil
	}
	tb := []byte(utf8Text)
	buf := make([]byte, 6+len(tb))
	binary.BigEndian.PutUint16(buf[0:2], keyCode)
	buf[2] = modifiers
	buf[3] = action
	binary.BigEndian.PutUint16(buf[4:6], uint16(len(tb)))
	copy(buf[6:], tb)
	return b.sendLocked(msgInputKey, buf)
}

func (b *SidecarBridge) spawnLocked() error {
	if b.helperPath == "" {
		p, err := ResolveHelperPath()
		if err != nil {
			return err
		}
		b.helperPath = p
	}
	sockPath := filepath.Join(os.TempDir(), fmt.Sprintf("devcockpit-sc-%d.sock", os.Getpid()))
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return err
	}
	b.listener = ln
	b.sockPath = sockPath

	cmd := exec.Command(b.helperPath, "--socket", sockPath)
	if err := cmd.Start(); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return err
	}
	b.cmd = cmd

	conn, err := ln.Accept()
	if err != nil {
		_ = cmd.Process.Kill()
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return err
	}
	b.conn = conn
	go b.readLoop(conn)
	return nil
}

func (b *SidecarBridge) readLoop(conn net.Conn) {
	header := make([]byte, 5)
	for {
		if _, err := io.ReadFull(conn, header); err != nil {
			return
		}
		msgType := header[0]
		length := binary.BigEndian.Uint32(header[1:5])
		if length > 16*1024*1024 {
			return
		}
		body := make([]byte, length)
		if length > 0 {
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
		}
		switch msgType {
		case msgVideoNAL:
			if len(body) >= 9 && b.onNAL != nil {
				pts := binary.BigEndian.Uint64(body[0:8])
				isKey := body[8] == 1
				b.onNAL(pts, isKey, body[9:])
			}
		case msgLocalActivity:
			if b.onActivity != nil {
				b.onActivity()
			}
		case msgWindowState:
			if len(body) >= 1 && b.onWinStatus != nil {
				b.onWinStatus(body[0])
			}
		}
	}
}

func (b *SidecarBridge) sendLocked(msgType byte, payload []byte) error {
	if b.conn == nil {
		return errors.New("sidecar disconnected")
	}
	hdr := make([]byte, 5)
	hdr[0] = msgType
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if _, err := b.conn.Write(hdr); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := b.conn.Write(payload)
		return err
	}
	return nil
}
