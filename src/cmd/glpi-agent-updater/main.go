package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	var (
		flagInstall    = flag.Bool("install", false, "Install the glpi-agent-updater Windows service")
		flagUninstall  = flag.Bool("uninstall", false, "Uninstall the glpi-agent-updater Windows service")
		flagStart      = flag.Bool("start", false, "Start the glpi-agent-updater Windows service")
		flagStop       = flag.Bool("stop", false, "Stop the glpi-agent-updater Windows service")
		flagStatus     = flag.Bool("status", false, "Show current agent version, updater configuration, and service status")
		flagRun        = flag.Bool("run", false, "Run the updater loop in foreground (interactive mode)")
		flagCheckOnce  = flag.Bool("check-once", false, "Perform a single update check and exit")
		flagDryRun     = flag.Bool("dry-run", false, "With --check-once, check for updates without installing")
		flagVersion    = flag.Bool("version", false, "Print updater version and exit")
		flagConfigFile = flag.String("config", "", "Optional path to updater JSON config file")
		flagRepo       = flag.String("repo", "", "Override GitHub repository (owner/repo)")
		flagInterval   = flag.Int("interval", 0, "Override check interval in seconds (default 300)")
		flagPrerelease = flag.Bool("prerelease", false, "Include GitHub prereleases")
		flagToken      = flag.String("token", "", "Override GitHub API token")
	)

	flag.Parse()

	if *flagVersion {
		fmt.Printf("glpi-agent-updater %s (default repo: %s)\n", buildVersion, defaultRepo)
		return
	}

	// Detect if invoked by Windows Service Control Manager
	inService, err := isRunningAsService()
	if err == nil && inService {
		cfg := LoadConfig(*flagConfigFile)
		logger := NewLogger(cfg.LogFile, false)
		defer logger.Close()
		if err := runAsWindowsService(cfg, logger); err != nil {
			logger.Error("Windows service exited with error: %v", err)
			os.Exit(1)
		}
		return
	}

	// Handle Windows service management commands
	switch {
	case *flagInstall:
		if err := installWindowsService(); err != nil {
			fmt.Fprintf(os.Stderr, "Error installing service: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Service %q installed successfully.\n", serviceName)
		return
	case *flagUninstall:
		if err := uninstallWindowsService(); err != nil {
			fmt.Fprintf(os.Stderr, "Error uninstalling service: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Service %q uninstalled successfully.\n", serviceName)
		return
	case *flagStart:
		if err := startWindowsService(); err != nil {
			fmt.Fprintf(os.Stderr, "Error starting service: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Service %q started.\n", serviceName)
		return
	case *flagStop:
		if err := stopWindowsService(); err != nil {
			fmt.Fprintf(os.Stderr, "Error stopping service: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Service %q stopped.\n", serviceName)
		return
	}

	cfg := LoadConfig(*flagConfigFile)
	if *flagRepo != "" {
		cfg.Repository = *flagRepo
	}
	if *flagInterval > 0 {
		cfg.IntervalSeconds = *flagInterval
	}
	if *flagPrerelease {
		cfg.IncludePrerelease = true
	}
	if *flagToken != "" {
		cfg.GitHubToken = *flagToken
	}

	if *flagStatus {
		fmt.Printf("Updater Version : %s\n", buildVersion)
		fmt.Printf("Agent Version   : %s\n", DetectInstalledVersion(cfg))
		fmt.Printf("Service Status  : %s\n", queryWindowsServiceStatus())
		fmt.Printf("Enabled         : %v\n", cfg.Enabled)
		fmt.Printf("Repository      : %s\n", cfg.Repository)
		fmt.Printf("Check Interval  : %s\n", cfg.CheckInterval())
		fmt.Printf("Prerelease      : %v\n", cfg.IncludePrerelease)
		fmt.Printf("Architecture    : %s\n", cfg.Arch)
		fmt.Printf("Install Dir     : %s\n", cfg.InstallDir)
		fmt.Printf("Log File        : %s\n", cfg.LogFile)
		return
	}

	logger := NewLogger(cfg.LogFile, true)
	defer logger.Close()

	updater := NewUpdater(cfg, logger)

	if *flagCheckOnce {
		res, err := updater.CheckAndUpdate(context.Background(), *flagDryRun)
		if err != nil {
			logger.Error("Check failed: %v", err)
			os.Exit(1)
		}
		fmt.Printf("Current: %s | Latest: %s | UpdateFound: %v | Installed: %v | Skipped: %s\n",
			res.CurrentVersion, res.LatestTag, res.UpdateFound, res.Installed, res.SkippedReason)
		return
	}

	if *flagRun {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		updater.RunLoop(ctx)
		return
	}

	flag.Usage()
}
