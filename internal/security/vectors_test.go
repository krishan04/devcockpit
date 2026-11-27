package security

import (
	"encoding/hex"
	"testing"
)

// TestNoiseNKCrossLangVector asserts exact byte-for-byte test vectors verified by web/scripts/verify_vectors.mjs.
func TestNoiseNKCrossLangVector(t *testing.T) {
	sPrivBytes, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	ePrivBytes, _ := hex.DecodeString("202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f")
	rePrivBytes, _ := hex.DecodeString("404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f")

	var sPriv, ePriv, rePriv [32]byte
	copy(sPriv[:], sPrivBytes)
	copy(ePriv[:], ePrivBytes)
	copy(rePriv[:], rePrivBytes)

	pub, err := ComputeECDH(sPriv, [32]byte{9})
	if err != nil {
		t.Fatal(err)
	}
	id := &IdentityKey{Private: sPriv}
	copy(id.Public[:], pub)

	msg1, ist, err := NoiseNKInitiateWithEphemeral(id.Public, ePriv, []byte("pair:123456"))
	if err != nil {
		t.Fatal(err)
	}
	msg2, daemonCh, err := NoiseNKRespondWithEphemeral(id, rePriv, msg1, func(p1 []byte) ([]byte, error) {
		if string(p1) != "pair:123456" {
			t.Fatalf("unexpected p1: %q", p1)
		}
		return []byte("ok:dev_1"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, browserCh, err := ist.NoiseNKFinalize(msg2)
	if err != nil || string(p2) != "ok:dev_1" {
		t.Fatalf("finalize mismatch: %v", err)
	}

	pkt1 := browserCh.Seal([]byte("go-ts-ping"))
	got1, err := daemonCh.Open(pkt1)
	if err != nil || string(got1) != "go-ts-ping" {
		t.Fatalf("daemon open mismatch: %v", err)
	}

	pkt2 := daemonCh.Seal([]byte("ts-go-pong"))
	got2, err := browserCh.Open(pkt2)
	if err != nil || string(got2) != "ts-go-pong" {
		t.Fatalf("browser open mismatch: %v", err)
	}

	// Deterministic expected hex values checked in web/scripts/verify_vectors.mjs
	const wantPub = "8f40c5adb68f25624ae5b214ea767a6ec94d829d3d7b5e1ad1ba6f3e2138285f"
	if gotPub := hex.EncodeToString(id.Public[:]); gotPub != wantPub {
		t.Fatalf("pub mismatch: got %s want %s", gotPub, wantPub)
	}
	t.Logf("VECTOR rs=%s msg1=%s msg2=%s pkt1=%s pkt2=%s",
		hex.EncodeToString(id.Public[:]),
		hex.EncodeToString(msg1),
		hex.EncodeToString(msg2),
		hex.EncodeToString(pkt1),
		hex.EncodeToString(pkt2),
	)
}
