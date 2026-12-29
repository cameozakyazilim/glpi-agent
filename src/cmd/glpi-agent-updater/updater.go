package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxFailuresPerTag = 3
	failureCooldown   = time.Hour
	startupDelay      = 15 * time.Second
)

// UpgradeFunc installs the downloaded MSI. Defaults to LaunchDetachedMSIUpgrade.
type UpgradeFunc func(msiPath, version, workDir, extraArgs string, logger *Logger) error

// CheckResult describes the outcome of a single update check.
type CheckResult struct {
	CurrentVersion string
	LatestTag      string
	UpdateFound    bool
	Installed      bool
	NotModified    bool
	SkippedReason  string
	AssetName      string
}

// Updater periodically checks GitHub releases and applies MSI upgrades.
type Updater struct {
	cfg     Config
	client  *GitHubClient
	logger  *Logger
	upgrade UpgradeFunc

	// Failure backoff tracking so a broken release doesn't retry endlessly every 5 minutes
	failedTag      string
	failureCount   int
	lastFailureAt  time.Time
	lastCheckedTag string
}

// NewUpdater constructs an Updater using the given Config and Logger.
func NewUpdater(cfg Config, logger *Logger) *Updater {
	ua := fmt.Sprintf("GLPI-Agent-Updater/%s", buildVersion)
	return &Updater{
		cfg:     cfg,
		client:  NewGitHubClient(cfg.GitHubToken, cfg.ProxyURL, ua),
		logger:  logger,
		upgrade: LaunchDetachedMSIUpgrade,
	}
}

// RunLoop runs the periodic update checker until ctx is canceled.
func (u *Updater) RunLoop(ctx context.Context) {
	interval := u.cfg.CheckInterval()
	u.logger.Info(
		"GLPI Agent Auto-Updater started (repo=%s, interval=%s, arch=%s, prerelease=%v, current=%s)",
		u.cfg.Repository, interval, u.cfg.Arch, u.cfg.IncludePrerelease, DetectInstalledVersion(u.cfg),
	)

	// Wait briefly on startup so Windows networking is ready
	select {
	case <-ctx.Done():
		u.logger.Info("GLPI Agent Auto-Updater stopping before initial check")
		return
	case <-time.After(startupDelay):
	}

	u.runSingleCheck(ctx)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			u.logger.Info("GLPI Agent Auto-Updater stopped")
			return
		case <-ticker.C:
			u.runSingleCheck(ctx)
		}
	}
}

func (u *Updater) runSingleCheck(ctx context.Context) {
	// Reload dynamic config from registry/file on each tick so admins can toggle Enabled/Interval without restarting
	refreshed := LoadConfig("")
	if !refreshed.Enabled {
		u.logger.Info("Auto-updater is disabled in configuration; skipping check")
		return
	}

	res, err := u.CheckAndUpdate(ctx, false)
	if err != nil {
		u.logger.Error("Update check failed: %v", err)
		return
	}
	if res.NotModified {
		u.logger.Info("No new release on %s (HTTP 304 Not Modified, current=%s)", u.cfg.Repository, res.CurrentVersion)
	} else if !res.UpdateFound {
		u.logger.Info("GLPI Agent is up to date (current=%s, latest=%s)", res.CurrentVersion, res.LatestTag)
	} else if res.SkippedReason != "" {
		u.logger.Warn("Update to %s skipped: %s", res.LatestTag, res.SkippedReason)
	} else if res.Installed {
		u.logger.Info("Triggered MSI upgrade from %s to %s using %s", res.CurrentVersion, res.LatestTag, res.AssetName)
	}
}

// CheckAndUpdate performs one check against GitHub Releases and optionally downloads & installs an update.
func (u *Updater) CheckAndUpdate(ctx context.Context, dryRun bool) (CheckResult, error) {
	currentVer := DetectInstalledVersion(u.cfg)
	res := CheckResult{
		CurrentVersion: currentVer,
	}

	if !u.cfg.Enabled {
		res.SkippedReason = "updater disabled"
		return res, nil
	}

	release, err := u.client.GetLatestRelease(ctx, u.cfg.Repository, u.cfg.IncludePrerelease)
	if err != nil {
		if errors.Is(err, ErrNotModified) {
			res.NotModified = true
			res.LatestTag = u.lastCheckedTag
			return res, nil
		}
		return res, err
	}

	res.LatestTag = release.TagName
	u.lastCheckedTag = release.TagName

	newer, err := IsNewer(release.TagName, currentVer)
	if err != nil {
		return res, fmt.Errorf("compare version (remote=%q, current=%q): %w", release.TagName, currentVer, err)
	}
	if !newer {
		return res, nil
	}

	res.UpdateFound = true

	// Check failure cooldown for this specific tag
	if u.failedTag == release.TagName && u.failureCount >= maxFailuresPerTag {
		if time.Since(u.lastFailureAt) < failureCooldown {
			res.SkippedReason = fmt.Sprintf("tag %s failed %d times; cooling down until %s",
				release.TagName, u.failureCount, u.lastFailureAt.Add(failureCooldown).Format(time.RFC3339))
			return res, nil
		}
		// Cooldown expired, reset failure count
		u.failureCount = 0
	}

	msiAsset, err := SelectMSIAsset(release, u.cfg.Arch, u.cfg.AssetPattern)
	if err != nil {
		u.recordFailure(release.TagName)
		return res, err
	}
	res.AssetName = msiAsset.Name

	if dryRun {
		res.SkippedReason = "dry-run mode"
		u.logger.Info("Dry-run: update available %s -> %s (asset: %s, size: %d bytes)",
			currentVer, release.TagName, msiAsset.Name, msiAsset.Size)
		return res, nil
	}

	// Clean up older staging files before downloading
	cleanupOldStagingFiles(u.cfg.WorkDir, 3)

	msiDest := filepath.Join(u.cfg.WorkDir, msiAsset.Name)
	u.logger.Info("Downloading update %s -> %s (%s, %d bytes)...",
		currentVer, release.TagName, msiAsset.Name, msiAsset.Size)

	if err := u.client.DownloadAsset(ctx, msiAsset, msiDest); err != nil {
		u.recordFailure(release.TagName)
		return res, err
	}

	// Verify SHA-256 checksum if enabled and a checksum asset is published on the release
	if u.cfg.VerifySHA256 {
		if shaAsset := SelectSHA256Asset(release, msiAsset.Name); shaAsset != nil {
			shaDest := filepath.Join(u.cfg.WorkDir, shaAsset.Name)
			u.logger.Info("Downloading checksum file %s...", shaAsset.Name)
			if err := u.client.DownloadAsset(ctx, shaAsset, shaDest); err != nil {
				_ = os.Remove(msiDest)
				u.recordFailure(release.TagName)
				return res, fmt.Errorf("download checksum file: %w", err)
			}
			defer os.Remove(shaDest)

			if err := VerifyFileSHA256(msiDest, shaDest, msiAsset.Name); err != nil {
				_ = os.Remove(msiDest)
				u.recordFailure(release.TagName)
				return res, err
			}
			u.logger.Info("SHA-256 checksum verified successfully for %s", msiAsset.Name)
		} else {
			u.logger.Warn("No .sha256 asset found in release %s; skipping checksum verification", release.TagName)
		}
	}

	if err := u.upgrade(msiDest, release.TagName, u.cfg.WorkDir, u.cfg.MsiExtraArgs, u.logger); err != nil {
		u.recordFailure(release.TagName)
		return res, err
	}

	// Reset failure tracking on successful trigger
	u.failedTag = ""
	u.failureCount = 0
	res.Installed = true
	return res, nil
}

func (u *Updater) recordFailure(tag string) {
	if u.failedTag != tag {
		u.failedTag = tag
		u.failureCount = 1
	} else {
		u.failureCount++
	}
	u.lastFailureAt = time.Now()
}

func cleanupOldStagingFiles(workDir string, keepLogs int) {
	entries, err := os.ReadDir(workDir)
	if err != nil {
		return
	}
	var logFiles []os.DirEntry
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		nameLower := strings.ToLower(e.Name())
		if strings.HasSuffix(nameLower, ".part") || strings.HasSuffix(nameLower, ".sha256") {
			_ = os.Remove(filepath.Join(workDir, e.Name()))
			continue
		}
		if strings.HasPrefix(nameLower, "msi-upgrade-") && strings.HasSuffix(nameLower, ".log") {
			logFiles = append(logFiles, e)
		}
	}
	if len(logFiles) <= keepLogs {
		return
	}
	sort.Slice(logFiles, func(i, j int) bool {
		infoI, _ := logFiles[i].Info()
		infoJ, _ := logFiles[j].Info()
		if infoI == nil || infoJ == nil {
			return logFiles[i].Name() < logFiles[j].Name()
		}
		return infoI.ModTime().Before(infoJ.ModTime())
	})
	for i := 0; i < len(logFiles)-keepLogs; i++ {
		_ = os.Remove(filepath.Join(workDir, logFiles[i].Name()))
	}
}
