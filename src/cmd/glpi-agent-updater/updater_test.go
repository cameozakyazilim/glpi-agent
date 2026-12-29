package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestIsNewer(t *testing.T) {
	tests := []struct {
		remote  string
		current string
		want    bool
	}{
		{"v1.23.1", "1.23.0", true},
		{"v1.23.0.1", "1.23.0", true},
		{"1.23.0.2", "1.23.0.1", true},
		{"1.23.0.1", "v1.23.0.1", false},
		{"1.23.0", "1.23.0.1", false},
		{"1.23.1", "1.23", true},
		{"1.23", "1.23-dev", true},
		{"v1.23.0", "1.23-dev", true},
		{"1.23-beta2", "1.23-beta1", true},
		{"1.24.0", "1.23.9", true},
		{"2.0.0", "1.99.99", true},
		{"1.23.0", "1.23.0", false},
		{"v1.23.0", "1.23", false},
		{"1.22.5", "1.23.0", false},
		{"1.23-dev", "1.23", false},
		{"1.23.0-git1234abcd", "1.23.0", false},
	}

	for _, tc := range tests {
		got, err := IsNewer(tc.remote, tc.current)
		if err != nil {
			t.Fatalf("IsNewer(%q, %q) unexpected error: %v", tc.remote, tc.current, err)
		}
		if got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.remote, tc.current, got, tc.want)
		}
	}
}

func TestSelectMSIAsset(t *testing.T) {
	rel := &GitHubRelease{
		TagName: "v1.23.1",
		Assets: []GitHubAsset{
			{Name: "GLPI-Agent-1.23.1-x64.zip"},
			{Name: "GLPI-Agent-1.23.1-x86.msi"},
			{Name: "GLPI-Agent-1.23.1-x64.msi"},
			{Name: "glpi-agent-1.23.1.sha256"},
		},
	}

	a, err := SelectMSIAsset(rel, "x64", "")
	if err != nil {
		t.Fatalf("SelectMSIAsset x64 error: %v", err)
	}
	if a.Name != "GLPI-Agent-1.23.1-x64.msi" {
		t.Errorf("got %q, want GLPI-Agent-1.23.1-x64.msi", a.Name)
	}

	a86, err := SelectMSIAsset(rel, "x86", "")
	if err != nil {
		t.Fatalf("SelectMSIAsset x86 error: %v", err)
	}
	if a86.Name != "GLPI-Agent-1.23.1-x86.msi" {
		t.Errorf("got %q, want GLPI-Agent-1.23.1-x86.msi", a86.Name)
	}

	sha := SelectSHA256Asset(rel, a.Name)
	if sha == nil || sha.Name != "glpi-agent-1.23.1.sha256" {
		t.Fatalf("expected glpi-agent-1.23.1.sha256, got %+v", sha)
	}
}

func TestCheckAndUpdateWithMockGitHub(t *testing.T) {
	tmpDir := t.TempDir()
	msiPayload := []byte("fake-msi-installer-binary-content-1.23.1")
	sum := sha256.Sum256(msiPayload)
	sumHex := hex.EncodeToString(sum[:])

	var server *httptest.Server
	etag := `"release-etag-v1.23.1"`
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/cameozakyazilim/glpi-agent/releases/latest":
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Type", "application/json")
			rel := GitHubRelease{
				TagName: "v1.23.1",
				Name:    "GLPI Agent v1.23.1",
				Assets: []GitHubAsset{
					{
						Name:               "GLPI-Agent-1.23.1-x64.msi",
						Size:               int64(len(msiPayload)),
						BrowserDownloadURL: server.URL + "/download/GLPI-Agent-1.23.1-x64.msi",
					},
					{
						Name:               "glpi-agent-1.23.1.sha256",
						BrowserDownloadURL: server.URL + "/download/glpi-agent-1.23.1.sha256",
					},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case "/download/GLPI-Agent-1.23.1-x64.msi":
			_, _ = w.Write(msiPayload)
		case "/download/glpi-agent-1.23.1.sha256":
			_, _ = w.Write([]byte(sumHex + "  GLPI-Agent-1.23.1-x64.msi\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// Create a fake InstallDir with Version.pm = 1.23.0
	verDir := filepath.Join(tmpDir, "install", "perl", "agent", "GLPI", "Agent")
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(verDir, "Version.pm"), []byte("our $VERSION = \"1.23.0\";\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.Repository = "cameozakyazilim/glpi-agent"
	cfg.InstallDir = filepath.Join(tmpDir, "install")
	cfg.WorkDir = filepath.Join(tmpDir, "work")
	cfg.LogFile = filepath.Join(tmpDir, "updater.log")
	cfg.Arch = "x64"

	logger := NewLogger(cfg.LogFile, false)
	defer logger.Close()

	var installedPath, installedVersion string
	u := NewUpdater(cfg, logger)
	u.client.APIBaseURL = server.URL
	u.upgrade = func(msiPath, version, _, _ string, _ *Logger) error {
		installedPath = msiPath
		installedVersion = version
		return nil
	}

	// First check should detect 1.23.1, download, verify SHA-256, and trigger install
	res, err := u.CheckAndUpdate(context.Background(), false)
	if err != nil {
		t.Fatalf("CheckAndUpdate failed: %v", err)
	}
	if !res.UpdateFound || !res.Installed {
		t.Fatalf("expected update found & installed, got %+v", res)
	}
	if installedVersion != "v1.23.1" || filepath.Base(installedPath) != "GLPI-Agent-1.23.1-x64.msi" {
		t.Fatalf("unexpected install call: version=%q path=%q", installedVersion, installedPath)
	}

	// Second check with same ETag should return NotModified (0 GitHub rate limit cost)
	res2, err := u.CheckAndUpdate(context.Background(), false)
	if err != nil {
		t.Fatalf("second CheckAndUpdate failed: %v", err)
	}
	if !res2.NotModified {
		t.Fatalf("expected NotModified=true on cached ETag, got %+v", res2)
	}
}
