package main

import (
	"fmt"
	"strconv"
	"strings"
)

// Version represents a parsed semantic / GLPI-Agent version (e.g. 1.23.1, 1.23.0.1, v1.23-dev, 1.23.0-beta1).
type Version struct {
	Raw        string
	Major      int
	Minor      int
	Patch      int
	Build      int
	Prerelease string
}

// ParseVersion parses a tag or version string such as "v1.23.1", "1.23", "1.23-dev", "1.23.1-beta2".
func ParseVersion(raw string) (Version, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return Version{}, fmt.Errorf("empty version string")
	}

	var pre string
	if idx := strings.IndexAny(s, "-+"); idx != -1 {
		if s[idx] == '-' {
			pre = s[idx+1:]
			if plusIdx := strings.IndexByte(pre, '+'); plusIdx != -1 {
				pre = pre[:plusIdx]
			}
		}
		s = s[:idx]
	}

	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 4 {
		return Version{}, fmt.Errorf("invalid version format: %q", raw)
	}

	major, err := strconv.Atoi(parts[0])
	if err != nil || major < 0 {
		return Version{}, fmt.Errorf("invalid major version in %q: %w", raw, err)
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return Version{}, fmt.Errorf("invalid minor version in %q: %w", raw, err)
	}
	patch := 0
	if len(parts) >= 3 {
		patch, err = strconv.Atoi(parts[2])
		if err != nil || patch < 0 {
			return Version{}, fmt.Errorf("invalid patch version in %q: %w", raw, err)
		}
	}
	build := 0
	if len(parts) >= 4 {
		build, err = strconv.Atoi(parts[3])
		if err != nil || build < 0 {
			return Version{}, fmt.Errorf("invalid build version in %q: %w", raw, err)
		}
	}

	return Version{
		Raw:        raw,
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Build:      build,
		Prerelease: pre,
	}, nil
}

// Compare compares v with other.
// Returns -1 if v < other, 0 if v == other, +1 if v > other.
func (v Version) Compare(other Version) int {
	if v.Major != other.Major {
		if v.Major < other.Major {
			return -1
		}
		return 1
	}
	if v.Minor != other.Minor {
		if v.Minor < other.Minor {
			return -1
		}
		return 1
	}
	if v.Patch != other.Patch {
		if v.Patch < other.Patch {
			return -1
		}
		return 1
	}
	if v.Build != other.Build {
		if v.Build < other.Build {
			return -1
		}
		return 1
	}

	// Stable release > any prerelease of the same major.minor.patch
	if v.Prerelease == "" && other.Prerelease == "" {
		return 0
	}
	if v.Prerelease == "" {
		return 1
	}
	if other.Prerelease == "" {
		return -1
	}

	return comparePrerelease(v.Prerelease, other.Prerelease)
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	partsA := strings.Split(a, ".")
	partsB := strings.Split(b, ".")
	maxLen := len(partsA)
	if len(partsB) > maxLen {
		maxLen = len(partsB)
	}
	for i := 0; i < maxLen; i++ {
		if i >= len(partsA) {
			return -1
		}
		if i >= len(partsB) {
			return 1
		}
		pa, pb := partsA[i], partsB[i]
		if pa == pb {
			continue
		}
		na, errA := strconv.Atoi(pa)
		nb, errB := strconv.Atoi(pb)
		if errA == nil && errB == nil {
			if na < nb {
				return -1
			}
			return 1
		}
		if pa < pb {
			return -1
		}
		return 1
	}
	return 0
}

// IsNewer returns true if remoteTag represents a strictly newer version than currentVer.
func IsNewer(remoteTag, currentVer string) (bool, error) {
	remote, err := ParseVersion(remoteTag)
	if err != nil {
		return false, fmt.Errorf("parse remote tag %q: %w", remoteTag, err)
	}
	current, err := ParseVersion(currentVer)
	if err != nil {
		return false, fmt.Errorf("parse current version %q: %w", currentVer, err)
	}
	return remote.Compare(current) > 0, nil
}
