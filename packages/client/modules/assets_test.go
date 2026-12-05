// Port of DSH packages/client/modules/tests/assets.client.spec.ts and
// package-assets.client.spec.ts (the Host asset route; the HTTP carrier half
// is exercised through the webserver resource in apps/cli's integration test).

package modules

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPackageAssetMediaType(t *testing.T) {
	for path, want := range map[string]string{
		"icon.svg": "image/svg+xml", "photo.png": "image/png", "nested/photo.webp": "image/webp",
		"photo.jpg": "image/jpeg", "photo.jpeg": "image/jpeg", "fonts/face.woff2": "font/woff2",
		"fonts/face.woff": "font/woff", "fonts/face.ttf": "font/ttf", "fonts/face.otf": "font/otf",
		"PHOTO.PNG": "image/png", "Icon.SvG": "image/svg+xml", "archive.txt.png": "image/png",
		`nested\photo.png`: "image/png", `C:\assets\photo.webp`: "image/webp",
	} {
		if got := PackageAssetMediaType(path); got != want {
			t.Errorf("%s: %q", path, got)
		}
	}
	for _, path := range []string{"photo", ".png", "nested/.png", "photo.png/readme", `photo.png\readme`, "photo.gif", "photo.png.txt", "photo."} {
		if got := PackageAssetMediaType(path); got != "" {
			t.Errorf("%s: %q", path, got)
		}
	}
}

func TestPackageAssetRevision(t *testing.T) {
	if PackageAssetRevision([]byte("abc")) != "a9993e364706" || PackageAssetRevision(nil) != "da39a3ee5e6b" {
		t.Fatal("revision")
	}
	if PackageAssetRevision([]byte{1}) == PackageAssetRevision([]byte{2}) {
		t.Fatal("revision ignores bytes")
	}
}

func TestPackageAssetRevisionedPath(t *testing.T) {
	for in, want := range map[string]string{
		"photo.png": "photo-a9993e364706.png", "icons/whale@2x.png": "icons/whale@2x-a9993e364706.png",
		"icons/badge.zh.svg": "icons/badge.zh-a9993e364706.svg", "icons.v2/photo": "icons.v2/photo-a9993e364706",
		"icons/.png": "icons/.png-a9993e364706",
	} {
		if got := PackageAssetRevisionedPath(in, "a9993e364706"); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestPackageAssetReference(t *testing.T) {
	if got := PackageAssetReference("@scope/pkg", "icons/a b#?%-a9993e364706.svg"); got != "plugins/@scope/pkg/assets/icons/a%20b%23%3F%25-a9993e364706.svg" {
		t.Fatal(got)
	}
	if got := PackageAssetReference("plain", "whale(2x)!'*-a9993e364706.png"); got != "plugins/plain/assets/whale%282x%29%21%27%2A-a9993e364706.png" {
		t.Fatal(got)
	}
	if PackageAssetExport != "./assets/*" || PackageAssetExportTarget != "./"+PackageAssetFilesEntry+"/*" {
		t.Fatal("export constants")
	}
}

const (
	assetsID   = "@fixture/assets-route"
	noExportID = "@fixture/no-asset-export"
	inactiveID = "@fixture/inactive-assets"
	svg        = "<svg xmlns=\"http://www.w3.org/2000/svg\"/>"
	png        = "\x89PNG\r\n\x1a\n"
	webp       = "RIFF\x00\x00\x00\x00WEBP"
)

func (f *fixture) writeClientPackage(name string, exports map[string]any) string {
	all := map[string]any{".": "./lib/index.js", "./client": "./lib/client.js", "./package.json": "./package.json"}
	for k, v := range exports {
		all[k] = v
	}
	data, _ := json.Marshal(map[string]any{"name": name, "exports": all, "dsh": map[string]any{"client": map[string]any{"platform": "web"}}})
	dir := "dist/packages/" + name
	f.writeFile(dir+"/package.json", string(data))
	f.writeFile(dir+"/lib/client.js", "module.exports = {}\n")
	f.writeFile(dir+"/secret.png", png)
	return dir + "/lib/assets"
}

func assetFixture(t *testing.T) *ClientModuleRegistry {
	f := newFixture()
	assets := f.writeClientPackage(assetsID, map[string]any{"./assets/private/*": nil, "./assets/*": "./lib/assets/*"})
	f.writeFile(assets+"/icon.svg", svg)
	f.writeFile(assets+"/photo.png", png)
	f.writeFile(assets+"/nested/a b.webp", webp)
	f.writeFile(assets+"/whale(2x)!'.png", png)
	f.writeFile(assets+"/notes.txt", "text\n")
	f.writeFile(assets+"/folder.png/inner.png", png)
	f.writeFile(assets+"/private/hidden.png", png)
	// `a#b.png` resolves here because Node reads `#` in the subpath as a fragment.
	f.writeFile(assets+"/a", png)
	f.writeFile(f.writeClientPackage(noExportID, nil)+"/photo.png", png)
	f.writeFile(f.writeClientPackage(inactiveID, map[string]any{"./assets/*": "./lib/assets/*"})+"/photo.png", png)
	return f.mustConstruct(t, assetsID, noExportID)
}

func assetURL(name, emitted string) string { return "/" + PackageAssetReference(name, emitted) }

func readAnswer(t *testing.T, a BundleResponse) string {
	t.Helper()
	if a.File == nil {
		return string(a.Body)
	}
	defer a.File.Close()
	data, err := io.ReadAll(a.File)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAssetRouteStreamsExportedAssets(t *testing.T) {
	r := assetFixture(t)
	icon := r.FetchBundle(http.MethodGet, assetURL(assetsID, "icon.svg"), "")
	want := http.Header{
		"Content-Type": {"image/svg+xml"}, "Cache-Control": {immutableCache}, "Etag": {`"icon.svg"`},
		"X-Content-Type-Options": {"nosniff"}, "Content-Security-Policy": {"script-src 'none'"},
	}
	if icon.Status != 200 || readAnswer(t, icon) != svg || len(icon.Header) != len(want) {
		t.Fatalf("icon %+v", icon)
	}
	for k, v := range want {
		if icon.Header.Get(k) != v[0] {
			t.Fatalf("header %s=%q", k, icon.Header.Get(k))
		}
	}
	photo := r.FetchBundle(http.MethodGet, assetURL(assetsID, "photo.png"), "")
	if photo.Status != 200 || readAnswer(t, photo) != png || photo.Header.Get("Content-Security-Policy") != "" || photo.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("photo %+v", photo)
	}
	nested := r.FetchBundle(http.MethodGet, assetURL(assetsID, "nested/a b.webp"), "")
	if nested.Status != 200 || nested.Header.Get("Etag") != `"nested/a%20b.webp"` || readAnswer(t, nested) != webp {
		t.Fatalf("nested %+v", nested)
	}
	special := r.FetchBundle(http.MethodGet, assetURL(assetsID, "whale(2x)!'.png"), "")
	if special.Status != 200 || special.Header.Get("Etag") != `"whale%282x%29%21%27.png"` || readAnswer(t, special) != png {
		t.Fatalf("special %+v", special)
	}
	if q := r.FetchBundle(http.MethodGet, assetURL(assetsID, "photo.png")+"?rev=anything", ""); readAnswer(t, q) != png {
		t.Fatal("query selected content")
	}
}

func TestAssetRouteHeadAnd405And304(t *testing.T) {
	r := assetFixture(t)
	url := assetURL(assetsID, "icon.svg")
	get := r.FetchBundle(http.MethodGet, url, "")
	readAnswer(t, get)
	head := r.FetchBundle(http.MethodHead, url, "")
	if head.Status != 200 || head.File != nil || head.Body != nil || head.Header.Get("Etag") != get.Header.Get("Etag") {
		t.Fatalf("head %+v", head)
	}
	if r.FetchBundle(http.MethodPost, url, "").Status != 405 {
		t.Fatal("POST")
	}
	notModified := r.FetchBundle(http.MethodGet, url, `"icon.svg"`)
	if notModified.Status != 304 || notModified.File != nil || notModified.Header.Get("Etag") != `"icon.svg"` {
		t.Fatalf("304 %+v", notModified)
	}
	if other := r.FetchBundle(http.MethodGet, url, `"photo.png"`); other.Status != 200 || readAnswer(t, other) != svg {
		t.Fatal("mismatched If-None-Match")
	}
}

func TestAssetRoute404s(t *testing.T) {
	r := assetFixture(t)
	base := "/plugins/" + assetsID + "/assets"
	for name, url := range map[string]string{
		"an excluded export subpath":                base + "/private/hidden.png",
		"a package without the asset export":        "/plugins/" + noExportID + "/assets/photo.png",
		"a missing file":                            base + "/missing.png",
		"`..` leaving the asset prefix":             base + "/../../secret.png",
		"`%2e%2e` leaving the asset prefix":         base + "/%2e%2e/%2e%2e/secret.png",
		"an encoded `..` path":                      base + "/..%2f..%2fsecret.png",
		"an empty asset path":                       base + "/",
		"a malformed percent-escape":                base + "/photo%zz.png",
		"a decoded `%`":                             base + "/100%25.png",
		"a decoded `#` that Node reads as fragment": base + "/a%23b.png",
		"an unsupported extension":                  base + "/notes.txt",
		"a directory":                               base + "/folder.png",
		"an inactive package":                       "/plugins/" + inactiveID + "/assets/photo.png",
	} {
		if a := r.FetchBundle(http.MethodGet, url, ""); a.Status != 404 || a.File != nil || len(a.Header) != 0 {
			t.Errorf("%s: %+v", name, a)
		}
	}
	if !strings.HasPrefix(assetURL(assetsID, "x.png"), "/plugins/") {
		t.Fatal("reference prefix")
	}
}
