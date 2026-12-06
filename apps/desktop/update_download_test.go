// Download and digest verification (update_download.go) against a real local
// HTTP server and the real file system: a fake release API plus a fake asset is
// the whole network surface, so the test never leaves the loopback interface.

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// updateServerOptions describe one fake release.
type updateServerOptions struct {
	tag      string
	asset    string
	content  []byte
	sumsName string
	sums     []byte
	// assetStatus overrides the asset response status.
	assetStatus int
	// latestStatus defaults to 200.
	latestStatus int
	// omitChecksum drops the checksum asset from the release payload.
	omitChecksum bool
	// omitAsset drops the platform asset from the release payload.
	omitAsset bool
	// goos and goarch select the platform asset (default linux/amd64).
	goos, goarch string
}

// updateServer serves the latest-release payload and the release's files.
func updateServer(t *testing.T, options updateServerOptions) (*httptest.Server, UpdateCheck) {
	t.Helper()
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/zeokeel/zeokeel/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		status := options.latestStatus
		if status == 0 {
			status = http.StatusOK
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		sumsName := options.sumsName
		if sumsName == "" {
			sumsName = "SHA256SUMS.txt"
		}
		var assets []ReleaseAsset
		if !options.omitAsset {
			assets = append(assets, ReleaseAsset{Name: options.asset, BrowserDownloadURL: base + "/download/" + url.PathEscape(options.asset), Size: int64(len(options.content))})
		}
		if !options.omitChecksum {
			assets = append(assets, ReleaseAsset{Name: sumsName, BrowserDownloadURL: base + "/download/" + url.PathEscape(sumsName)})
		}
		release := Release{
			TagName: options.tag,
			Name:    "ZeoKeel " + options.tag,
			Body:    "notes",
			HTMLURL: "https://example.invalid/releases/" + options.tag,
			Assets:  assets,
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(release)
	})
	mux.HandleFunc("/download/"+options.asset, func(w http.ResponseWriter, r *http.Request) {
		status := options.assetStatus
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write(options.content)
		}
	})
	sumsName := options.sumsName
	if sumsName == "" {
		sumsName = "SHA256SUMS.txt"
	}
	mux.HandleFunc("/download/"+sumsName, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(options.sums)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	base = server.URL

	goos, goarch := options.goos, options.goarch
	if goos == "" {
		goos, goarch = "linux", "amd64"
	}
	check, err := CheckForUpdate(context.Background(), UpdateOptions{
		APIBase: server.URL, Current: "0.1.0", GOOS: goos, GOARCH: goarch,
	})
	if err != nil {
		t.Fatalf("check against the fake release: %v", err)
	}
	return server, check
}

// digestLine is one sha256sum style manifest line.
func digestLine(content []byte, name string) []byte {
	sum := sha256.Sum256(content)
	return []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n")
}

func TestDownloadUpdateVerifiesAndStagesTheAsset(t *testing.T) {
	content := []byte("fake deb bytes\x00\x01\x02")
	_, check := updateServer(t, updateServerOptions{
		tag:     "v0.2.0",
		asset:   "ZeoKeel-linux-amd64.deb",
		content: content,
		sums:    digestLine(content, "ZeoKeel-linux-amd64.deb"),
	})
	dir := t.TempDir()
	result, err := DownloadUpdate(context.Background(), DownloadOptions{Check: check, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if result.Path != filepath.Join(dir, "ZeoKeel-linux-amd64.deb") {
		t.Fatalf("path = %q; want the asset inside the staging directory", result.Path)
	}
	staged, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(staged) != string(content) {
		t.Fatalf("staged bytes = %q; want the served asset", staged)
	}
	sum := sha256.Sum256(content)
	if result.SHA256 != hex.EncodeToString(sum[:]) || result.Size != int64(len(content)) {
		t.Fatalf("result = %+v; want the computed digest and size", result)
	}
	if _, err := os.Stat(result.Path + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file %s survived the download", result.Path)
	}
	if result.ChecksumURL != check.ChecksumURL {
		t.Fatalf("checksum URL = %q; want %q", result.ChecksumURL, check.ChecksumURL)
	}
}

func TestDownloadUpdateRejectsAWrongDigest(t *testing.T) {
	content := []byte("tampered")
	_, check := updateServer(t, updateServerOptions{
		tag:     "v0.2.0",
		asset:   "ZeoKeel-linux-amd64.deb",
		content: content,
		// The manifest describes different bytes.
		sums: digestLine([]byte("the real bytes"), "ZeoKeel-linux-amd64.deb"),
	})
	dir := t.TempDir()
	_, err := DownloadUpdate(context.Background(), DownloadOptions{Check: check, Dir: dir})
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("error = %v; want ErrChecksumMismatch", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging directory kept %v after a failed verification", entries)
	}
}

func TestDownloadUpdateRequiresAVerifiableManifest(t *testing.T) {
	content := []byte("bytes")
	_, check := updateServer(t, updateServerOptions{
		tag:          "v0.2.0",
		asset:        "ZeoKeel-linux-amd64.deb",
		content:      content,
		omitChecksum: true,
	})
	if _, err := DownloadUpdate(context.Background(), DownloadOptions{Check: check, Dir: t.TempDir()}); !errors.Is(err, ErrNoChecksum) {
		t.Fatalf("missing manifest error = %v; want ErrNoChecksum", err)
	}

	// A manifest without an entry for this asset is just as unusable.
	_, check = updateServer(t, updateServerOptions{
		tag:     "v0.2.0",
		asset:   "ZeoKeel-linux-amd64.deb",
		content: content,
		sums:    digestLine(content, "something-else.deb"),
	})
	if _, err := DownloadUpdate(context.Background(), DownloadOptions{Check: check, Dir: t.TempDir()}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("manifest without the asset error = %v; want ErrChecksumMismatch", err)
	}
}

func TestDownloadUpdateRefusesInsecureAssetURLs(t *testing.T) {
	_, check := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-linux-amd64.deb", content: []byte("x"),
		sums: digestLine([]byte("x"), "ZeoKeel-linux-amd64.deb"),
	})
	check.AssetURL = "http://releases.example.invalid/ZeoKeel-linux-amd64.deb"
	client, requests := countingClient()
	_, err := DownloadUpdate(context.Background(), DownloadOptions{Check: check, Dir: t.TempDir(), Client: client})
	if err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Fatalf("plain-HTTP asset error = %v; want a refusal", err)
	}
	if atomic.LoadInt32(requests) != 0 {
		t.Fatalf("the refused URL was requested %d times", *requests)
	}
}

func TestDownloadUpdateEnforcesTheSizeLimit(t *testing.T) {
	content := []byte(strings.Repeat("a", 4096))
	_, check := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-linux-amd64.deb", content: content,
		sums: digestLine(content, "ZeoKeel-linux-amd64.deb"),
	})
	dir := t.TempDir()
	_, err := DownloadUpdate(context.Background(), DownloadOptions{Check: check, Dir: dir, MaxBytes: 1024})
	if !errors.Is(err, ErrAssetTooLarge) {
		t.Fatalf("error = %v; want ErrAssetTooLarge", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging directory kept %v after an oversized download", entries)
	}
}

func TestDownloadUpdateReportsAnHTTPFailure(t *testing.T) {
	_, check := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-linux-amd64.deb", content: []byte("x"),
		sums:        digestLine([]byte("x"), "ZeoKeel-linux-amd64.deb"),
		assetStatus: http.StatusBadGateway,
	})
	_, err := DownloadUpdate(context.Background(), DownloadOptions{Check: check, Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("error = %v; want the HTTP status in the message", err)
	}
}

func TestDownloadUpdateRefusesAnAssetNameThatEscapesTheStagingDirectory(t *testing.T) {
	asset := []byte("payload")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sums.txt" {
			sum := sha256.Sum256(asset)
			_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "  x.deb\n"))
			return
		}
		_, _ = w.Write(asset)
	}))
	t.Cleanup(server.Close)
	for _, name := range []string{"../escape.deb", "nested/escape.deb", `nested\\escape.deb`} {
		check := UpdateCheck{Latest: "0.2.0", AssetName: name, AssetURL: server.URL + "/asset", ChecksumURL: server.URL + "/sums.txt"}
		dir := t.TempDir()
		if _, err := DownloadUpdate(context.Background(), DownloadOptions{Check: check, Dir: dir}); !errors.Is(err, ErrNoUpdateAsset) {
			t.Fatalf("asset name %q error = %v; want ErrNoUpdateAsset", name, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("asset name %q wrote %v", name, entries)
		}
	}
}

func TestDownloadUpdateNeedsAnAsset(t *testing.T) {
	_, err := DownloadUpdate(context.Background(), DownloadOptions{Check: UpdateCheck{Latest: "0.2.0"}})
	if !errors.Is(err, ErrNoUpdateAsset) {
		t.Fatalf("error = %v; want ErrNoUpdateAsset", err)
	}
	// The file name can come from the URL when the release payload omitted it.
	asset := []byte("payload")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/asset.bin":
			_, _ = w.Write(asset)
		case "/sums.txt":
			sum := sha256.Sum256(asset)
			_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "  asset.bin\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	check := UpdateCheck{Latest: "0.2.0", AssetURL: server.URL + "/asset.bin", ChecksumURL: server.URL + "/sums.txt"}
	result, err := DownloadUpdate(context.Background(), DownloadOptions{Check: check, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if result.AssetName != "asset.bin" {
		t.Fatalf("derived asset name = %q; want asset.bin", result.AssetName)
	}
}

func TestParseChecksumManifestAcceptsTheCommonFormats(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	other := strings.Repeat("cd", 32)
	manifest := strings.Join([]string{
		"# a comment",
		digest + "  ZeoKeel-linux-amd64.deb",
		other + " *ZeoKeel-win-x64.exe",
		"SHA256 (ZeoKeel-mac-arm64.dmg) = " + digest,
		digest + "  ./nested/ZeoKeel-linux-arm64.deb",
		"not a digest line",
		"",
	}, "\r\n")
	sums := ParseChecksumManifest([]byte(manifest))
	cases := map[string]string{
		"ZeoKeel-linux-amd64.deb":        digest,
		"ZeoKeel-win-x64.exe":            other,
		"ZeoKeel-mac-arm64.dmg":          digest,
		"nested/ZeoKeel-linux-arm64.deb": digest,
		"ZeoKeel-linux-arm64.deb":        digest,
	}
	for name, want := range cases {
		got, ok := LookupDigest(sums, name)
		if !ok || got != want {
			t.Fatalf("digest for %q = %q (found %v); want %q", name, got, ok, want)
		}
	}
	if _, ok := LookupDigest(sums, "absent.deb"); ok {
		t.Fatal("an absent asset must not resolve to a digest")
	}
}

func TestDownloadStagingDirectoryIsPerVersion(t *testing.T) {
	dir, err := DefaultUpdateDir("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dir, filepath.Join(ProductName, "updates", "0.2.0")) {
		t.Fatalf("staging directory = %q; want <cache>/%s/updates/<version>", dir, ProductName)
	}
	// A version with a path separator cannot escape the staging root.
	escaped, err := DefaultUpdateDir("../evil")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(escaped, "..") {
		t.Fatalf("staging directory = %q; a version must not traverse", escaped)
	}
}

// countingClient counts requests so a refusal can be proven not to happen.
func countingClient() (*http.Client, *int32) {
	var count int32
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		atomic.AddInt32(&count, 1)
		return http.DefaultTransport.RoundTrip(r)
	})}, &count
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The asset URL is checked, but a redirect is where the scheme can be
// downgraded: an HTTPS release host that answers 302 to plain HTTP would hand
// the installer over an unauthenticated channel. The digest cannot vouch for
// that, because the manifest came over the same hop.
func TestDownloadUpdateRefusesAnInsecureRedirect(t *testing.T) {
	_, check := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-linux-amd64.deb", content: []byte("x"),
		sums: digestLine([]byte("x"), "ZeoKeel-linux-amd64.deb"),
	})
	// A loopback redirect that is still plain HTTP is accepted only as a test
	// fixture; the rule under test is that a *non-loopback* HTTP hop is
	// refused. Point the asset at a secure-looking URL and let the client see
	// the redirect chain through the seam instead.
	if err := checkRedirectScheme(&url.URL{Scheme: "https", Host: "github.example"}, &url.URL{Scheme: "http", Host: "cdn.example.invalid"}); err == nil {
		t.Fatal("an HTTP redirect target was accepted")
	}
	if err := checkRedirectScheme(&url.URL{Scheme: "https", Host: "github.example"}, &url.URL{Scheme: "https", Host: "cdn.example.invalid"}); err != nil {
		t.Fatalf("an HTTPS redirect was refused: %v", err)
	}
	// A loopback target stays usable so the local fixtures keep working.
	if err := checkRedirectScheme(&url.URL{Scheme: "https", Host: "github.example"}, &url.URL{Scheme: "http", Host: "127.0.0.1:9"}); err != nil {
		t.Fatalf("a loopback redirect was refused: %v", err)
	}
	_ = check
}

// The digest manifest arrives over the same channel as the asset, so by itself
// it proves only that the two arrived together. A detached signature over the
// manifest lets a build trust the digest; when the build pins a verification
// key, an unverifiable manifest must be refused before anything is staged.
func TestDownloadUpdateRefusesAnUnverifiableManifest(t *testing.T) {
	content := []byte("payload")
	_, check := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-linux-amd64.deb", content: content,
		sums: digestLine(content, "ZeoKeel-linux-amd64.deb"),
	})
	verifier := func(sums []byte) error { return errors.New("signature does not verify") }
	_, err := DownloadUpdate(context.Background(), DownloadOptions{
		Check: check, Dir: t.TempDir(), VerifyManifest: verifier,
	})
	if err == nil {
		t.Fatal("an unverifiable manifest was accepted")
	}
	if !strings.Contains(err.Error(), "signature") {
		t.Fatalf("error = %v; want a signature refusal", err)
	}
}

// A manifest the pinned key accepts proceeds to the normal digest check.
func TestDownloadUpdateProceedsAfterTheManifestVerifies(t *testing.T) {
	content := []byte("payload")
	_, check := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-linux-amd64.deb", content: content,
		sums: digestLine(content, "ZeoKeel-linux-amd64.deb"),
	})
	verified := false
	verifier := func(sums []byte) error {
		verified = true
		if len(sums) == 0 {
			return errors.New("empty manifest")
		}
		return nil
	}
	result, err := DownloadUpdate(context.Background(), DownloadOptions{
		Check: check, Dir: t.TempDir(), VerifyManifest: verifier,
	})
	if err != nil {
		t.Fatalf("verified download failed: %v", err)
	}
	if !verified {
		t.Fatal("the verifier was never consulted")
	}
	if result.SHA256 == "" {
		t.Fatalf("result = %+v", result)
	}
}
