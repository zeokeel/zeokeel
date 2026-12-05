// GitHub Releases update check (HANDOFF D16) for the shell: version ordering,
// platform asset selection, and the HTTPS-only, injectable transport.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0", "0.1.0", 0},
		{"v0.1.0", "0.1.0", 0},
		{"0.2.0", "0.1.9", 1},
		{"0.1.9", "0.2.0", -1},
		{"1.0", "1.0.1", -1},
		{"1.0.0", "1.0", 0},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0", "1.0.0-rc.1", 1},
		{"1.0.0-rc.2", "1.0.0-rc.10", -1},
		{"1.0.0-beta", "1.0.0-alpha", 1},
		{"10.0.0", "9.9.9", 1},
	}
	for _, testCase := range cases {
		got := CompareVersions(testCase.a, testCase.b)
		switch {
		case testCase.want < 0 && got >= 0, testCase.want > 0 && got <= 0, testCase.want == 0 && got != 0:
			t.Fatalf("CompareVersions(%q, %q) = %d; want sign %d", testCase.a, testCase.b, got, testCase.want)
		}
	}
}

func TestSelectAssetsPicksThePlatformDownload(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "ZeoKeel-linux-amd64.AppImage"},
		{Name: "ZeoKeel-linux-amd64.deb"},
		{Name: "ZeoKeel-mac-arm64.dmg"},
		{Name: "ZeoKeel-win-x64.exe"},
		{Name: "SHA256SUMS.txt"},
	}
	cases := []struct {
		goos, goarch string
		want         string
	}{
		{"linux", "amd64", "ZeoKeel-linux-amd64.AppImage"},
		{"darwin", "arm64", "ZeoKeel-mac-arm64.dmg"},
		{"windows", "amd64", "ZeoKeel-win-x64.exe"},
	}
	for _, testCase := range cases {
		asset, checksum := SelectAssets(assets, testCase.goos, testCase.goarch)
		if asset == nil || asset.Name != testCase.want {
			t.Fatalf("SelectAssets(%s/%s) = %+v; want %q", testCase.goos, testCase.goarch, asset, testCase.want)
		}
		if checksum == nil || checksum.Name != "SHA256SUMS.txt" {
			t.Fatalf("checksum for %s/%s = %+v; want the digest manifest", testCase.goos, testCase.goarch, checksum)
		}
	}
	if asset, _ := SelectAssets(assets, "plan9", "mips"); asset != nil {
		t.Fatalf("SelectAssets on an unsupported platform = %+v; want none", asset)
	}
}

// releaseServer serves one release payload at the GitHub path.
func releaseServer(t *testing.T, status int, release Release) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/zeokeel/zeokeel/releases/latest" {
			http.NotFound(w, r)
			return
		}
		if agent := r.Header.Get("User-Agent"); agent == "" {
			t.Errorf("request carried no User-Agent")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			if err := json.NewEncoder(w).Encode(release); err != nil {
				t.Errorf("encode: %v", err)
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestCheckForUpdateReportsANewerRelease(t *testing.T) {
	server := releaseServer(t, http.StatusOK, Release{
		TagName: "v0.2.0", Name: "ZeoKeel 0.2.0", Body: "notes",
		HTMLURL: "https://github.com/zeokeel/zeokeel/releases/tag/v0.2.0",
		Assets: []ReleaseAsset{
			{Name: "ZeoKeel-linux-amd64.AppImage", BrowserDownloadURL: "https://example.invalid/appimage"},
			{Name: "ZeoKeel-linux-amd64.AppImage.sha256", BrowserDownloadURL: "https://example.invalid/appimage.sha256"},
		},
	})
	check, err := CheckForUpdate(context.Background(), UpdateOptions{
		APIBase: server.URL, Current: "0.1.0", GOOS: "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !check.Available || check.Latest != "0.2.0" || check.Current != "0.1.0" {
		t.Fatalf("check = %+v; want the newer release", check)
	}
	if check.AssetURL != "https://example.invalid/appimage" || check.ChecksumURL != "https://example.invalid/appimage.sha256" {
		t.Fatalf("check = %+v; want the platform asset and its digest", check)
	}
	if check.ReleaseURL == "" || check.Notes != "notes" {
		t.Fatalf("check = %+v; want the release page and notes", check)
	}
}

func TestCheckForUpdateIgnoresEqualAndOlderReleases(t *testing.T) {
	for _, tag := range []string{"v0.1.0", "v0.0.9"} {
		server := releaseServer(t, http.StatusOK, Release{TagName: tag})
		check, err := CheckForUpdate(context.Background(), UpdateOptions{APIBase: server.URL, Current: "0.1.0"})
		if err != nil {
			t.Fatal(err)
		}
		if check.Available {
			t.Fatalf("%s reported available against 0.1.0", tag)
		}
	}
}

func TestCheckForUpdateRejectsUnusableSources(t *testing.T) {
	notFound := releaseServer(t, http.StatusNotFound, Release{})
	if _, err := CheckForUpdate(context.Background(), UpdateOptions{APIBase: notFound.URL}); !errors.Is(err, ErrNoUpdateSource) {
		t.Fatalf("404 error = %v; want ErrNoUpdateSource", err)
	}

	prerelease := releaseServer(t, http.StatusOK, Release{TagName: "v0.2.0", Prerelease: true})
	if _, err := CheckForUpdate(context.Background(), UpdateOptions{APIBase: prerelease.URL}); err == nil {
		t.Fatal("a pre-release must not be offered as an update")
	}

	if _, err := CheckForUpdate(context.Background(), UpdateOptions{APIBase: "http://releases.example.invalid"}); err == nil {
		t.Fatal("a non-HTTPS API root must be refused")
	}
}

func TestTheUpdateSourceIsGitHubReleases(t *testing.T) {
	if DefaultUpdateAPI != "https://api.github.com" || UpdateOwner != "zeokeel" || UpdateRepo != "zeokeel" {
		t.Fatalf("update source = %s %s/%s; HANDOFF D16 requires GitHub Releases", DefaultUpdateAPI, UpdateOwner, UpdateRepo)
	}
}
