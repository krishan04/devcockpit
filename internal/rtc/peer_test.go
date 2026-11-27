package rtc

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devcockpit/devcockpit/internal/security"
	"github.com/pion/webrtc/v4"
)

func TestAcceptOfferAuthenticatedSDPFingerprint(t *testing.T) {
	id, err := security.LoadOrCreateIdentityKey(filepath.Join(t.TempDir(), "identity.key"))
	if err != nil {
		t.Fatal(err)
	}
	msg1, ist, err := security.NoiseNKInitiate(id.Public, []byte(`{"device":"test"}`))
	if err != nil {
		t.Fatal(err)
	}
	msg2, daemonNoise, err := security.NoiseNKRespond(id, msg1, func([]byte) ([]byte, error) {
		return []byte(`{"ok":true}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, browserNoise, err := ist.NoiseNKFinalize(msg2)
	if err != nil {
		t.Fatal(err)
	}

	daemonPeer, err := NewPeerSession("dev_1", nil, daemonNoise)
	if err != nil {
		t.Fatal(err)
	}
	defer daemonPeer.Close()

	browserPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer browserPC.Close()

	_, _ = browserPC.CreateDataChannel("term", nil)
	offer, err := browserPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherDone := webrtc.GatheringCompletePromise(browserPC)
	if err := browserPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gatherDone

	localSDP := browserPC.LocalDescription()
	fp := ExtractDTLSFingerprint(localSDP.SDP)
	if fp == "" {
		t.Fatal("expected DTLS fingerprint in offer SDP")
	}

	// Tampered SDP fingerprint mismatch must be rejected
	badSig, _ := json.Marshal(SignedSignal{
		Type:        "offer",
		SDP:         localSDP,
		Fingerprint: "00:00:00:00",
	})
	if _, err := daemonPeer.AcceptOffer(browserNoise.Seal(badSig)); err == nil {
		t.Fatal("expected mismatched DTLS fingerprint rejection")
	}

	// Valid authenticated offer must succeed and return Answer whose SDP fingerprint matches
	goodSig, _ := json.Marshal(SignedSignal{
		Type:        "offer",
		SDP:         localSDP,
		Fingerprint: fp,
	})
	ansPkt, err := daemonPeer.AcceptOffer(browserNoise.Seal(goodSig))
	if err != nil {
		t.Fatalf("AcceptOffer failed: %v", err)
	}
	ansRaw, err := browserNoise.Open(ansPkt)
	if err != nil {
		t.Fatalf("browser failed to decrypt answer: %v", err)
	}
	var ansSig SignedSignal
	if err := json.Unmarshal(ansRaw, &ansSig); err != nil || ansSig.SDP == nil {
		t.Fatalf("invalid answer payload: %v", err)
	}
	ansFP := ExtractDTLSFingerprint(ansSig.SDP.SDP)
	if ansFP == "" || !strings.EqualFold(ansFP, ansSig.Fingerprint) {
		t.Fatalf("expected valid DTLS fingerprint in decrypted answer SDP, got %q vs %q", ansFP, ansSig.Fingerprint)
	}
}
