// Package security implements devcockpit's pairing, Noise NK handshake, device revocation,
// secret redaction, command safety filtering, and local audit logging.
//
// Pairing Code vs. URL Fragment Key:
//   - The URL #fragment carries the daemon's long-term static X25519 public key (identityPub),
//     loaded from ~/.devcockpit/identity.key. It enables the Noise NK (-> e, es; <- e, ee)
//     authenticated handshake and forward-secure ChaCha20-Poly1305 transport encryption.
//     Because browsers generate a fresh ephemeral X25519 keypair per session and the daemon's
//     private static key never leaves the machine, a leaked URL alone cannot impersonate the
//     daemon or decrypt past or future sessions.
//   - The 6-digit pairing code ONLY authorizes a browser's first connection to mint a
//     per-device credential (stored in ~/.devcockpit/devices.json). It is single-use, expires
//     after 5 minutes, and locks out permanently after MaxPairingAttempts (5) failures.
package security

import (
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/curve25519"
)

const (
	PairingTTL         = 5 * time.Minute
	MaxPairingAttempts = 5
	noiseProtocolName  = "Noise_NK_25519_ChaChaPoly_SHA256"
	noisePrologue      = "devcockpit-v1.1"
)

var (
	ErrPairingExpired = errors.New("pairing code expired")
	ErrPairingUsed    = errors.New("pairing code already used")
	ErrPairingLocked  = errors.New("pairing code locked after too many failed attempts")
	ErrInvalidCode    = errors.New("invalid pairing code")
	ErrReplayOrAuth   = errors.New("decryption or authentication failed")
	ErrBadHandshake   = errors.New("invalid Noise NK handshake message")
)

// IdentityKey is the daemon's persistent long-term static X25519 keypair.
type IdentityKey struct {
	Private [32]byte
	Public  [32]byte
}

type storedIdentityKey struct {
	PrivateHex string `json:"private_hex"`
	PublicHex  string `json:"public_hex"`
}

// LoadOrCreateIdentityKey loads the daemon's static X25519 keypair from path (0600),
// generating and persisting it if it does not yet exist.
func LoadOrCreateIdentityKey(path string) (*IdentityKey, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, ".devcockpit", "identity.key")
	}

	if data, err := os.ReadFile(path); err == nil {
		var stored storedIdentityKey
		if err := json.Unmarshal(data, &stored); err == nil {
			priv, err1 := hex.DecodeString(stored.PrivateHex)
			pub, err2 := hex.DecodeString(stored.PublicHex)
			if err1 == nil && err2 == nil && len(priv) == 32 && len(pub) == 32 {
				id := &IdentityKey{}
				copy(id.Private[:], priv)
				copy(id.Public[:], pub)
				return id, nil
			}
		}
	}

	priv, pub, err := GenerateECDHKeypair()
	if err != nil {
		return nil, err
	}
	id := &IdentityKey{Private: priv, Public: pub}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(storedIdentityKey{
		PrivateHex: hex.EncodeToString(id.Private[:]),
		PublicHex:  hex.EncodeToString(id.Public[:]),
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return nil, err
	}
	return id, nil
}

// PublicFragment returns the base64url-encoded static public key for the URL #fragment.
func (id *IdentityKey) PublicFragment() string {
	return base64.RawURLEncoding.EncodeToString(id.Public[:])
}

// Pairing holds a single-use, rate-limited 6-digit pairing code and session ID.
type Pairing struct {
	mu        sync.Mutex
	SessionID string
	Code      string
	Identity  *IdentityKey
	ExpiresAt time.Time
	Used      bool
	Attempts  int
	LockedOut bool
}

// GeneratePairing creates a new session ID and 6-digit single-use pairing code.
func GeneratePairing(id *IdentityKey, ttl time.Duration) (*Pairing, error) {
	if id == nil {
		return nil, errors.New("identity key required")
	}
	if ttl <= 0 {
		ttl = PairingTTL
	}
	var sidBytes [16]byte
	if _, err := io.ReadFull(rand.Reader, sidBytes[:]); err != nil {
		return nil, err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return nil, err
	}
	return &Pairing{
		SessionID: hex.EncodeToString(sidBytes[:]),
		Code:      fmt.Sprintf("%06d", n.Int64()),
		Identity:  id,
		ExpiresAt: time.Now().Add(ttl),
	}, nil
}

// PairingURL builds the pairing URL carrying the daemon's static public key in #fragment.
func (p *Pairing) PairingURL(baseURL string) string {
	return fmt.Sprintf("%s/pair/%s#%s", baseURL, p.SessionID, p.Identity.PublicFragment())
}

// ConsumeCode verifies and consumes the single-use pairing code, locking out after MaxPairingAttempts.
func (p *Pairing) ConsumeCode(code string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.LockedOut {
		return ErrPairingLocked
	}
	if p.Used {
		return ErrPairingUsed
	}
	if time.Now().After(p.ExpiresAt) {
		return ErrPairingExpired
	}
	if !hmac.Equal([]byte(code), []byte(p.Code)) {
		p.Attempts++
		if p.Attempts >= MaxPairingAttempts {
			p.LockedOut = true
			return ErrPairingLocked
		}
		return ErrInvalidCode
	}
	p.Used = true
	return nil
}

// GenerateECDHKeypair generates an X25519 keypair.
func GenerateECDHKeypair() (priv, pub [32]byte, err error) {
	if _, err = io.ReadFull(rand.Reader, priv[:]); err != nil {
		return priv, pub, err
	}
	pubSlice, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		return priv, pub, err
	}
	copy(pub[:], pubSlice)
	return priv, pub, nil
}

// ComputeECDH computes the X25519 shared secret.
func ComputeECDH(priv, peerPub [32]byte) ([]byte, error) {
	return curve25519.X25519(priv[:], peerPub[:])
}

func noiseHKDF2(ck, input []byte) (out1, out2 [32]byte) {
	prkMac := hmac.New(sha256.New, ck)
	prkMac.Write(input)
	tempKey := prkMac.Sum(nil)

	m1 := hmac.New(sha256.New, tempKey)
	m1.Write([]byte{0x01})
	copy(out1[:], m1.Sum(nil))

	m2 := hmac.New(sha256.New, tempKey)
	m2.Write(out1[:])
	m2.Write([]byte{0x02})
	copy(out2[:], m2.Sum(nil))
	return out1, out2
}

func noiseMixHash(h *[32]byte, data []byte) {
	sum := sha256.New()
	sum.Write(h[:])
	sum.Write(data)
	copy(h[:], sum.Sum(nil))
}

func noiseInitState(rs [32]byte) (h, ck [32]byte) {
	copy(h[:], []byte(noiseProtocolName)) // len == 32
	copy(ck[:], h[:])
	noiseMixHash(&h, []byte(noisePrologue))
	noiseMixHash(&h, rs[:])
	return h, ck
}

// NoiseChannel provides directional ChaCha20-Poly1305 authenticated transport encryption.
type NoiseChannel struct {
	mu     sync.Mutex
	txAEAD cipher.AEAD
	rxAEAD cipher.AEAD
	txSeq  uint64
	rxSeq  uint64
}

func newNoiseChannel(txKey, rxKey [32]byte) (*NoiseChannel, error) {
	tx, err := chacha20poly1305.New(txKey[:])
	if err != nil {
		return nil, err
	}
	rx, err := chacha20poly1305.New(rxKey[:])
	if err != nil {
		return nil, err
	}
	return &NoiseChannel{txAEAD: tx, rxAEAD: rx}, nil
}

// Seal encrypts plaintext with a monotonic 64-bit sequence number.
func (c *NoiseChannel) Seal(plaintext []byte) []byte {
	c.mu.Lock()
	seq := c.txSeq
	c.txSeq++
	c.mu.Unlock()

	var nonce [chacha20poly1305.NonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:], seq)

	out := make([]byte, 8, 8+len(plaintext)+c.txAEAD.Overhead())
	binary.BigEndian.PutUint64(out, seq)
	return c.txAEAD.Seal(out, nonce[:], plaintext, nil)
}

// Open decrypts and authenticates ciphertext, rejecting replayed or out-of-order sequences.
func (c *NoiseChannel) Open(packet []byte) ([]byte, error) {
	if len(packet) < 8+c.rxAEAD.Overhead() {
		return nil, ErrReplayOrAuth
	}
	seq := binary.BigEndian.Uint64(packet[:8])

	c.mu.Lock()
	if seq < c.rxSeq {
		c.mu.Unlock()
		return nil, ErrReplayOrAuth
	}
	c.mu.Unlock()

	var nonce [chacha20poly1305.NonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:], seq)

	pt, err := c.rxAEAD.Open(nil, nonce[:], packet[8:], nil)
	if err != nil {
		return nil, ErrReplayOrAuth
	}

	c.mu.Lock()
	if seq >= c.rxSeq {
		c.rxSeq = seq + 1
	}
	c.mu.Unlock()
	return pt, nil
}

// NoiseInitiatorState holds ephemeral state during browser-side Noise NK handshake.
type NoiseInitiatorState struct {
	ePriv [32]byte
	h     [32]byte
	ck    [32]byte
}

// NoiseNKInitiate starts a Noise_NK_25519_ChaChaPoly_SHA256 handshake (Message 1: -> e, es).
func NoiseNKInitiate(rs [32]byte, payload []byte) (msg1 []byte, st *NoiseInitiatorState, err error) {
	ePriv, _, err := GenerateECDHKeypair()
	if err != nil {
		return nil, nil, err
	}
	return NoiseNKInitiateWithEphemeral(rs, ePriv, payload)
}

// NoiseNKInitiateWithEphemeral runs Message 1 with an explicit ephemeral private key (for deterministic vectors).
func NoiseNKInitiateWithEphemeral(rs, ePriv [32]byte, payload []byte) ([]byte, *NoiseInitiatorState, error) {
	ePubSlice, err := curve25519.X25519(ePriv[:], curve25519.Basepoint)
	if err != nil {
		return nil, nil, err
	}
	var ePub [32]byte
	copy(ePub[:], ePubSlice)

	h, ck := noiseInitState(rs)
	noiseMixHash(&h, ePub[:])

	es, err := ComputeECDH(ePriv, rs)
	if err != nil {
		return nil, nil, err
	}
	var k1 [32]byte
	ck, k1 = noiseHKDF2(ck[:], es)

	aead, err := chacha20poly1305.New(k1[:])
	if err != nil {
		return nil, nil, err
	}
	var zeroNonce [chacha20poly1305.NonceSize]byte
	ct1 := aead.Seal(nil, zeroNonce[:], payload, h[:])
	noiseMixHash(&h, ct1)

	msg1 := make([]byte, 32+len(ct1))
	copy(msg1[:32], ePub[:])
	copy(msg1[32:], ct1)
	return msg1, &NoiseInitiatorState{ePriv: ePriv, h: h, ck: ck}, nil
}

// NoiseNKFinalize completes the initiator handshake (Message 2: <- e, ee) and splits transport keys.
func (st *NoiseInitiatorState) NoiseNKFinalize(msg2 []byte) (payload2 []byte, ch *NoiseChannel, err error) {
	if len(msg2) < 32+chacha20poly1305.Overhead {
		return nil, nil, ErrBadHandshake
	}
	var rePub [32]byte
	copy(rePub[:], msg2[:32])
	ct2 := msg2[32:]

	h := st.h
	noiseMixHash(&h, rePub[:])

	ee, err := ComputeECDH(st.ePriv, rePub)
	if err != nil {
		return nil, nil, ErrBadHandshake
	}
	ck, k2 := noiseHKDF2(st.ck[:], ee)

	aead, err := chacha20poly1305.New(k2[:])
	if err != nil {
		return nil, nil, err
	}
	var zeroNonce [chacha20poly1305.NonceSize]byte
	pt2, err := aead.Open(nil, zeroNonce[:], ct2, h[:])
	if err != nil {
		return nil, nil, ErrReplayOrAuth
	}

	c1, c2 := noiseHKDF2(ck[:], nil)
	ch, err = newNoiseChannel(c1, c2)
	if err != nil {
		return nil, nil, err
	}
	return pt2, ch, nil
}

// NoiseNKRespond verifies Message 1 on the daemon, generates ephemeral Message 2, and splits transport keys.
func NoiseNKRespond(id *IdentityKey, msg1 []byte, buildResp func(payload1 []byte) ([]byte, error)) (msg2 []byte, ch *NoiseChannel, err error) {
	rePriv, _, err := GenerateECDHKeypair()
	if err != nil {
		return nil, nil, err
	}
	return NoiseNKRespondWithEphemeral(id, rePriv, msg1, buildResp)
}

// NoiseNKRespondWithEphemeral runs Message 2 with an explicit responder ephemeral key (for deterministic vectors).
func NoiseNKRespondWithEphemeral(id *IdentityKey, rePriv [32]byte, msg1 []byte, buildResp func(payload1 []byte) ([]byte, error)) ([]byte, *NoiseChannel, error) {
	if id == nil || len(msg1) < 32+chacha20poly1305.Overhead {
		return nil, nil, ErrBadHandshake
	}
	var ePub [32]byte
	copy(ePub[:], msg1[:32])
	ct1 := msg1[32:]

	h, ck := noiseInitState(id.Public)
	noiseMixHash(&h, ePub[:])

	es, err := ComputeECDH(id.Private, ePub)
	if err != nil {
		return nil, nil, ErrBadHandshake
	}
	var k1 [32]byte
	ck, k1 = noiseHKDF2(ck[:], es)

	aead1, err := chacha20poly1305.New(k1[:])
	if err != nil {
		return nil, nil, err
	}
	var zeroNonce [chacha20poly1305.NonceSize]byte
	pt1, err := aead1.Open(nil, zeroNonce[:], ct1, h[:])
	if err != nil {
		return nil, nil, ErrReplayOrAuth
	}
	noiseMixHash(&h, ct1)

	respPayload, err := buildResp(pt1)
	if err != nil {
		return nil, nil, err
	}

	rePubSlice, err := curve25519.X25519(rePriv[:], curve25519.Basepoint)
	if err != nil {
		return nil, nil, err
	}
	var rePub [32]byte
	copy(rePub[:], rePubSlice)
	noiseMixHash(&h, rePub[:])

	ee, err := ComputeECDH(rePriv, ePub)
	if err != nil {
		return nil, nil, ErrBadHandshake
	}
	var k2 [32]byte
	ck, k2 = noiseHKDF2(ck[:], ee)

	aead2, err := chacha20poly1305.New(k2[:])
	if err != nil {
		return nil, nil, err
	}
	ct2 := aead2.Seal(nil, zeroNonce[:], respPayload, h[:])

	c1, c2 := noiseHKDF2(ck[:], nil)
	ch, err := newNoiseChannel(c2, c1) // daemon tx=c2, rx=c1
	if err != nil {
		return nil, nil, err
	}

	msg2 := make([]byte, 32+len(ct2))
	copy(msg2[:32], rePub[:])
	copy(msg2[32:], ct2)
	return msg2, ch, nil
}
