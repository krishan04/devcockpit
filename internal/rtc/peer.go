package rtc

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/devcockpit/devcockpit/internal/security"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

var dtlsFingerprintRe = regexp.MustCompile(`(?im)^a=fingerprint:sha-256\s+([0-9A-F:]+)\s*$`)

// SignedSignal carries a WebRTC SDP or ICE payload inside the Noise NK encrypted channel.
// No k_dtls key is derived: authenticity comes from ChaCha20-Poly1305 AEAD over the SDP.
type SignedSignal struct {
	Type        string                     `json:"type"` // "offer" | "answer" | "ice"
	SDP         *webrtc.SessionDescription `json:"sdp,omitempty"`
	Candidate   *webrtc.ICECandidateInit   `json:"candidate,omitempty"`
	Fingerprint string                     `json:"fingerprint,omitempty"`
}

// ExtractDTLSFingerprint parses the SHA-256 DTLS fingerprint from an SDP.
func ExtractDTLSFingerprint(sdp string) string {
	m := dtlsFingerprintRe.FindStringSubmatch(sdp)
	if len(m) < 2 {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(m[1]))
}

// PeerSession wraps a pion/webrtc PeerConnection with Noise-authenticated SDP DTLS verification.
type PeerSession struct {
	mu          sync.Mutex
	DeviceID    string
	pc          *webrtc.PeerConnection
	videoTrack  *webrtc.TrackLocalStaticSample
	termDC      *webrtc.DataChannel
	controlDC   *webrtc.DataChannel
	noise       *security.NoiseChannel
	controlGate bool

	OnTermInput   func(data []byte)
	OnControlMsg  func(msg ControlMessage)
	OnStateChange func(webrtc.PeerConnectionState)
}

// ControlMessage represents a remote screen/control or session command over the DataChannel.
type ControlMessage struct {
	Type       string  `json:"type"` // "screen_start" | "screen_stop" | "take_control" | "mouse" | "key"
	Enabled    bool    `json:"enabled,omitempty"`
	XNorm      float32 `json:"x,omitempty"`
	YNorm      float32 `json:"y,omitempty"`
	Button     uint8   `json:"button,omitempty"`
	Action     uint8   `json:"action,omitempty"`
	WheelDelta float32 `json:"wheel,omitempty"`
	KeyCode    uint16  `json:"key_code,omitempty"`
	Modifiers  uint8   `json:"mods,omitempty"`
	UTF8       string  `json:"utf8,omitempty"`
}

// NewPeerSession creates a WebRTC PeerConnection with H.264 video and control/term channels.
func NewPeerSession(deviceID string, iceServers []webrtc.ICEServer, noise *security.NoiseChannel) (*PeerSession, error) {
	if len(iceServers) == 0 {
		iceServers = []webrtc.ICEServer{{URLs: []string{"stun:stun.l.google.com:19302"}}}
	}
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{ICEServers: iceServers})
	if err != nil {
		return nil, err
	}

	videoTrack, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264},
		"ide-window",
		"devcockpit",
	)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	if _, err := pc.AddTrack(videoTrack); err != nil {
		_ = pc.Close()
		return nil, err
	}

	ps := &PeerSession{
		DeviceID:   deviceID,
		pc:         pc,
		videoTrack: videoTrack,
		noise:      noise,
	}

	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if ps.OnStateChange != nil {
			ps.OnStateChange(s)
		}
	})

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		switch dc.Label() {
		case "term":
			ps.mu.Lock()
			ps.termDC = dc
			ps.mu.Unlock()
			dc.OnMessage(func(msg webrtc.DataChannelMessage) {
				if ps.OnTermInput != nil {
					ps.OnTermInput(msg.Data)
				}
			})
		case "control":
			ps.mu.Lock()
			ps.controlDC = dc
			ps.mu.Unlock()
			dc.OnMessage(func(msg webrtc.DataChannelMessage) {
				var cm ControlMessage
				if err := json.Unmarshal(msg.Data, &cm); err != nil {
					return
				}
				ps.mu.Lock()
				if cm.Type == "take_control" {
					ps.controlGate = cm.Enabled
				}
				if (cm.Type == "mouse" || cm.Type == "key") && !ps.controlGate {
					ps.mu.Unlock()
					return
				}
				ps.mu.Unlock()
				if ps.OnControlMsg != nil {
					ps.OnControlMsg(cm)
				}
			})
		}
	})

	return ps, nil
}

// AcceptOfferSignal processes an authenticated SignedSignal, verifies the SDP DTLS fingerprint,
// sets RemoteDescription, and returns the local SignedSignal Answer.
func (p *PeerSession) AcceptOfferSignal(sig SignedSignal) (*SignedSignal, error) {
	if sig.SDP == nil {
		return nil, errors.New("missing SDP in offer")
	}
	fp := ExtractDTLSFingerprint(sig.SDP.SDP)
	if fp == "" {
		return nil, errors.New("missing DTLS fingerprint in decrypted SDP")
	}
	if sig.Fingerprint != "" && !strings.EqualFold(sig.Fingerprint, fp) {
		return nil, errors.New("dtls fingerprint mismatch with decrypted SDP")
	}

	if err := p.pc.SetRemoteDescription(*sig.SDP); err != nil {
		return nil, err
	}
	ans, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return nil, err
	}
	gatherDone := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(ans); err != nil {
		return nil, err
	}
	<-gatherDone

	localSDP := p.pc.LocalDescription()
	localFP := ExtractDTLSFingerprint(localSDP.SDP)
	return &SignedSignal{
		Type:        "answer",
		SDP:         localSDP,
		Fingerprint: localFP,
	}, nil
}

// AcceptOffer opens the Noise-encrypted SDP, verifies its a=fingerprint:sha-256 directly,
// sets RemoteDescription (letting WebRTC enforce DTLS against that authenticated fingerprint),
// and returns the Noise-encrypted Answer.
func (p *PeerSession) AcceptOffer(pkt []byte) ([]byte, error) {
	pt, err := p.noise.Open(pkt)
	if err != nil {
		return nil, err
	}
	var sig SignedSignal
	if err := json.Unmarshal(pt, &sig); err != nil || sig.SDP == nil {
		return nil, errors.New("invalid encrypted offer")
	}
	ansSig, err := p.AcceptOfferSignal(sig)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(ansSig)
	if err != nil {
		return nil, err
	}
	return p.noise.Seal(raw), nil
}

// WriteH264Sample pushes Annex-B H.264 NAL units from the native capture sidecar onto WebRTC.
func (p *PeerSession) WriteH264Sample(annexB []byte, duration time.Duration) error {
	if duration <= 0 {
		duration = 33 * time.Millisecond
	}
	return p.videoTrack.WriteSample(media.Sample{
		Data:     annexB,
		Duration: duration,
	})
}

// SetControlGate enforces view-only vs Take Control state at the daemon boundary.
func (p *PeerSession) SetControlGate(enabled bool) {
	p.mu.Lock()
	p.controlGate = enabled
	dc := p.controlDC
	p.mu.Unlock()
	if dc != nil {
		payload, _ := json.Marshal(ControlMessage{Type: "take_control", Enabled: enabled})
		_ = dc.Send(payload)
	}
}

// SendTerminal sends redacted terminal bytes over the WebRTC term DataChannel.
func (p *PeerSession) SendTerminal(data []byte) error {
	p.mu.Lock()
	dc := p.termDC
	p.mu.Unlock()
	if dc == nil {
		return fmt.Errorf("term datachannel not open")
	}
	return dc.Send(data)
}

// Close closes the PeerConnection.
func (p *PeerSession) Close() error {
	return p.pc.Close()
}
