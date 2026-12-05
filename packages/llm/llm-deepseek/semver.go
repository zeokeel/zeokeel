// Go-only glue: the strict subset of npm `semver` 7 that listed-catalog.ts
// uses — `semver.valid(version)` and `semver.gte(a, b)`.

package llmdeepseek

import (
	"math/big"
	"regexp"
	"strings"
)

var semverPattern = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)` +
	`(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][a-zA-Z0-9-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][a-zA-Z0-9-]*))*))?` +
	`(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)

type semverVersion struct {
	main       [3]*big.Int
	prerelease []string
}

func parseSemver(version string) (*semverVersion, bool) {
	version = strings.TrimFunc(version, isJSWhitespace)
	if len(version) > 256 {
		return nil, false
	}
	match := semverPattern.FindStringSubmatch(version)
	if match == nil {
		return nil, false
	}
	parsed := &semverVersion{}
	for i := range 3 {
		parsed.main[i], _ = new(big.Int).SetString(match[i+1], 10)
		if parsed.main[i].BitLen() > 53 {
			return nil, false
		}
	}
	if match[4] != "" {
		parsed.prerelease = strings.Split(match[4], ".")
	}
	return parsed, true
}

// semverValid is `semver.valid(version) !== null`.
func semverValid(version string) bool {
	_, ok := parseSemver(version)
	return ok
}

func numericIdentifier(id string) bool {
	for _, c := range id {
		if c < '0' || c > '9' {
			return false
		}
	}
	return id != ""
}

func compareIdentifier(a, b string) int {
	an, bn := numericIdentifier(a), numericIdentifier(b)
	switch {
	case an && bn:
		x, _ := new(big.Int).SetString(a, 10)
		y, _ := new(big.Int).SetString(b, 10)
		return x.Cmp(y)
	case an:
		return -1
	case bn:
		return 1
	}
	return strings.Compare(a, b)
}

func compareSemver(a, b *semverVersion) int {
	for i := range 3 {
		if c := a.main[i].Cmp(b.main[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(a.prerelease) > 0 && len(b.prerelease) == 0:
		return -1
	case len(a.prerelease) == 0 && len(b.prerelease) > 0:
		return 1
	}
	for i := 0; ; i++ {
		switch {
		case i >= len(a.prerelease) && i >= len(b.prerelease):
			return 0
		case i >= len(b.prerelease):
			return 1
		case i >= len(a.prerelease):
			return -1
		}
		if c := compareIdentifier(a.prerelease[i], b.prerelease[i]); c != 0 {
			return c
		}
	}
}

// semverGte is `semver.gte(a, b)`; an invalid version is never greater.
func semverGte(a, b string) bool {
	left, ok1 := parseSemver(a)
	right, ok2 := parseSemver(b)
	if !ok1 || !ok2 {
		return false
	}
	return compareSemver(left, right) >= 0
}
