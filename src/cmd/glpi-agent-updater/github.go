package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ErrNotModified is returned when GitHub responds with 304 Not Modified for a cached ETag.
var ErrNotModified = errors.New("release not modified")

// GitHubRelease models the subset of fields returned by the GitHub Releases API.
type GitHubRelease struct {
	TagName    string        `json:"tag_name"`
	Name       string        `json:"name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	HTMLURL    string        `json:"html_url"`
	Assets     []GitHubAsset `json:"assets"`
}

// GitHubAsset models a downloadable file attached to a GitHub Release.
type GitHubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
	APIURL             string `json:"url"`
	ContentType        string `json:"content_type"`
}

// GitHubClient queries GitHub Releases API and downloads release assets.
type GitHubClient struct {
	APIBaseURL string
	Token      string
	UserAgent  string
	HTTPClient *http.Client
	lastETag   string
}

// NewGitHubClient creates a GitHubClient with optional token and proxy URL.
func NewGitHubClient(token, proxyURL, userAgent string) *GitHubClient {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxyURL != "" {
		if parsed, err := url.Parse(proxyURL); err == nil {
			transport.Proxy = http.ProxyURL(parsed)
		}
	}
	return &GitHubClient{
		APIBaseURL: "https://api.github.com",
		Token:      strings.TrimSpace(token),
		UserAgent:  userAgent,
		HTTPClient: &http.Client{
			Transport: transport,
			Timeout:   60 * time.Second,
		},
	}
}

func (c *GitHubClient) addHeaders(req *http.Request, accept string) {
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	} else {
		req.Header.Set("User-Agent", "GLPI-Agent-Updater")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
}

// GetLatestRelease fetches the latest published release from GitHub.
// Uses ETag conditional requests so 304 Not Modified responses do not consume rate limit.
func (c *GitHubClient) GetLatestRelease(ctx context.Context, repo string, includePrerelease bool) (*GitHubRelease, error) {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" || !strings.Contains(repo, "/") {
		return nil, fmt.Errorf("invalid repository %q (expected owner/repo)", repo)
	}

	var endpoint string
	if includePrerelease {
		endpoint = fmt.Sprintf("%s/repos/%s/releases?per_page=10", strings.TrimRight(c.APIBaseURL, "/"), repo)
	} else {
		endpoint = fmt.Sprintf("%s/repos/%s/releases/latest", strings.TrimRight(c.APIBaseURL, "/"), repo)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	c.addHeaders(req, "application/vnd.github+json")
	if c.lastETag != "" {
		req.Header.Set("If-None-Match", c.lastETag)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github api request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return nil, ErrNotModified
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("github api returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if etag := resp.Header.Get("ETag"); etag != "" {
		c.lastETag = etag
	}

	if !includePrerelease {
		var rel GitHubRelease
		if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
			return nil, fmt.Errorf("decode latest release: %w", err)
		}
		if rel.Draft {
			return nil, fmt.Errorf("latest release %q is a draft", rel.TagName)
		}
		return &rel, nil
	}

	var releases []GitHubRelease
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, fmt.Errorf("decode releases list: %w", err)
	}
	for i := range releases {
		if !releases[i].Draft {
			return &releases[i], nil
		}
	}
	return nil, fmt.Errorf("no published releases found in %s", repo)
}

// SelectMSIAsset picks the best Windows MSI installer asset for the given architecture ("x64" or "x86").
func SelectMSIAsset(release *GitHubRelease, arch, customPattern string) (*GitHubAsset, error) {
	if release == nil {
		return nil, fmt.Errorf("nil release")
	}
	if arch == "" {
		if runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64" {
			arch = "x64"
		} else {
			arch = "x86"
		}
	}
	archLower := strings.ToLower(arch)
	patternLower := strings.ToLower(strings.TrimSpace(customPattern))

	var fallback *GitHubAsset
	for i := range release.Assets {
		a := &release.Assets[i]
		nameLower := strings.ToLower(a.Name)
		if !strings.HasSuffix(nameLower, ".msi") {
			continue
		}
		if patternLower != "" {
			if matched, _ := filepath.Match(patternLower, nameLower); matched {
				return a, nil
			}
			continue
		}
		if strings.Contains(nameLower, archLower) {
			return a, nil
		}
		if fallback == nil && !strings.Contains(nameLower, "x86") && !strings.Contains(nameLower, "x64") {
			fallback = a
		}
	}
	if fallback != nil {
		return fallback, nil
	}
	return nil, fmt.Errorf("no matching .msi asset found for arch %q in release %q", arch, release.TagName)
}

// SelectSHA256Asset finds a matching .sha256 checksum asset in the release, if any.
func SelectSHA256Asset(release *GitHubRelease, msiName string) *GitHubAsset {
	if release == nil {
		return nil
	}
	msiLower := strings.ToLower(msiName)
	var generic *GitHubAsset
	for i := range release.Assets {
		a := &release.Assets[i]
		nameLower := strings.ToLower(a.Name)
		if nameLower == msiLower+".sha256" || nameLower == msiLower+".sha256sum" {
			return a
		}
		if strings.HasSuffix(nameLower, ".sha256") || strings.HasSuffix(nameLower, ".sha256sum") {
			if generic == nil {
				generic = a
			}
		}
	}
	return generic
}

// DownloadAsset downloads a GitHub release asset atomically to destPath.
// When Token is set and asset.APIURL is populated, it uses the GitHub API octet-stream endpoint
// so private repository assets work seamlessly.
func (c *GitHubClient) DownloadAsset(ctx context.Context, asset *GitHubAsset, destPath string) error {
	if asset == nil {
		return fmt.Errorf("nil asset")
	}
	downloadURL := asset.BrowserDownloadURL
	accept := "application/octet-stream"
	if c.Token != "" && asset.APIURL != "" {
		downloadURL = asset.APIURL
	}
	if downloadURL == "" {
		return fmt.Errorf("asset %q has no download URL", asset.Name)
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}

	// Use a client with a longer timeout for large MSI downloads
	dlClient := &http.Client{
		Transport: c.HTTPClient.Transport,
		Timeout:   15 * time.Minute,
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	c.addHeaders(req, accept)

	resp, err := dlClient.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", asset.Name, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("download %s returned HTTP %d: %s", asset.Name, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	tmpPath := destPath + ".part"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}

	written, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write %s: %w", tmpPath, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return closeErr
	}
	if asset.Size > 0 && written != asset.Size {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("incomplete download for %s: got %d bytes, expected %d", asset.Name, written, asset.Size)
	}

	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// VerifyFileSHA256 verifies filePath against a sha256sum file at checksumFilePath.
func VerifyFileSHA256(filePath, checksumFilePath, targetFileName string) error {
	expected, err := parseSHA256ForFile(checksumFilePath, targetFileName)
	if err != nil {
		return err
	}
	actual, err := computeFileSHA256(filePath)
	if err != nil {
		return err
	}
	if !strings.EqualFold(expected, actual) {
		return fmt.Errorf("sha256 mismatch for %s: expected %s, got %s", targetFileName, expected, actual)
	}
	return nil
}

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func parseSHA256ForFile(checksumPath, targetFileName string) (string, error) {
	f, err := os.Open(checksumPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	targetLower := strings.ToLower(filepath.Base(targetFileName))
	var singleHash string
	var validLines int

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		hash := fields[0]
		if len(hash) != 64 {
			continue
		}
		if _, err := hex.DecodeString(hash); err != nil {
			continue
		}
		validLines++
		singleHash = hash
		if len(fields) >= 2 {
			name := strings.TrimPrefix(fields[1], "*")
			name = strings.ToLower(filepath.Base(name))
			if name == targetLower {
				return hash, nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if validLines == 1 && singleHash != "" {
		return singleHash, nil
	}
	return "", fmt.Errorf("no sha256 entry found for %q in %s", targetFileName, checksumPath)
}
