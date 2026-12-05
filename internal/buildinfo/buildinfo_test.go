// Go-only test: the release identity comes from the embedded published frontend
// (version + the client build commit the collector extracted), with the
// `-ldflags` overrides winning.

package buildinfo

import (
	"testing"
	"testing/fstest"
)

func TestFrontendReleaseIdentity(t *testing.T) {
	fsys := fstest.MapFS{
		"dist/manifest.json": {Data: []byte(`{"version":"1.2.3","clientCommit":"abc1234"}`)},
	}
	release := FromFrontend(fsys, "dist")
	if release != (Release{Version: "1.2.3", Commit: "abc1234"}) {
		t.Fatalf("release %+v", release)
	}
	// A collected release without the baked commit publishes version only (DSH:
	// `commit === undefined ? { version } : { version, commit }`).
	bare := fstest.MapFS{"dist/manifest.json": {Data: []byte(`{"version":"1.2.3"}`)}}
	if got := FromFrontend(bare, "dist"); got != (Release{Version: "1.2.3"}) {
		t.Fatalf("release without commit %+v", got)
	}
	// No manifest: the client-modules package manifest carries the version.
	fallback := fstest.MapFS{
		"dist/packages/@deepseek-ai/dsh-client-modules/package.json": {Data: []byte(`{"version":"9.9.9"}`)},
	}
	if got := FromFrontend(fallback, "dist"); got.Version != "9.9.9" || got.Commit != "" {
		t.Fatalf("fallback release %+v", got)
	}
	if got := FromFrontend(fstest.MapFS{}, "dist"); got != (Release{}) {
		t.Fatalf("empty release %+v", got)
	}
}

func TestLinkerOverridesWin(t *testing.T) {
	fsys := fstest.MapFS{
		"dist/manifest.json": {Data: []byte(`{"version":"1.2.3","clientCommit":"abc1234"}`)},
	}
	defer func(old Release) { Version, Commit = old.Version, old.Commit }(Release{Version: Version, Commit: Commit})
	Version, Commit = "2.0.0-zk", "deadbee"
	if got, want := FromFrontend(fsys, "dist"), (Release{Version: "2.0.0-zk", Commit: "deadbee"}); got != want {
		t.Fatalf("release %+v, want %+v", got, want)
	}
	Version, Commit = "", ""
	if got, want := FromFrontend(fsys, "dist"), (Release{Version: "1.2.3", Commit: "abc1234"}); got != want {
		t.Fatalf("release %+v, want %+v", got, want)
	}
}
