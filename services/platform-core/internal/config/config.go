package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

type OfficeConfig struct {
	Provider  string
	JWTSecret string
	DSURL     string // browser-facing Document Server URL
}

type Features struct {
	Watermark  bool
	OpenAPI    bool
	YjsPreview bool
}

type Config struct {
	Listen              string
	PublicURL           string // browser → Fasteda
	InternalURL         string // Document Server → Fasteda (docker host gateway etc.)
	DataDir             string
	DatabaseURL         string
	JWTSecret           string
	AdminEmail          string
	AdminPassword       string
	Office              OfficeConfig
	QuotaDefaultBytes   int64
	BlobUploadTokenTTL  int
	Features            Features
	MockDirectoryEnable bool
	// MockDirectoryPassword is the shared password of the built-in demo directory users
	// (ad.user / ipa.user) when MockDirectoryEnable is on. Empty means a random one is
	// generated at startup and printed once in the log; nothing is hard-coded in source.
	MockDirectoryPassword string
	AllowOpenRegister     bool
	// StorageRoots lists the directories under which tenant admins may create storage
	// locations (e.g. NAS mount points). Empty means <DataDir>/storages only.
	StorageRoots []string
}

var insecureSecrets = map[string]bool{
	"":                     true,
	"dev-secret-change-me": true,
	"changeme":             true,
	"secret":               true,
	"default":              true,
}

func Default() Config {
	return Config{
		Listen:        "127.0.0.1:8080",
		PublicURL:     "http://127.0.0.1:8080",
		InternalURL:   "",
		DataDir:       "./data",
		DatabaseURL:   "sqlite://./data/fasteda.db",
		JWTSecret:     "",
		AdminEmail:    "admin@fasteda.local",
		AdminPassword: "",
		Office: OfficeConfig{
			Provider:  "builtin", // 内置 WASM 编辑器；与 install.sh / 自解压包 / 决策记录一致
			JWTSecret: "",
			DSURL:     "http://127.0.0.1:8088",
		},
		QuotaDefaultBytes:   10 * 1024 * 1024 * 1024,
		BlobUploadTokenTTL:  3600,
		Features:            Features{Watermark: true, OpenAPI: true, YjsPreview: true},
		MockDirectoryEnable: false,
		AllowOpenRegister:   false,
	}
}

func (c Config) Validate() error {
	s := strings.TrimSpace(c.JWTSecret)
	if insecureSecrets[strings.ToLower(s)] || len(s) < 16 {
		return fmt.Errorf("FASTEDA_JWT_SECRET must be set to a non-default secret of at least 16 characters")
	}
	return nil
}

func (c Config) ReachableURL() string {
	if c.InternalURL != "" {
		return strings.TrimRight(c.InternalURL, "/")
	}
	return strings.TrimRight(c.PublicURL, "/")
}

func Load() Config {
	c := Default()
	if v := os.Getenv("FASTEDA_LISTEN"); v != "" {
		c.Listen = v
	}
	if v := os.Getenv("FASTEDA_PUBLIC_URL"); v != "" {
		c.PublicURL = v
	}
	if v := os.Getenv("FASTEDA_INTERNAL_URL"); v != "" {
		c.InternalURL = v
	}
	if v := os.Getenv("FASTEDA_DATA_DIR"); v != "" {
		c.DataDir = v
		if strings.HasPrefix(c.DatabaseURL, "sqlite://./data") {
			c.DatabaseURL = "sqlite://" + v + "/fasteda.db"
		}
	}
	if v := os.Getenv("FASTEDA_DATABASE_URL"); v != "" {
		c.DatabaseURL = v
	}
	if v := os.Getenv("FASTEDA_JWT_SECRET"); v != "" {
		c.JWTSecret = v
	}
	if v := os.Getenv("FASTEDA_ADMIN_EMAIL"); v != "" {
		c.AdminEmail = v
	}
	if v := os.Getenv("FASTEDA_ADMIN_PASSWORD"); v != "" {
		c.AdminPassword = v
	}
	if v := os.Getenv("FASTEDA_OFFICE_PROVIDER"); v != "" {
		c.Office.Provider = v
	}
	if v := os.Getenv("FASTEDA_OFFICE_JWT_SECRET"); v != "" {
		c.Office.JWTSecret = v
	}
	if v := os.Getenv("FASTEDA_OFFICE_DS_URL"); v != "" {
		c.Office.DSURL = v
	}
	if v := os.Getenv("FASTEDA_QUOTA_BYTES"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			c.QuotaDefaultBytes = n
		}
	}
	if v := os.Getenv("FASTEDA_MOCK_DIRECTORY"); v != "" {
		c.MockDirectoryEnable = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("FASTEDA_MOCK_DIRECTORY_PASSWORD"); v != "" {
		c.MockDirectoryPassword = v
	}
	if v := os.Getenv("FASTEDA_STORAGE_ROOTS"); v != "" {
		for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ':' || r == ';' }) {
			if p = strings.TrimSpace(p); p != "" {
				c.StorageRoots = append(c.StorageRoots, p)
			}
		}
	}
	if v := os.Getenv("FASTEDA_ALLOW_REGISTER"); v != "" {
		c.AllowOpenRegister = v == "1" || strings.EqualFold(v, "true")
	}
	return c
}
