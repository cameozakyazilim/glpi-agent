package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Build-time variables overridden via -ldflags.
var (
	buildVersion = "1.23.0.1"
	defaultRepo  = "cameozakyazilim/glpi-agent"
)

const (
	defaultCheckIntervalSeconds = 300 // 5 minutes
	minCheckIntervalSeconds     = 60
)

// Config holds all runtime settings for the GLPI Agent Auto-Updater service.
type Config struct {
	Enabled           bool   `json:"enabled"`
	Repository        string `json:"repository"`
	IntervalSeconds   int    `json:"interval_seconds"`
	IncludePrerelease bool   `json:"include_prerelease"`
	GitHubToken       string `json:"github_token"`
	AssetPattern      string `json:"asset_pattern"`
	VerifySHA256      bool   `json:"verify_sha256"`
	LogFile           string `json:"log_file"`
	WorkDir           string `json:"work_dir"`
	InstallDir        string `json:"install_dir"`
	ProxyURL          string `json:"proxy_url"`
	MsiExtraArgs      string `json:"msi_extra_args"`
	Arch              string `json:"arch"`
}

// DefaultConfig returns sensible defaults for GLPI Agent Auto-Updater.
func DefaultConfig() Config {
	arch := "x64"
	if runtime.GOARCH == "386" {
		arch = "x86"
	}
	return Config{
		Enabled:           true,
		Repository:        defaultRepo,
		IntervalSeconds:   defaultCheckIntervalSeconds,
		IncludePrerelease: false,
		VerifySHA256:      true,
		Arch:              arch,
	}
}

// CheckInterval returns the validated polling interval (minimum 60s, default 5m).
func (c Config) CheckInterval() time.Duration {
	secs := c.IntervalSeconds
	if secs <= 0 {
		secs = defaultCheckIntervalSeconds
	}
	if secs < minCheckIntervalSeconds {
		secs = minCheckIntervalSeconds
	}
	return time.Duration(secs) * time.Second
}

// LoadConfig loads configuration from defaults, optional JSON config file, and Windows Registry.
func LoadConfig(configFile string) Config {
	cfg := DefaultConfig()

	// Detect default install directory relative to executable if running from <InstallDir>\perl\bin
	if exePath, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exePath)
		candidate := filepath.Clean(filepath.Join(exeDir, "..", ".."))
		if _, err := os.Stat(filepath.Join(candidate, "perl", "bin")); err == nil {
			cfg.InstallDir = candidate
		}
	}

	// Load platform-specific settings (Windows Registry)
	loadPlatformConfig(&cfg)

	// Load optional JSON config file (either explicit or <InstallDir>\etc\updater.json)
	if configFile == "" && cfg.InstallDir != "" {
		candidate := filepath.Join(cfg.InstallDir, "etc", "updater.json")
		if _, err := os.Stat(candidate); err == nil {
			configFile = candidate
		}
	}
	if configFile != "" {
		if data, err := os.ReadFile(configFile); err == nil {
			_ = json.Unmarshal(data, &cfg)
		}
	}

	// Fill derived paths if still empty
	if cfg.LogFile == "" {
		if cfg.InstallDir != "" {
			cfg.LogFile = filepath.Join(cfg.InstallDir, "logs", "glpi-agent-updater.log")
		} else {
			cfg.LogFile = filepath.Join(os.TempDir(), "glpi-agent-updater.log")
		}
	}
	if cfg.WorkDir == "" {
		if cfg.InstallDir != "" {
			cfg.WorkDir = filepath.Join(cfg.InstallDir, "var", "updater")
		} else {
			cfg.WorkDir = filepath.Join(os.TempDir(), "glpi-agent-updater")
		}
	}
	if cfg.Repository == "" {
		cfg.Repository = defaultRepo
	}
	if cfg.IntervalSeconds < minCheckIntervalSeconds {
		if cfg.IntervalSeconds <= 0 {
			cfg.IntervalSeconds = defaultCheckIntervalSeconds
		} else {
			cfg.IntervalSeconds = minCheckIntervalSeconds
		}
	}
	if cfg.Arch == "" {
		if runtime.GOARCH == "386" {
			cfg.Arch = "x86"
		} else {
			cfg.Arch = "x64"
		}
	}

	return cfg
}

var versionPMRegex = regexp.MustCompile(`our\s+\$VERSION\s*=\s*["']([^"']+)["']`)

// DetectInstalledVersion determines the currently installed GLPI Agent version.
// Order: Windows Registry Installer\Version -> Version.pm -> buildVersion.
func DetectInstalledVersion(cfg Config) string {
	if v := detectPlatformInstalledVersion(); v != "" {
		return strings.TrimSpace(v)
	}
	if cfg.InstallDir != "" {
		vp := filepath.Join(cfg.InstallDir, "perl", "agent", "GLPI", "Agent", "Version.pm")
		if data, err := os.ReadFile(vp); err == nil {
			if m := versionPMRegex.FindSubmatch(data); len(m) == 2 {
				return strings.TrimSpace(string(m[1]))
			}
		}
	}
	return strings.TrimSpace(buildVersion)
}
