# GLPI Agent Windows Auto-Updater Service (`glpi-agent-updater`)

`glpi-agent-updater` is a native Windows service that checks GitHub Releases every **5 minutes** (300 seconds) and automatically upgrades GLPI Agent whenever a newer tagged release is published.

## How It Works

1. Runs as the Windows service `glpi-agent-updater` (`GLPI Agent Auto-Updater`), installed and started automatically by the GLPI Agent MSI installer.
2. Reads the currently installed GLPI Agent version from Windows Registry (`HKLM\SOFTWARE\GLPI-Agent\Installer\Version`, with fallback to `Version.pm`).
3. Every 5 minutes, queries the GitHub Releases API for the configured repository (`cameozakyazilim/glpi-agent` by default) using `ETag` (`If-None-Match`) conditional requests so `304 Not Modified` checks consume **zero** GitHub API rate limit.
4. When a newer semantic version tag is found (e.g. `v1.23.1` or `1.23.1` > `1.23.0`):
   - Downloads the matching Windows MSI asset (`GLPI-Agent-*-x64.msi`) into `<InstallDir>\var\updater\`.
   - If a `.sha256` checksum asset exists on the release, verifies the downloaded MSI's SHA-256 hash before installation.
   - Launches `msiexec.exe /i <msi> /qn /norestart /L*v <log>` in a detached process so Windows Installer can cleanly stop both `glpi-agent` and `glpi-agent-updater`, upgrade all files while preserving existing configuration, and restart both services automatically.

## Configuration

### MSI Install-Time Properties

All updater settings can be passed during MSI installation and are stored under `HKLM\SOFTWARE\GLPI-Agent\Updater`:

| MSI Property | Registry Value | Default | Description |
|---|---|---|---|
| `UPDATER_ENABLED` | `Enabled` | `1` | Enable (`1`) or disable (`0`) automatic updates |
| `UPDATER_REPO` | `Repository` | `cameozakyazilim/glpi-agent` | GitHub repository (`owner/repo`) |
| `UPDATER_INTERVAL` | `Interval` | `300` | Check interval in seconds (minimum `60`, default 5 minutes) |
| `UPDATER_PRERELEASE` | `IncludePrerelease` | `0` | Include prerelease tags (`1`) or stable releases only (`0`) |
| `UPDATER_GITHUB_TOKEN` | `GitHubToken` | *(empty)* | Optional GitHub PAT (for private repos or higher API limits) |

Example silent install:
```bat
msiexec /i GLPI-Agent-1.23.1-x64.msi /qn SERVER="https://glpi.example.com/" UPDATER_ENABLED=1 UPDATER_INTERVAL=300
```

### CLI Commands

```bat
glpi-agent-updater.exe --status
glpi-agent-updater.exe --check-once --dry-run
glpi-agent-updater.exe --check-once
glpi-agent-updater.exe --run
glpi-agent-updater.exe --install
glpi-agent-updater.exe --start
glpi-agent-updater.exe --stop
glpi-agent-updater.exe --uninstall
```

## Automated Windows Releases via Git Tags

The workflow `.github/workflows/windows-release.yml` triggers automatically when a version tag is pushed:

```bash
git tag v1.23.1
git push origin v1.23.1
```

It will:
1. Run `go test` and compile `glpi-agent-updater.exe`.
2. Build `GLPI-Agent-1.23.1-x64.msi` and `GLPI-Agent-1.23.1-x64.zip`.
3. Generate `glpi-agent-1.23.1.sha256`.
4. Publish a GitHub Release for `v1.23.1` with all assets attached.

All Windows endpoints running `glpi-agent-updater` will detect the new release within 5 minutes and upgrade automatically.
