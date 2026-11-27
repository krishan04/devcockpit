package security

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const DefaultDeviceTTL = 30 * 24 * time.Hour

var (
	ErrDeviceNotFound = errors.New("device not found")
	ErrDeviceRevoked  = errors.New("device revoked")
	ErrDeviceExpired  = errors.New("device expired")
	ErrDeviceAuth     = errors.New("invalid device credentials")
)

// DeviceRecord represents a paired browser device stored in ~/.devcockpit/devices.json.
type DeviceRecord struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	KeyHex    string     `json:"key_hex"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	Revoked   bool       `json:"revoked"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// DeviceStore manages paired devices with 0600 persistence.
type DeviceStore struct {
	mu      sync.Mutex
	path    string
	devices map[string]DeviceRecord
}

// LoadDeviceStore reads ~/.devcockpit/devices.json (creating an empty store if absent).
func LoadDeviceStore(path string) (*DeviceStore, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, ".devcockpit", "devices.json")
	}
	ds := &DeviceStore{
		path:    path,
		devices: make(map[string]DeviceRecord),
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ds, nil
	}
	if err != nil {
		return nil, err
	}
	var list []DeviceRecord
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	for _, d := range list {
		ds.devices[d.ID] = d
	}
	return ds, nil
}

// RegisterDevice mints a new device ID and 256-bit key, persisting it with 0600 perms.
func (s *DeviceStore) RegisterDevice(name string, ttl time.Duration) (DeviceRecord, error) {
	if ttl <= 0 {
		ttl = DefaultDeviceTTL
	}
	if name == "" {
		name = "browser"
	}
	var idBytes [8]byte
	var keyBytes [32]byte
	if _, err := io.ReadFull(rand.Reader, idBytes[:]); err != nil {
		return DeviceRecord{}, err
	}
	if _, err := io.ReadFull(rand.Reader, keyBytes[:]); err != nil {
		return DeviceRecord{}, err
	}
	now := time.Now().UTC()
	rec := DeviceRecord{
		ID:        "dev_" + hex.EncodeToString(idBytes[:]),
		Name:      name,
		KeyHex:    hex.EncodeToString(keyBytes[:]),
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices[rec.ID] = rec
	if err := s.saveLocked(); err != nil {
		return DeviceRecord{}, err
	}
	return rec, nil
}

// Authenticate validates a device ID, per-device key, revocation status, and expiration.
func (s *DeviceStore) Authenticate(id, keyHex string, now time.Time) (DeviceRecord, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.devices[id]
	if !ok {
		return DeviceRecord{}, ErrDeviceNotFound
	}
	if rec.Revoked {
		return DeviceRecord{}, ErrDeviceRevoked
	}
	if !now.Before(rec.ExpiresAt) {
		return DeviceRecord{}, ErrDeviceExpired
	}
	if len(keyHex) == 0 || !hmac.Equal([]byte(keyHex), []byte(rec.KeyHex)) {
		return DeviceRecord{}, ErrDeviceAuth
	}
	return rec, nil
}

// List returns all known device records.
func (s *DeviceStore) List() []DeviceRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]DeviceRecord, 0, len(s.devices))
	for _, d := range s.devices {
		out = append(out, d)
	}
	return out
}

// Revoke marks a specific device revoked and saves the store.
func (s *DeviceStore) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.devices[id]
	if !ok {
		return ErrDeviceNotFound
	}
	now := time.Now().UTC()
	rec.Revoked = true
	rec.RevokedAt = &now
	s.devices[id] = rec
	return s.saveLocked()
}

// RevokeAll marks every paired device revoked and saves the store.
func (s *DeviceStore) RevokeAll() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for id, rec := range s.devices {
		rec.Revoked = true
		rec.RevokedAt = &now
		s.devices[id] = rec
	}
	return s.saveLocked()
}

func (s *DeviceStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	list := make([]DeviceRecord, 0, len(s.devices))
	for _, d := range s.devices {
		list = append(list, d)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, raw, 0o600)
}
