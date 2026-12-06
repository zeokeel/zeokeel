// Port of the download half of DSH apps/desktop/src/updates/electron-updater/*
// (`electron-updater` fetches the feed's file block once a check reports a newer
// version).
//
// DSH lets electron-updater download and verify through its own executor. The Go
// shell does the same work explicitly so every step is testable without network
// access: the HTTP client is a seam, the file system is a seam, the digest comes
// from the release's SHA-256 manifest (GitHub Releases, HANDOFF D16), and a
// mismatch is a hard failure rather than a warning. Nothing is executed and
// nothing is installed here; update_install.go owns that.
//
// Like the check, the download refuses any non-HTTPS asset URL except loopback,
// which keeps the shipped path on TLS while letting tests use a local server.

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// ShellFileSystem is the file-system seam of the update path: download staging,
// digest manifests, the executable swap, and the tray diagnostics record.
type ShellFileSystem interface {
	// MkdirAll creates a directory tree.
	MkdirAll(path string, perm os.FileMode) error
	// Create truncates or creates a file for streaming writes.
	Create(path string) (io.WriteCloser, error)
	// ReadFile reads a whole file.
	ReadFile(path string) ([]byte, error)
	// WriteFile replaces a whole file.
	WriteFile(path string, data []byte, perm os.FileMode) error
	// Rename moves a file.
	Rename(oldPath, newPath string) error
	// Remove deletes a file, reporting a missing file as nil.
	Remove(path string) error
	// Stat describes a path.
	Stat(path string) (os.FileInfo, error)
}

// OSShellFileSystem is the real file system.
type OSShellFileSystem struct{}

// MkdirAll implements ShellFileSystem.
func (OSShellFileSystem) MkdirAll(name string, perm os.FileMode) error {
	return os.MkdirAll(name, perm)
}

// Create implements ShellFileSystem.
func (OSShellFileSystem) Create(name string) (io.WriteCloser, error) {
	return os.Create(name)
}

// ReadFile implements ShellFileSystem.
func (OSShellFileSystem) ReadFile(name string) ([]byte, error) {
	return os.ReadFile(name)
}

// WriteFile implements ShellFileSystem.
func (OSShellFileSystem) WriteFile(name string, data []byte, perm os.FileMode) error {
	return os.WriteFile(name, data, perm)
}

// Rename implements ShellFileSystem.
func (OSShellFileSystem) Rename(oldPath, newPath string) error {
	return os.Rename(oldPath, newPath)
}

// Remove implements ShellFileSystem. A file that is already gone is not an
// error: the executable swap removes a stale backup before it makes a new one.
func (OSShellFileSystem) Remove(name string) error {
	err := os.Remove(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Stat implements ShellFileSystem.
func (OSShellFileSystem) Stat(name string) (os.FileInfo, error) {
	return os.Stat(name)
}

// Update download failures. A caller distinguishes "the release cannot be
// installed here" (no asset, no manifest, no installer) from I/O and network
// errors, because only the latter are worth retrying.
var (
	// ErrNoUpdateAsset reports a release without a file for this platform.
	ErrNoUpdateAsset = errors.New("desktop update: the release carries no download for this platform")
	// ErrNoChecksum reports a release whose download has no digest manifest.
	// The shell refuses unverifiable downloads instead of installing them.
	ErrNoChecksum = errors.New("desktop update: the release carries no SHA-256 manifest")
	// ErrChecksumMismatch reports a download whose digest differs from the
	// manifest entry.
	ErrChecksumMismatch = errors.New("desktop update: the download does not match its SHA-256 digest")
	// ErrAssetTooLarge reports an asset above the size limit.
	ErrAssetTooLarge = errors.New("desktop update: the download exceeds the size limit")
)

// DefaultUpdateMaxBytes bounds one download (2 GiB). Installers are far smaller;
// the limit stops a hostile or broken server from filling the disk.
const DefaultUpdateMaxBytes int64 = 2 << 30

// ErrManifestSignature reports a digest manifest whose detached signature the
// pinned release key does not accept.
var ErrManifestSignature = errors.New("desktop update: the digest manifest is not authentic")

// MaxChecksumManifestBytes bounds the digest manifest a release may carry.
const MaxChecksumManifestBytes int64 = 1 << 20

// DownloadResult describes one verified download.
type DownloadResult struct {
	// Path is the verified file.
	Path string
	// AssetName is the file name the release advertised.
	AssetName string
	// Size is the byte length.
	Size int64
	// SHA256 is the hex digest that was computed and verified.
	SHA256 string
	// ChecksumURL is where the digest manifest came from.
	ChecksumURL string
}

// DownloadOptions are the collaborators and facts one download uses.
type DownloadOptions struct {
	// Check is the classified release to download.
	Check UpdateCheck
	// Client performs the requests; nil uses a 5 min default client.
	Client *http.Client
	// FS is the file system; nil uses the real one.
	FS ShellFileSystem
	// Dir is the staging directory; empty means
	// <user cache>/zeokeel/updates/<version>.
	Dir string
	// MaxBytes bounds the download; 0 means DefaultUpdateMaxBytes.
	MaxBytes int64
	// UserAgent identifies the shell to the asset host.
	UserAgent string
	// VerifyManifest authenticates the digest manifest before its digests are
	// trusted. nil leaves the digest-only behaviour of a build that pins no
	// release key.
	//
	// The manifest arrives over the same channel as the asset, so by itself it
	// proves only that the two travelled together; a detached signature checked
	// against a pinned key is what makes the digest authoritative.
	VerifyManifest func(manifest []byte) error
}

// DownloadUpdate fetches the platform asset, verifies it against the release's
// SHA-256 manifest, and leaves the verified file in the staging directory.
//
// The file is written to `<asset>.part` and renamed only after the digest
// matches, so an interrupted or corrupted download can never be picked up by
// the installer. A missing manifest is an error: the shell never installs a
// file it cannot check.
func DownloadUpdate(ctx context.Context, options DownloadOptions) (DownloadResult, error) {
	check := options.Check
	if check.AssetURL == "" {
		return DownloadResult{}, ErrNoUpdateAsset
	}
	assetName := check.AssetName
	if assetName == "" {
		// A caller that only has the URL still gets a deterministic file name.
		if parsed, err := url.Parse(check.AssetURL); err == nil {
			assetName = path.Base(parsed.Path)
		}
	}
	// The name becomes a file inside the staging directory: refuse anything
	// that could leave it (a release is remote input, even over HTTPS).
	if assetName == "" || assetName == "." || assetName == ".." ||
		assetName != path.Base(assetName) || strings.ContainsAny(assetName, `/\\`) {
		return DownloadResult{}, fmt.Errorf("%w: unusable asset name %q", ErrNoUpdateAsset, assetName)
	}
	assetURL, err := requireSecureUpdateURL(check.AssetURL)
	if err != nil {
		return DownloadResult{}, err
	}
	if check.ChecksumURL == "" {
		return DownloadResult{}, ErrNoChecksum
	}
	checksumURL, err := requireSecureUpdateURL(check.ChecksumURL)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("%w: %v", ErrNoChecksum, err)
	}
	client := options.Client
	if client == nil {
		client = &http.Client{
			Timeout: 5 * time.Minute,
			// Every hop is checked: a release host redirects to a storage host,
			// and a downgrade there would deliver the installer over plain HTTP
			// with the digest manifest coming over the same hop.
			CheckRedirect: func(request *http.Request, via []*http.Request) error {
				if len(via) >= maxUpdateRedirects {
					return errors.New("desktop update: too many redirects")
				}
				if len(via) == 0 {
					return nil
				}
				return checkRedirectScheme(via[len(via)-1].URL, request.URL)
			},
		}
	}
	fs := options.FS
	if fs == nil {
		fs = OSShellFileSystem{}
	}
	maxBytes := options.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultUpdateMaxBytes
	}
	userAgent := options.UserAgent
	if userAgent == "" {
		userAgent = ProductName + "/" + ProductVersion
	}

	manifest, err := fetchUpdateBody(ctx, client, checksumURL, MaxChecksumManifestBytes, userAgent)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("desktop update: checksum manifest: %w", err)
	}
	if options.VerifyManifest != nil {
		if err := options.VerifyManifest(manifest); err != nil {
			// The digest is only as trustworthy as the manifest that carries it.
			return DownloadResult{}, fmt.Errorf("%w: %v", ErrManifestSignature, err)
		}
	}
	expected, ok := LookupDigest(ParseChecksumManifest(manifest), assetName)
	if !ok {
		return DownloadResult{}, fmt.Errorf("%w: no entry for %q", ErrChecksumMismatch, assetName)
	}

	dir := options.Dir
	if dir == "" {
		dir, err = DefaultUpdateDir(check.Latest)
		if err != nil {
			return DownloadResult{}, err
		}
	}
	if err := fs.MkdirAll(dir, 0o700); err != nil {
		return DownloadResult{}, fmt.Errorf("desktop update: create staging directory: %w", err)
	}
	finalPath := filepath.Join(dir, assetName)
	partialPath := finalPath + ".part"

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL.String(), nil)
	if err != nil {
		return DownloadResult{}, err
	}
	request.Header.Set("User-Agent", userAgent)
	// GitHub serves release assets through a redirect to a storage host; the
	// default client follows it and the digest check covers what arrives.
	response, err := client.Do(request)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("desktop update: download %s: %w", assetName, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return DownloadResult{}, fmt.Errorf("desktop update: download %s: %s: %s", assetName, response.Status, strings.TrimSpace(string(body)))
	}

	file, err := fs.Create(partialPath)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("desktop update: create %s: %w", partialPath, err)
	}
	discard := func() { _ = fs.Remove(partialPath) }
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(response.Body, maxBytes+1))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		discard()
		return DownloadResult{}, fmt.Errorf("desktop update: write %s: %w", assetName, err)
	}
	if written > maxBytes {
		discard()
		return DownloadResult{}, fmt.Errorf("%w: %s is larger than %d bytes", ErrAssetTooLarge, assetName, maxBytes)
	}
	if written == 0 {
		discard()
		return DownloadResult{}, fmt.Errorf("desktop update: %s is empty", assetName)
	}
	digest := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(digest, expected) {
		discard()
		return DownloadResult{}, fmt.Errorf("%w: %s has %s, the release says %s", ErrChecksumMismatch, assetName, digest, expected)
	}
	// Replace an earlier download of the same version.
	if err := fs.Remove(finalPath); err != nil {
		discard()
		return DownloadResult{}, fmt.Errorf("desktop update: replace %s: %w", finalPath, err)
	}
	if err := fs.Rename(partialPath, finalPath); err != nil {
		discard()
		return DownloadResult{}, fmt.Errorf("desktop update: publish %s: %w", assetName, err)
	}
	return DownloadResult{
		Path:        finalPath,
		AssetName:   assetName,
		Size:        written,
		SHA256:      digest,
		ChecksumURL: checksumURL.String(),
	}, nil
}

// fetchUpdateBody reads one bounded response body.
func fetchUpdateBody(ctx context.Context, client *http.Client, target *url.URL, limit int64, userAgent string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return nil, fmt.Errorf("%s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit))
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, errors.New("empty response")
	}
	return body, nil
}

// maxUpdateRedirects bounds one download's redirect chain.
const maxUpdateRedirects = 10

// checkRedirectScheme refuses a redirect that leaves HTTPS (or a loopback
// fixture host). The prior hop is the URL GitHub answered with; the next is
// where the bytes would actually come from.
func checkRedirectScheme(previous, next *url.URL) error {
	if next == nil {
		return errors.New("desktop update: redirect without a target")
	}
	switch {
	case next.Scheme == "https":
		return nil
	case next.Scheme == "http" && isLoopbackHost(next.Hostname()):
		return nil
	}
	from := ""
	if previous != nil {
		from = previous.String()
	}
	return fmt.Errorf("desktop update: refusing a redirect from %q to non-HTTPS %q", from, next.String())
}

// requireSecureUpdateURL validates one update URL: HTTPS, or plain HTTP only
// for a loopback host (tests).
func requireSecureUpdateURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("desktop update: invalid URL %q", raw)
	}
	switch {
	case parsed.Scheme == "https":
		return parsed, nil
	case parsed.Scheme == "http" && isLoopbackHost(parsed.Hostname()):
		return parsed, nil
	}
	return nil, fmt.Errorf("desktop update: refusing non-HTTPS URL %q", raw)
}

// DefaultUpdateDir is the staging directory for one version
// (`<user cache>/zeokeel/updates/<version>`).
func DefaultUpdateDir(version string) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return "", fmt.Errorf("desktop update: no user cache directory: %w", err)
	}
	name := version
	if name == "" {
		name = ProductVersion
	}
	name = strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(name)
	return filepath.Join(base, ProductName, "updates", name), nil
}

// ParseChecksumManifest parses the digest files a release may carry: the
// `sha256sum` format (`<hex>  <name>` / `<hex> *<name>`), the BSD tag format
// (`SHA256 (<name>) = <hex>`), and the same lines with a `./` prefix. Unknown
// lines are skipped so a manifest with comments still works.
func ParseChecksumManifest(data []byte) map[string]string {
	sums := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if digest, name, ok := parseBSDChecksumLine(line); ok {
			recordDigest(sums, name, digest)
			continue
		}
		if len(line) < 66 {
			continue
		}
		digest := strings.TrimSpace(line[:64])
		if !isSHA256Hex(digest) {
			continue
		}
		separator := line[64]
		if separator != ' ' && separator != '\t' {
			continue
		}
		name := strings.TrimSpace(line[65:])
		name = strings.TrimPrefix(name, "*")
		if name == "" {
			continue
		}
		recordDigest(sums, name, digest)
	}
	return sums
}

// parseBSDChecksumLine reads `SHA256 (name) = digest`.
func parseBSDChecksumLine(line string) (digest, name string, ok bool) {
	prefix := "SHA256 ("
	if len(line) <= len(prefix) || !strings.HasPrefix(strings.ToUpper(line), prefix) {
		return "", "", false
	}
	closing := strings.Index(line, ") = ")
	if closing < len(prefix) {
		return "", "", false
	}
	name = line[len(prefix):closing]
	digest = strings.TrimSpace(line[closing+len(") = "):])
	if name == "" || !isSHA256Hex(digest) {
		return "", "", false
	}
	return strings.ToLower(digest), name, true
}

// recordDigest stores a digest under the name as written and under its base
// name, so a manifest that prefixes `./` still matches.
func recordDigest(sums map[string]string, name, digest string) {
	sums[name] = digest
	trimmed := strings.TrimPrefix(name, "./")
	sums[trimmed] = digest
	sums[path.Base(trimmed)] = digest
}

// LookupDigest finds the digest for one asset name.
func LookupDigest(sums map[string]string, assetName string) (string, bool) {
	for _, key := range []string{assetName, strings.TrimPrefix(assetName, "./"), path.Base(assetName)} {
		if digest, ok := sums[key]; ok {
			return digest, true
		}
	}
	return "", false
}

// isSHA256Hex reports a 64-character hexadecimal digest.
func isSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, char := range value {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'f':
		case char >= 'A' && char <= 'F':
		default:
			return false
		}
	}
	return true
}
