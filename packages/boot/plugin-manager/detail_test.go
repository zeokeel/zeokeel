// Port of DSH packages/boot/plugin-manager/tests/bundle-detail.spec.ts
// (selected cases) over a real profile bundle directory: the `meta.detail`
// document, the README fallback, and the image route beside a document.

package pluginmanager

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
)

// writeBundleFile writes one file into a bundle package of the fixture.
func writeBundleFile(t *testing.T, profileDir, bundle, rel string, content []byte) {
	t.Helper()
	target := filepath.Join(profileDir, "node_modules", bundle, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

// detailLocale writes one bundle's locale file naming a detail document.
func detailLocale(t *testing.T, profileDir, bundle, language, detail string) {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"meta": map[string]any{"detail": detail}})
	if err != nil {
		t.Fatal(err)
	}
	writeBundleFile(t, profileDir, bundle, "locale/"+language+".json", encoded)
}

func TestReadBundleDetailServesTheLocaleDetailDocument(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	detailLocale(t, f.profile.Dir, "extra", "en", "docs/guide.md")
	writeBundleFile(t, f.profile.Dir, "extra", "docs/guide.md", []byte("# Guide\n\nLong description.\n"))
	document, err := f.manager.ReadBundleDetail("extra", "en", nil)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if document.Status != "found" || document.Origin != "locale" ||
		document.Path != "docs/guide.md" || document.Markdown != "# Guide\n\nLong description.\n" {
		t.Fatalf("document = %+v", document)
	}
	// A language without a document falls back through its chain to English.
	zh, err := f.manager.ReadBundleDetail("extra", "zh-CN", nil)
	if err != nil || zh.Status != "found" || zh.Path != "docs/guide.md" {
		t.Fatalf("zh document = %+v err = %v", zh, err)
	}
}

func TestReadBundleDetailFallsBackToTheReadme(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	writeBundleFile(t, f.profile.Dir, "extra", "README.md", []byte("# Readme\n"))
	document, err := f.manager.ReadBundleDetail("extra", "en", nil)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if document.Status != "found" || document.Origin != "readme" ||
		document.Path != "README.md" || document.Markdown != "# Readme\n" {
		t.Fatalf("document = %+v", document)
	}
}

func TestReadBundleDetailRefusesUnknownBundlesAndLanguages(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	if _, err := f.manager.ReadBundleDetail("absent", "en", nil); remoteErrorCode(err) != "plugin-manager/unknown-bundle" {
		t.Fatalf("unknown bundle error = %v", err)
	}
	if _, err := f.manager.ReadBundleDetail("extra", "not a language", nil); remoteErrorCode(err) != "plugin-manager/invalid-language" {
		t.Fatalf("language error = %v", err)
	}
}

func TestReadBundleDetailReportsAnInvalidDetailFile(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	detailLocale(t, f.profile.Dir, "extra", "en", "docs/missing.md")
	if _, err := f.manager.ReadBundleDetail("extra", "en", nil); remoteErrorCode(err) != "plugin-manager/detail-unavailable" {
		t.Fatalf("detail error = %v", err)
	}
}

// detailRequest builds one image-route request.
func detailRequest(t *testing.T, query string) *http.Request {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, "http://host"+DetailFilePath+"?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestDetailFileRouteServesImagesBesideADocument(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	detailLocale(t, f.profile.Dir, "extra", "en", "docs/guide.md")
	writeBundleFile(t, f.profile.Dir, "extra", "docs/guide.md", []byte("![p](img/a.png)\n"))
	writeBundleFile(t, f.profile.Dir, "extra", "docs/img/a.png", pngBytesForDetail)
	response, err := f.manager.serveDetailFile(detailRequest(t,
		"bundle=extra&document=docs/guide.md&path=img/a.png"))
	if err != nil {
		t.Fatalf("route: %v", err)
	}
	if response.Status != http.StatusOK {
		t.Fatalf("status = %d", response.Status)
	}
	if got := response.Header.Get("Content-Type"); got != "image/png" {
		t.Fatalf("content-type = %q", got)
	}
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache-control = %q", got)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != len(pngBytesForDetail) {
		t.Fatalf("body = %q", body)
	}
}

func TestDetailFileRouteRefusesMalformedAndEscapingRequests(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	detailLocale(t, f.profile.Dir, "extra", "en", "docs/guide.md")
	writeBundleFile(t, f.profile.Dir, "extra", "docs/guide.md", []byte("intro\n"))
	writeBundleFile(t, f.profile.Dir, "extra", "docs/img/a.png", pngBytesForDetail)
	cases := map[string]struct {
		query  string
		status int
	}{
		"missing parameters": {"bundle=extra", http.StatusBadRequest},
		"unknown bundle":     {"bundle=absent&document=docs/guide.md&path=img/a.png", http.StatusNotFound},
		"outside the bundle": {"bundle=extra&document=docs/guide.md&path=../../package.json", http.StatusNotFound},
		"unsupported type":   {"bundle=extra&document=docs/guide.md&path=docs/guide.md", http.StatusNotFound},
		"missing image":      {"bundle=extra&document=docs/guide.md&path=img/missing.png", http.StatusNotFound},
	}
	for label, want := range cases {
		response, err := f.manager.serveDetailFile(detailRequest(t, want.query))
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if response.Status != want.status {
			t.Fatalf("%s: status = %d, want %d", label, response.Status, want.status)
		}
	}
}

// pngBytesForDetail is a minimal PNG payload for the image route.
var pngBytesForDetail = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4}

// TestBundleFilesReadsOnlyAPublishedOfferedVersion ports the local half of
// bundle-detail.spec.ts "shows no document for an offered bundle without a
// published version": an offered bundle whose install target names no exact
// version has no files (so the caller answers `none`), while one at a
// published version is read from the npm file CDNs — a read this build never
// performs, which fails the way an unreachable CDN does.
func TestBundleFilesReadsOnlyAPublishedOfferedVersion(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	unpublished := BundleInfo{
		Name: "offered", Official: true, Availability: AvailabilityMissing,
		InstallTarget: &InstallTarget{Spec: "link:../x", Version: "link:../x"},
	}
	files, err := f.manager.bundleFiles(unpublished)
	if err != nil || files != nil {
		t.Fatalf("unpublished offered bundle = %v, %v", files, err)
	}
	published := BundleInfo{
		Name: "offered", Official: true, Availability: AvailabilityMissing,
		InstallTarget: &InstallTarget{Spec: "offered@1.2.3", Version: "1.2.3"},
	}
	_, err = f.manager.bundleFiles(published)
	if err == nil {
		t.Fatal("an offered bundle at a published version was read without a file CDN")
	}
	failure, ok := plugindetail.AsDetailFailure(err)
	if !ok || failure.Reason != plugindetail.ReasonNetwork {
		t.Fatalf("offered bundle failure = %+v", err)
	}
	// ReadBundleDetail maps that failure the way DSH's `remoteFailure` does:
	// the client reads `plugin-manager/detail-unavailable` with the reason,
	// never a generic internal error.
	remote := gateway.RemoteErrorOf(detailFailure(err))
	if remote == nil || remote.Code != "plugin-manager/detail-unavailable" ||
		remote.Details["reason"] != string(plugindetail.ReasonNetwork) {
		t.Fatalf("mapped offered-bundle failure = %+v", detailFailure(err))
	}
}

// TestBundleFilesReportsAListedBundleWhoseDirectoryIsGone ports
// bundle-detail.spec.ts "reports a listed bundle whose directory is gone": the
// listing named the bundle, but its directory can no longer be resolved, so
// the read is `plugin-manager/unknown-bundle` naming it.
func TestBundleFilesReportsAListedBundleWhoseDirectoryIsGone(t *testing.T) {
	f := newManagerFixture(t, fixtureOptions{})
	_, err := f.manager.bundleFiles(BundleInfo{
		Name: "vanished", Availability: AvailabilityProfile, Installed: true, Removable: true,
	})
	failure := gateway.RemoteErrorOf(err)
	if failure == nil || failure.Code != "plugin-manager/unknown-bundle" ||
		failure.Details["name"] != "vanished" {
		t.Fatalf("vanished bundle = %+v", err)
	}
}
