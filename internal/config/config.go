package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

const DefaultRelayURL = ""

// Config holds persisted user settings in ~/.devcockpit/config.json.
type Config struct {
	mu             sync.Mutex
	path           string
	RelayURL       string `json:"relay_url"`
	TelegramToken  string `json:"telegram_token,omitempty"`
	TelegramUserID int64  `json:"telegram_user_id,omitempty"`
	KeepAwake      bool   `json:"keep_awake"`
	LowBatteryPct  int    `json:"low_battery_pct"`
	DeviceTTLDays  int    `json:"device_ttl_days"`
	ShellHookAdded bool   `json:"shell_hook_added"`
}

// Dir returns ~/.devcockpit (or overridden directory).
func Dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".devcockpit"), nil
}

// Load reads ~/.devcockpit/config.json, returning defaults if not yet created.
func Load(customPath string) (*Config, error) {
	path := customPath
	if path == "" {
		dir, err := Dir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(dir, "config.json")
	}

	cfg := &Config{
		path:          path,
		RelayURL:      DefaultRelayURL,
		KeepAwake:     true,
		LowBatteryPct: 20,
		DeviceTTLDays: 30,
	}

	if env := os.Getenv("DEVCOCKPIT_RELAY_URL"); env != "" {
		cfg.RelayURL = env
	}

	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	if env := os.Getenv("DEVCOCKPIT_RELAY_URL"); env != "" {
		cfg.RelayURL = env
	}
	if cfg.LowBatteryPct <= 0 {
		cfg.LowBatteryPct = 20
	}
	if cfg.DeviceTTLDays <= 0 {
		cfg.DeviceTTLDays = 30
	}
	cfg.path = path
	return cfg, nil
}

// Save writes configuration to disk with 0600 permissions.
func (c *Config) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.path, data, 0o600)
}

// Path returns the config file path.
func (c *Config) Path() string {
	return c.path
}
