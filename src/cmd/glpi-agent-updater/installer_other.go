//go:build !windows

package main

import "fmt"

func LaunchDetachedMSIUpgrade(msiPath, version, _ string, _ string, _ *Logger) error {
	return fmt.Errorf("MSI upgrade is only supported on Windows (msi=%s, version=%s)", msiPath, version)
}
