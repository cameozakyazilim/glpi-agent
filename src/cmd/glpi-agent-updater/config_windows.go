//go:build windows

package main

import (
	"strconv"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	regAgentBase     = `SOFTWARE\GLPI-Agent`
	regAgentInstall  = `SOFTWARE\GLPI-Agent\Installer`
	regAgentUpdater  = `SOFTWARE\GLPI-Agent\Updater`
)

func loadPlatformConfig(cfg *Config) {
	// Read InstallDir from HKLM\SOFTWARE\GLPI-Agent\Installer
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, regAgentInstall, registry.QUERY_VALUE); err == nil {
		if dir, _, err := k.GetStringValue("InstallDir"); err == nil && strings.TrimSpace(dir) != "" {
			cfg.InstallDir = strings.TrimRight(strings.TrimSpace(dir), `\/`)
		}
		_ = k.Close()
	}

	// Read proxy from HKLM\SOFTWARE\GLPI-Agent
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, regAgentBase, registry.QUERY_VALUE); err == nil {
		if proxy, _, err := k.GetStringValue("proxy"); err == nil && strings.TrimSpace(proxy) != "" {
			cfg.ProxyURL = strings.TrimSpace(proxy)
		}
		_ = k.Close()
	}

	// Read updater settings from HKLM\SOFTWARE\GLPI-Agent\Updater
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, regAgentUpdater, registry.QUERY_VALUE); err == nil {
		defer k.Close()

		if v, ok := readRegStringOrInt(k, "Enabled"); ok {
			cfg.Enabled = parseBoolSetting(v, cfg.Enabled)
		}
		if v, _, err := k.GetStringValue("Repository"); err == nil && strings.TrimSpace(v) != "" {
			cfg.Repository = strings.TrimSpace(v)
		}
		if v, ok := readRegStringOrInt(k, "Interval"); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				cfg.IntervalSeconds = n
			}
		}
		if v, ok := readRegStringOrInt(k, "IncludePrerelease"); ok {
			cfg.IncludePrerelease = parseBoolSetting(v, cfg.IncludePrerelease)
		}
		if v, _, err := k.GetStringValue("GitHubToken"); err == nil && strings.TrimSpace(v) != "" {
			cfg.GitHubToken = strings.TrimSpace(v)
		}
		if v, _, err := k.GetStringValue("AssetPattern"); err == nil && strings.TrimSpace(v) != "" {
			cfg.AssetPattern = strings.TrimSpace(v)
		}
		if v, ok := readRegStringOrInt(k, "VerifySHA256"); ok {
			cfg.VerifySHA256 = parseBoolSetting(v, cfg.VerifySHA256)
		}
		if v, _, err := k.GetStringValue("LogFile"); err == nil && strings.TrimSpace(v) != "" {
			cfg.LogFile = strings.TrimSpace(v)
		}
		if v, _, err := k.GetStringValue("MsiExtraArgs"); err == nil && strings.TrimSpace(v) != "" {
			cfg.MsiExtraArgs = strings.TrimSpace(v)
		}
	}
}

func detectPlatformInstalledVersion() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, regAgentInstall, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue("Version")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func readRegStringOrInt(k registry.Key, name string) (string, bool) {
	if s, _, err := k.GetStringValue(name); err == nil && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s), true
	}
	if n, _, err := k.GetIntegerValue(name); err == nil {
		return strconv.FormatUint(n, 10), true
	}
	return "", false
}

func parseBoolSetting(val string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
