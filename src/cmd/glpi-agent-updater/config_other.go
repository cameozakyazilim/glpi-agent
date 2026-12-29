//go:build !windows

package main

func loadPlatformConfig(_ *Config) {}

func detectPlatformInstalledVersion() string {
	return ""
}
