//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// LaunchDetachedMSIUpgrade starts msiexec.exe in a detached process so that Windows Installer
// can stop and upgrade both glpi-agent and glpi-agent-updater services without deadlocking,
// and then automatically restart both services.
func LaunchDetachedMSIUpgrade(msiPath, version, workDir, extraArgs string, logger *Logger) error {
	absMSI, err := filepath.Abs(msiPath)
	if err != nil {
		return fmt.Errorf("resolve msi path: %w", err)
	}
	if _, err := os.Stat(absMSI); err != nil {
		return fmt.Errorf("msi file not accessible: %w", err)
	}

	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return fmt.Errorf("create work dir: %w", err)
	}

	safeVer := sanitizeFileToken(version)
	msiLogPath := filepath.Join(workDir, fmt.Sprintf("msi-upgrade-%s-%d.log", safeVer, time.Now().Unix()))

	// Build msiexec command line safely
	msiexecPath := filepath.Join(os.Getenv("SystemRoot"), "System32", "msiexec.exe")
	if _, err := os.Stat(msiexecPath); err != nil {
		msiexecPath = "msiexec.exe"
	}

	// Build command line: msiexec.exe /i "<msi>" /qn /norestart /L*v "<log>" [extraArgs]
	// We launch via a small detached cmd.exe wrapper that waits 2 seconds so the updater
	// finishes logging cleanly before MSI stops services, and removes the MSI after install.
	cmdExe := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	if _, err := os.Stat(cmdExe); err != nil {
		cmdExe = "cmd.exe"
	}

	var extra string
	if strings.TrimSpace(extraArgs) != "" {
		extra = " " + strings.TrimSpace(extraArgs)
	}

	// Use ping -n 3 127.0.0.1 >nul as a universal 2-second delay (works in SYSTEM session without timeout.exe issues)
	scriptLine := fmt.Sprintf(
		`ping -n 3 127.0.0.1 >nul & "%s" /i "%s" /qn /norestart /L*v "%s"%s & del /F /Q "%s"`,
		msiexecPath, absMSI, msiLogPath, extra, absMSI,
	)

	cmd := exec.Command(cmdExe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP |
			windows.DETACHED_PROCESS |
			windows.CREATE_NO_WINDOW,
		CmdLine: fmt.Sprintf(`"%s" /S /C "%s"`, cmdExe, scriptLine),
	}

	if logger != nil {
		logger.Info("Launching detached MSI upgrade for version %s (log: %s)", version, msiLogPath)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start detached msiexec: %w", err)
	}

	// Release handle so the child process runs completely independently
	_ = cmd.Process.Release()
	return nil
}

func sanitizeFileToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := b.String()
	if res == "" {
		return "unknown"
	}
	return res
}
