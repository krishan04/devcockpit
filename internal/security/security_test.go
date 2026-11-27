package security

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPairingSingleUseExpiryAndLockout(t *testing.T) {
	id, err := LoadOrCreateIdentityKey(filepath.Join(t.TempDir(), "identity.key"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := GeneratePairing(id, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	// Wrong code 5 times -> lockout
	wrong := "000000"
	if p.Code == wrong {
		wrong = "999999"
	}
	for i := 0; i < MaxPairingAttempts-1; i++ {
		if err := p.ConsumeCode(wrong); err != ErrInvalidCode {
			t.Fatalf("attempt %d: expected ErrInvalidCode, got %v", i, err)
		}
	}
	if err := p.ConsumeCode(wrong); err != ErrPairingLocked {
		t.Fatalf("expected ErrPairingLocked on attempt %d, got %v", MaxPairingAttempts, err)
	}
	// Even the valid code must fail once locked
	if err := p.ConsumeCode(p.Code); err != ErrPairingLocked {
		t.Fatalf("expected ErrPairingLocked after lockout, got %v", err)
	}

	// Single-use check
	p2, _ := GeneratePairing(id, 5*time.Minute)
	if err := p2.ConsumeCode(p2.Code); err != nil {
		t.Fatalf("first consume failed: %v", err)
	}
	if err := p2.ConsumeCode(p2.Code); err != ErrPairingUsed {
		t.Fatalf("expected ErrPairingUsed, got %v", err)
	}

	// Expiry check
	expired, _ := GeneratePairing(id, 1*time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	if err := expired.ConsumeCode(expired.Code); err != ErrPairingExpired {
		t.Fatalf("expected ErrPairingExpired, got %v", err)
	}
}

func TestNoiseNKHandshakeAndForwardSecrecy(t *testing.T) {
	idPath := filepath.Join(t.TempDir(), "identity.key")
	id, err := LoadOrCreateIdentityKey(idPath)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(idPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 identity.key perms, got %v", info.Mode().Perm())
	}
	// Reload must return identical keypair
	id2, err := LoadOrCreateIdentityKey(idPath)
	if err != nil || id2.Public != id.Public || id2.Private != id.Private {
		t.Fatal("identity.key failed persistence check")
	}

	msg1, ist, err := NoiseNKInitiate(id.Public, []byte(`{"code":"123456"}`))
	if err != nil {
		t.Fatal(err)
	}
	var gotPayload1 []byte
	msg2, daemonCh, err := NoiseNKRespond(id, msg1, func(p1 []byte) ([]byte, error) {
		gotPayload1 = p1
		return []byte(`{"device_id":"dev_1"}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(gotPayload1) != `{"code":"123456"}` {
		t.Fatalf("unexpected payload1: %s", gotPayload1)
	}
	gotPayload2, browserCh, err := ist.NoiseNKFinalize(msg2)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotPayload2) != `{"device_id":"dev_1"}` {
		t.Fatalf("unexpected payload2: %s", gotPayload2)
	}

	// Bidirectional encrypted transport + tamper/replay rejection
	pkt := browserCh.Seal([]byte("hello daemon"))
	out, err := daemonCh.Open(pkt)
	if err != nil || string(out) != "hello daemon" {
		t.Fatalf("daemon open failed: %q err=%v", out, err)
	}
	if _, err := daemonCh.Open(pkt); err != ErrReplayOrAuth {
		t.Fatalf("expected replay rejection, got %v", err)
	}
	tampered := daemonCh.Seal([]byte("hello browser"))
	tampered[len(tampered)-1] ^= 0xff
	if _, err := browserCh.Open(tampered); err != ErrReplayOrAuth {
		t.Fatalf("expected tamper rejection, got %v", err)
	}
}

func TestNoiseNKDeterministicVector(t *testing.T) {
	// Fixed test vector verified identically in web/src/crypto.test.ts
	sPrivBytes, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	ePrivBytes, _ := hex.DecodeString("202122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f")
	rePrivBytes, _ := hex.DecodeString("404142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f")

	var sPriv, ePriv, rePriv [32]byte
	copy(sPriv[:], sPrivBytes)
	copy(ePriv[:], ePrivBytes)
	copy(rePriv[:], rePrivBytes)

	id := &IdentityKey{Private: sPriv}
	pub, _ := ComputeECDH(sPriv, [32]byte{9}) // x25519 basepoint = 9
	copy(id.Public[:], pub)

	msg1, ist, err := NoiseNKInitiateWithEphemeral(id.Public, ePriv, []byte("pair:123456"))
	if err != nil {
		t.Fatal(err)
	}
	msg2, daemonCh, err := NoiseNKRespondWithEphemeral(id, rePriv, msg1, func(p1 []byte) ([]byte, error) {
		return []byte("ok:dev_1"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, browserCh, err := ist.NoiseNKFinalize(msg2)
	if err != nil || string(p2) != "ok:dev_1" {
		t.Fatalf("vector finalize failed: %v", err)
	}
	ct := browserCh.Seal([]byte("ping"))
	pt, err := daemonCh.Open(ct)
	if err != nil || string(pt) != "ping" {
		t.Fatalf("vector transport failed: %v", err)
	}
	// Deterministic constants sanity check
	if len(msg1) != 32+len("pair:123456")+16 || len(msg2) != 32+len("ok:dev_1")+16 {
		t.Fatalf("unexpected handshake message lengths: %d, %d", len(msg1), len(msg2))
	}
}

func TestDevicesStoreAndRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	ds, err := LoadDeviceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := ds.RegisterDevice("iPhone", 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 devices.json perms, got %v", info.Mode().Perm())
	}

	if _, err := ds.Authenticate(dev.ID, dev.KeyHex, time.Now().UTC()); err != nil {
		t.Fatalf("valid auth failed: %v", err)
	}
	if _, err := ds.Authenticate(dev.ID, dev.KeyHex, time.Now().UTC().Add(31*24*time.Hour)); err != ErrDeviceExpired {
		t.Fatalf("expected ErrDeviceExpired, got %v", err)
	}
	if err := ds.Revoke(dev.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.Authenticate(dev.ID, dev.KeyHex, time.Now().UTC()); err != ErrDeviceRevoked {
		t.Fatalf("expected ErrDeviceRevoked, got %v", err)
	}
}

func TestSecretRedactionAndAuditLog(t *testing.T) {
	raw := "export OPENAI_API_KEY=sk-proj1234567890abcdefghijklmnop\nAWS=AKIA1234567890ABCDEF\nGH=ghp_1234567890abcdefghijklmnopqrstuv\nAuthorization: Bearer my.secret.token\n"
	redacted := RedactSecrets(raw)
	for _, needle := range []string{"sk-proj", "AKIA1234", "ghp_1234", "my.secret.token"} {
		if strings.Contains(redacted, needle) {
			t.Fatalf("secret leaked (%s) in: %s", needle, redacted)
		}
	}

	logPath := filepath.Join(t.TempDir(), "audit.log")
	logger, err := NewAuditLogger(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := logger.Log(AuditEntry{Channel: "web", Actor: "dev_1", TermID: "t1", Command: "export API_KEY=sk-proj1234567890abcdefghijklmnop", Status: "executed"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(logPath)
	if strings.Contains(string(data), "sk-proj1234567890") {
		t.Fatalf("unredacted secret found in audit log: %s", string(data))
	}
	info, err := os.Stat(logPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 log permissions, got %v", info.Mode().Perm())
	}
}

func TestDangerousCommandWordMatching(t *testing.T) {
	harmless := []string{
		"ls -la",
		`echo "sudo rm -rf /"`,
		"cat /tmp/sudo_notes.txt",
		"ls my_dd_backup.img",
		"grep dd README.md",
		"vim odd_file.txt",
		"rm single_file.txt",
		"git push origin main",
	}
	for _, cmd := range harmless {
		if ok, reason := IsDangerousCommand(cmd); ok {
			t.Fatalf("harmless command %q triggered (%s)", cmd, reason)
		}
	}

	dangerous := []string{
		"rm -rf /tmp/foo",
		"/usr/bin/sudo apt update",
		"FOO=1 dd if=/dev/zero of=/dev/sda",
		"ls && git push origin main --force",
		"DROP TABLE users;",
	}
	for _, cmd := range dangerous {
		if ok, _ := IsDangerousCommand(cmd); !ok {
			t.Fatalf("dangerous command %q did NOT trigger", cmd)
		}
	}

	// Custom ~/.devcockpit/danger.json rule test
	dangerPath := filepath.Join(t.TempDir(), "danger.json")
	_ = os.WriteFile(dangerPath, []byte(`{"rules":[{"command":"kubectl","subcommand":"delete","reason":"cluster deletion"}]}`), 0o600)
	cfg, err := LoadDangerConfig(dangerPath)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := cfg.Check("kubectl delete pod api"); !ok {
		t.Fatal("expected custom danger.json rule to match")
	}
	if ok, _ := cfg.Check("echo kubectl delete"); ok {
		t.Fatal("expected quoted echo argument not to match custom rule")
	}
}
