// Package config loads CITtok settings from a TOML file and environment variables.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	// WarnFreeDiskMB: the admin pages warn when free disk space falls below this.
	WarnFreeDiskMB int64 `toml:"warn_free_disk_mb"`
	// BackupDir is where `cittok backup` and the admin "Back up now" button
	// write backup files. Empty means a "backups" folder inside DataDir.
	BackupDir string `toml:"backup_dir"`
	// BackupKeep is how many backup files to keep; older ones are deleted.
	BackupKeep int `toml:"backup_keep"`
	// SecureCookies sets the Secure flag on cookies; enable when served over HTTPS.
	SecureCookies bool `toml:"secure_cookies"`
	// FFmpeg and FFprobe are the tool paths; plain names are looked up in PATH.
	// If ffmpeg cannot be found, uploads are stored as-is without conversion.
	FFmpeg  string `toml:"ffmpeg"`
	FFprobe string `toml:"ffprobe"`
	// RequireApproval holds every new video for the admin to approve. When
	// false (the default), videos are published as soon as they are processed.
	RequireApproval bool `toml:"require_approval"`
	// ReportThreshold hides an approved video once this many people report it.
	ReportThreshold int `toml:"report_threshold"`
	// UploadsPerHour limits uploads from one device.
	UploadsPerHour int `toml:"uploads_per_hour"`
	// BlockedWords are added to the built-in word filter for titles,
	// captions and nicknames.
	BlockedWords []string `toml:"blocked_words"`
	// ScreenCommand, when set, is a program run on every new video to decide
	// whether it needs a person to check it first (for example an
	// image-safety model). See docs/SCREENING.md. Off by default.
	ScreenCommand []string `toml:"screen_command"`
	// ScreenFrames is how many still frames the screening program gets.
	ScreenFrames int `toml:"screen_frames"`
	// ScreenTimeout is how long screening one video may take.
	ScreenTimeout Duration `toml:"screen_timeout"`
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
		Listen:          ":8080",
		DataDir:         "/var/lib/cittok",
		SiteName:        "CITtok",
		SessionTTL:      Duration{12 * time.Hour},
		MinFreeDiskMB:   1024,
		WarnFreeDiskMB:  10240,
		BackupKeep:      7,
		FFmpeg:          "ffmpeg",
		FFprobe:         "ffprobe",
		ReportThreshold: 3,
		UploadsPerHour:  5,
		ScreenFrames:    6,
		ScreenTimeout:   Duration{2 * time.Minute},
	}
}

// Load reads the TOML file at path (a missing file is fine), then applies
// environment overrides: CITTOK_LISTEN, CITTOK_DATA_DIR, CITTOK_SITE_NAME,
// CITTOK_FFMPEG, CITTOK_FFPROBE, CITTOK_BACKUP_DIR, CITTOK_SECURE_COOKIES
// (true/false) and CITTOK_SCREEN_COMMAND (words separated by spaces).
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
	if v := os.Getenv("CITTOK_FFMPEG"); v != "" {
		c.FFmpeg = v
	}
	if v := os.Getenv("CITTOK_BACKUP_DIR"); v != "" {
		c.BackupDir = v
	}
	if v := os.Getenv("CITTOK_FFPROBE"); v != "" {
		c.FFprobe = v
	}
	if v := os.Getenv("CITTOK_SECURE_COOKIES"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return c, fmt.Errorf("CITTOK_SECURE_COOKIES: %w", err)
		}
		c.SecureCookies = b
	}
	if v := os.Getenv("CITTOK_SCREEN_COMMAND"); v != "" {
		c.ScreenCommand = strings.Fields(v)
	}
	d := Defaults()
	if c.SessionTTL.Duration <= 0 {
		c.SessionTTL = d.SessionTTL
	}
	if c.ReportThreshold <= 0 {
		c.ReportThreshold = d.ReportThreshold
	}
	if c.UploadsPerHour <= 0 {
		c.UploadsPerHour = d.UploadsPerHour
	}
	if c.WarnFreeDiskMB < c.MinFreeDiskMB {
		c.WarnFreeDiskMB = c.MinFreeDiskMB
	}
	if c.ScreenFrames <= 0 {
		c.ScreenFrames = d.ScreenFrames
	}
	if c.ScreenFrames > 30 {
		c.ScreenFrames = 30
	}
	if c.ScreenTimeout.Duration <= 0 {
		c.ScreenTimeout = d.ScreenTimeout
	}
	if c.BackupKeep < 0 {
		c.BackupKeep = 0
	}
	return c, nil
}

// DBPath is the SQLite database file inside DataDir.
func (c Config) DBPath() string { return filepath.Join(c.DataDir, "cittok.db") }

// BackupPath is where backups are written.
func (c Config) BackupPath() string {
	if c.BackupDir != "" {
		return c.BackupDir
	}
	return filepath.Join(c.DataDir, "backups")
}

// EnsureDirs creates the data directory layout.
func (c Config) EnsureDirs() error {
	for _, d := range []string{"", "uploads", "media", "thumbs", "subs"} {
		if err := os.MkdirAll(filepath.Join(c.DataDir, d), 0o750); err != nil {
			return err
		}
	}
	return nil
}
