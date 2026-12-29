//go:build !windows

package main

import "fmt"

const serviceName = "glpi-agent-updater"

func isRunningAsService() (bool, error) {
	return false, nil
}

func runAsWindowsService(_ Config, _ *Logger) error {
	return fmt.Errorf("Windows service mode is only supported on Windows")
}

func installWindowsService() error {
	return fmt.Errorf("Windows service installation is only supported on Windows")
}

func uninstallWindowsService() error {
	return fmt.Errorf("Windows service removal is only supported on Windows")
}

func startWindowsService() error {
	return fmt.Errorf("Windows service control is only supported on Windows")
}

func stopWindowsService() error {
	return fmt.Errorf("Windows service control is only supported on Windows")
}

func queryWindowsServiceStatus() string {
	return "unsupported OS"
}
