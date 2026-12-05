// Port of DSH apps/desktop/src/updates/electron-updater/* and
// src/update-coordinator.ts (the check half).
//
// DSH asks electron-updater for a channel feed YAML hosted by DeepSeek and
// compares versions through electron-updater's semver. HANDOFF D16 replaces
// the source: ZeoKeel checks GitHub Releases for zeokeel/zeokeel and never
// contacts a DeepSeek update service. The HTTP client, API root, and platform
// are injectable so the check is unit-testable without network access.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ReleaseAsset is one downloadable file of a release.
type ReleaseAsset struct {
	// Name is the asset filename.
	Name string `json:"name"`
	// BrowserDownloadURL is the asset URL.
	BrowserDownloadURL string `json:"browser_download_url"`
	// Size is the byte length.
	Size int64 `json:"size"`
}

// Release is the subset of the GitHub release payload the shell reads.
type Release struct {
	// TagName is the release tag (`v0.2.0`).
	TagName string `json:"tag_name"`
	// Name is the release title.
	Name string `json:"name"`
	// Body is the release notes.
	Body string `json:"body"`
	// HTMLURL is the release page.
	HTMLURL string `json:"html_url"`
	// Draft and Prerelease classify the release.
	Draft      bool `json:"draft"`
	Prerelease bool `json:"prerelease"`
	// PublishedAt is the publication time.
	PublishedAt time.Time `json:"published_at"`
	// Assets are the downloadable files.
	Assets []ReleaseAsset `json:"assets"`
}

// UpdateCheck is the outcome of one check.
type UpdateCheck struct {
	// Available reports a strictly newer release than Current.
	Available bool
	// Current is the version the shell runs.
	Current string
	// Latest is the newest release version (tag without its `v`).
	Latest string
	// ReleaseURL is the release page, when the release carries one.
	ReleaseURL string
	// Notes is the release body.
	Notes string
	// AssetName and AssetURL name the download for this platform, when the
	// release carries one.
	AssetName string
	AssetURL  string
	// ChecksumURL is the SHA-256 digest file for the platform asset, when the
	// release carries one.
	ChecksumURL string
}

// UpdateOptions are the facts and collaborators one check uses.
type UpdateOptions struct {
	// Client performs the request; nil uses a 30 s default client.
	Client *http.Client
	// APIBase is the GitHub API root (default DefaultUpdateAPI).
	APIBase string
	// Owner and Repo name the release repository (default zeokeel/zeokeel).
	Owner string
	Repo  string
	// Current is the running product version.
	Current string
	// GOOS and GOARCH select the platform asset; empty means the runtime.
	GOOS   string
	GOARCH string
	// UserAgent identifies the shell to GitHub.
	UserAgent string
}

// ErrNoUpdateSource reports a repository with no published release.
var ErrNoUpdateSource = errors.New("desktop update: no published release")

// CheckForUpdate queries the latest GitHub release and classifies it.
func CheckForUpdate(ctx context.Context, options UpdateOptions) (UpdateCheck, error) {
	owner, repo := options.Owner, options.Repo
	if owner == "" {
		owner = UpdateOwner
	}
	if repo == "" {
		repo = UpdateRepo
	}
	base := options.APIBase
	if base == "" {
		base = DefaultUpdateAPI
	}
	endpoint, err := releaseEndpoint(base, owner, repo)
	if err != nil {
		return UpdateCheck{}, err
	}
	current := options.Current
	if current == "" {
		current = ProductVersion
	}
	goos, goarch := options.GOOS, options.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	client := options.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return UpdateCheck{}, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	userAgent := options.UserAgent
	if userAgent == "" {
		userAgent = ProductName + "/" + ProductVersion
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := client.Do(request)
	if err != nil {
		return UpdateCheck{}, fmt.Errorf("desktop update: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return UpdateCheck{}, ErrNoUpdateSource
	}
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return UpdateCheck{}, fmt.Errorf("desktop update: %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	var release Release
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&release); err != nil {
		return UpdateCheck{}, fmt.Errorf("desktop update: invalid release payload: %w", err)
	}
	if release.Draft || release.Prerelease {
		return UpdateCheck{}, fmt.Errorf("desktop update: latest release %q is not a stable release", release.TagName)
	}
	latest := NormalizeVersion(release.TagName)
	if latest == "" {
		return UpdateCheck{}, fmt.Errorf("desktop update: release tag %q is not a version", release.TagName)
	}
	check := UpdateCheck{Current: current, Latest: latest, ReleaseURL: release.HTMLURL, Notes: release.Body}
	check.Available = CompareVersions(latest, current) > 0
	asset, checksum := SelectAssets(release.Assets, goos, goarch)
	if asset != nil {
		check.AssetName, check.AssetURL = asset.Name, asset.BrowserDownloadURL
	}
	if checksum != nil {
		check.ChecksumURL = checksum.BrowserDownloadURL
	}
	return check, nil
}

// releaseEndpoint validates the API root and builds the latest-release URL.
//
// The check refuses any non-HTTPS root except loopback, which keeps the
// shipped default on TLS while letting tests use a local server
// (requireSecureUpdateURL is shared with the download path).
func releaseEndpoint(base, owner, repo string) (string, error) {
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("desktop update: invalid API root %q", base)
	}
	if _, err := requireSecureUpdateURL(base); err != nil {
		return "", fmt.Errorf("desktop update: refusing non-HTTPS API root %q", base)
	}
	return strings.TrimRight(parsed.String(), "/") + "/repos/" + owner + "/" + repo + "/releases/latest", nil
}

// isLoopbackHost reports a loopback API root (tests only).
func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}

// NormalizeVersion strips a leading `v` and trims spaces.
func NormalizeVersion(tag string) string {
	value := strings.TrimSpace(tag)
	value = strings.TrimPrefix(value, "v")
	value = strings.TrimPrefix(value, "V")
	parts := strings.SplitN(value, "+", 2)
	return parts[0]
}

// CompareVersions orders two versions: negative when a < b, zero when equal,
// positive when a > b. A version with a pre-release suffix is lower than the
// same version without one.
func CompareVersions(a, b string) int {
	aCore, aPre := splitPrerelease(NormalizeVersion(a))
	bCore, bPre := splitPrerelease(NormalizeVersion(b))
	if diff := compareCore(aCore, bCore); diff != 0 {
		return diff
	}
	switch {
	case aPre == "" && bPre == "":
		return 0
	case aPre == "":
		return 1
	case bPre == "":
		return -1
	}
	return comparePrerelease(aPre, bPre)
}

// splitPrerelease separates `1.2.3-rc.1` into its core and suffix.
func splitPrerelease(version string) (core, prerelease string) {
	if index := strings.IndexByte(version, '-'); index >= 0 {
		return version[:index], version[index+1:]
	}
	return version, ""
}

// compareCore compares dot-separated numeric cores.
func compareCore(a, b string) int {
	aParts, bParts := strings.Split(a, "."), strings.Split(b, ".")
	for index := 0; index < len(aParts) || index < len(bParts); index++ {
		aPart, bPart := "0", "0"
		if index < len(aParts) {
			aPart = aParts[index]
		}
		if index < len(bParts) {
			bPart = bParts[index]
		}
		aNumber, aOK := parseNumeric(aPart)
		bNumber, bOK := parseNumeric(bPart)
		if !aOK || !bOK {
			// Non-numeric cores order lexically, which keeps a malformed tag
			// from comparing as newer than every release.
			if aPart != bPart {
				if aPart < bPart {
					return -1
				}
				return 1
			}
			continue
		}
		switch {
		case aNumber < bNumber:
			return -1
		case aNumber > bNumber:
			return 1
		}
	}
	return 0
}

// comparePrerelease orders dot-separated pre-release identifiers.
func comparePrerelease(a, b string) int {
	aParts, bParts := strings.Split(a, "."), strings.Split(b, ".")
	for index := 0; index < len(aParts) || index < len(bParts); index++ {
		if index >= len(aParts) {
			return -1
		}
		if index >= len(bParts) {
			return 1
		}
		aNumber, aOK := parseNumeric(aParts[index])
		bNumber, bOK := parseNumeric(bParts[index])
		switch {
		case aOK && bOK:
			if aNumber != bNumber {
				if aNumber < bNumber {
					return -1
				}
				return 1
			}
		case aOK:
			return -1
		case bOK:
			return 1
		case aParts[index] != bParts[index]:
			if aParts[index] < bParts[index] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// parseNumeric reads a non-negative decimal integer.
func parseNumeric(value string) (int, bool) {
	if value == "" {
		return 0, false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return 0, false
		}
	}
	number, err := strconv.Atoi(value)
	return number, err == nil
}

// assetSuffixes maps a platform and architecture to the asset filename
// suffixes the packaging step produces, most preferred first.
func assetSuffixes(goos, goarch string) []string {
	switch goos {
	case "linux":
		if goarch == "amd64" {
			return []string{"linux-amd64.AppImage", "amd64.AppImage", "x86_64.AppImage", ".AppImage", "linux-amd64.deb"}
		}
		return []string{"linux-" + goarch + ".AppImage", ".AppImage"}
	case "darwin":
		// The dmg is what the updater can install silently (it replaces the
		// bundle); the tarball stays as a manual fallback.
		if goarch == "arm64" {
			return []string{"mac-arm64.dmg", "aarch64.dmg", "arm64.dmg", ".dmg", "mac-arm64.tar.gz"}
		}
		return []string{"mac-x64.dmg", ".dmg", "mac-x64.tar.gz"}
	case "windows":
		// The installer is the one asset a silent upgrade can run; the portable
		// exe is the fallback (and the only asset on ARM64 today).
		if goarch == "amd64" {
			return []string{"win-x64-setup.exe", "win-x64.msix", "win-x64.exe", ".msix", ".exe"}
		}
		return []string{"win-" + goarch + "-setup.exe", "win-" + goarch + ".msix", "win-" + goarch + ".exe", ".msix"}
	}
	return nil
}

// SelectAssets picks the platform download and its checksum file.
func SelectAssets(assets []ReleaseAsset, goos, goarch string) (*ReleaseAsset, *ReleaseAsset) {
	suffixes := assetSuffixes(goos, goarch)
	var chosen *ReleaseAsset
	for _, suffix := range suffixes {
		for index := range assets {
			asset := &assets[index]
			if strings.HasSuffix(strings.ToLower(asset.Name), strings.ToLower(suffix)) {
				chosen = asset
				break
			}
		}
		if chosen != nil {
			break
		}
	}
	checksum := selectChecksum(assets, chosen)
	return chosen, checksum
}

// selectChecksum finds the digest file for one asset.
func selectChecksum(assets []ReleaseAsset, chosen *ReleaseAsset) *ReleaseAsset {
	for index := range assets {
		asset := &assets[index]
		lower := strings.ToLower(asset.Name)
		if chosen != nil && asset.Name == chosen.Name+".sha256" {
			return asset
		}
		if strings.Contains(lower, "sha256") || strings.Contains(lower, "checksums") {
			// A digest file that names the asset wins over a generic manifest.
			if chosen != nil && strings.Contains(lower, strings.ToLower(chosen.Name)) {
				return asset
			}
		}
	}
	for index := range assets {
		lower := strings.ToLower(assets[index].Name)
		if strings.Contains(lower, "sha256") || strings.Contains(lower, "checksums") {
			return &assets[index]
		}
	}
	return nil
}
