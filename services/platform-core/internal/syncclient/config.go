package syncclient

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	ServerURL     string `json:"server_url"`
	Token         string `json:"token,omitempty"`         // only persisted when no OS keyring exists
	TokenStorage  string `json:"token_storage,omitempty"` // "keyring" | "file"
	UserEmail     string `json:"user_email,omitempty"`
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceName string `json:"workspace_name,omitempty"`
	RootID        string `json:"root_id"`
	LocalDir      string `json:"local_dir"`
	IntervalSec   int    `json:"interval_sec"` // full reconcile cadence; change detection is event/stamp driven
	Paused        bool   `json:"paused"`
	Notify        bool   `json:"notify"`

	ExcludedPaths  []string `json:"excluded_paths,omitempty"`  // selective sync: remote folders NOT synced
	IgnorePatterns []string `json:"ignore_patterns,omitempty"` // glob rules (also read from .fasteda-ignore)
	OnDemand       bool     `json:"on_demand"`                 // new cloud files appear as placeholders
	OnDemandMinMB  int      `json:"on_demand_min_mb"`          // only files >= this size become placeholders (0 = all)
	BandwidthKBps  int      `json:"bandwidth_kbps,omitempty"`  // legacy shared limit; migrated into upload/download
	UploadKBps     int      `json:"upload_kbps,omitempty"`     // 0 = unlimited
	DownloadKBps   int      `json:"download_kbps,omitempty"`   // 0 = unlimited
	Proxy          string   `json:"proxy,omitempty"`           // explicit proxy URL (default: env)
}

func DefaultConfigDir() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "fasteda-drive")
	}
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		return filepath.Join(base, "fasteda-drive")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "fasteda-drive")
}

func DefaultConfigPath() string { return filepath.Join(DefaultConfigDir(), "config.json") }
func DefaultStatePath() string  { return filepath.Join(DefaultConfigDir(), "state.json") }

func DefaultLocalDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "FastedaDrive")
}

func tokenAccount(cfg *Config) string {
	return strings.TrimRight(cfg.ServerURL, "/") + "|" + cfg.UserEmail
}

func LoadConfig(p string) (*Config, error) {
	cfg := &Config{
		ServerURL:   "http://127.0.0.1:8080",
		LocalDir:    DefaultLocalDir(),
		IntervalSec: 60,
		Notify:      true,
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(b, cfg); err != nil {
		return nil, err
	}
	if cfg.IntervalSec < 5 {
		cfg.IntervalSec = 60
	}
	if cfg.LocalDir == "" {
		cfg.LocalDir = DefaultLocalDir()
	}
	switch {
	case cfg.Token == "" && cfg.TokenStorage == "keyring":
		if t, err := currentTokenStore().Load(tokenAccount(cfg)); err == nil {
			cfg.Token = t
		}
	case cfg.Token != "" && currentTokenStore().Name() == "keyring":
		// migrate a legacy plain-text token into the OS keyring and scrub the file
		_ = SaveConfig(p, cfg)
	}
	return cfg, nil
}

// SaveConfig writes the config (0600). The token goes to the OS keyring when one is available,
// otherwise it stays in the 0600 file.
func SaveConfig(p string, cfg *Config) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	out := *cfg
	if cfg.Token != "" {
		if st := currentTokenStore(); st.Name() == "keyring" {
			if err := st.Save(tokenAccount(cfg), cfg.Token); err == nil {
				out.Token = ""
				out.TokenStorage = "keyring"
			} else {
				out.TokenStorage = "file"
			}
		} else {
			out.TokenStorage = "file"
		}
	} else if out.TokenStorage == "" {
		out.TokenStorage = ""
	}
	cfg.TokenStorage = out.TokenStorage
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ClearToken removes the stored credential (logout).
func ClearToken(cfg *Config) {
	if cfg.TokenStorage == "keyring" {
		_ = currentTokenStore().Delete(tokenAccount(cfg))
	}
	cfg.Token = ""
	cfg.TokenStorage = ""
}

// MigrateBandwidth folds the legacy single limit into the separate upload and
// download limits (only when neither new field has been set).
func (c *Config) MigrateBandwidth() {
	if c.BandwidthKBps > 0 && c.UploadKBps == 0 && c.DownloadKBps == 0 {
		c.UploadKBps, c.DownloadKBps = c.BandwidthKBps, c.BandwidthKBps
	}
	c.BandwidthKBps = 0
}
