// Package config loads CITtok settings from a TOML file and environment variables.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"
)

// Config holds every runtime setting. Zero values are replaced by Defaults.
type Config struct {
	// Listen is the address the HTTP server binds to, e.g. ":8080".
	Listen string `toml:"listen"`
	// DataDir holds the database, uploads, media and thumbnails.
	DataDir string `toml:"data_dir"`
	// SiteName is shown in page titles and the header.
	SiteName string `toml:"site_name"`
	// SessionTTL is how long an admin stays signed in.
	SessionTTL Duration `toml:"session_ttl"`
	// MinFreeDiskMB: uploads are refused when free disk space falls below this.
	MinFreeDiskMB int64 `toml:"min_free_disk_mb"`
	// SecureCookies sets the Secure flag on cookies; enable when served over HTTPS.
	SecureCookies bool `toml:"secure_cookies"`
}

// Duration wraps time.Duration so it can be written as "12h" in TOML.
type Duration struct{ time.Duration }

// UnmarshalText parses a Go duration string.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// Defaults returns the configuration used when nothing is set.
func Defaults() Config {
	return Config{
		Listen:        ":8080",
		DataDir:       "/var/lib/cittok",
		SiteName:      "CITtok",
		SessionTTL:    Duration{12 * time.Hour},
		MinFreeDiskMB: 1024,
	}
}

// Load reads the TOML file at path (a missing file is fine), then applies
// environment overrides: CITTOK_LISTEN, CITTOK_DATA_DIR, CITTOK_SITE_NAME.
func Load(path string) (Config, error) {
	c := Defaults()
	if path != "" {
		_, err := toml.DecodeFile(path, &c)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return c, fmt.Errorf("read config %s: %w", path, err)
		}
	}
	if v := os.Getenv("CITTOK_LISTEN"); v != "" {
		c.Listen = v
	}
	if v := os.Getenv("CITTOK_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := os.Getenv("CITTOK_SITE_NAME"); v != "" {
		c.SiteName = v
	}
	if c.SessionTTL.Duration <= 0 {
		c.SessionTTL = Defaults().SessionTTL
	}
	return c, nil
}

// DBPath is the SQLite database file inside DataDir.
func (c Config) DBPath() string { return filepath.Join(c.DataDir, "cittok.db") }

// EnsureDirs creates the data directory layout.
func (c Config) EnsureDirs() error {
	for _, d := range []string{"", "uploads", "media", "thumbs"} {
		if err := os.MkdirAll(filepath.Join(c.DataDir, d), 0o750); err != nil {
			return err
		}
	}
	return nil
}
