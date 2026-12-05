// Port of DSH packages/boot/plugin-market/tests/configuration.spec.ts.

package pluginmarket

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	connection "github.com/zeokeel/zeokeel/packages/client/connection"
	settings "github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// marketPatch is tests/fixtures/market.patch.yml.
const marketPatch = `- insert:
    - id: config-editor
      name: cordis:editor
    - id: settings
      name: cordis:settings
    - id: plugin-manager
      name: cordis:manager
    - id: plugin-market
      name: cordis:market
      config:
        indexes:
          - https://first.example/index.json
`

// stubManagerPlugin provides the `pluginManager` reads the market makes,
// with an empty profile.
type stubManagerPlugin struct{}

func (stubManagerPlugin) Name() string { return "manager" }
func (stubManagerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide(ctx, cordis.NewServiceKey[MarketPluginManager]("pluginManager"), MarketPluginManager(&fakeManager{}))
	return err
}

// recordingConnectionPlugin provides the `connection` Fetch route registry,
// recording the routes the market registers.
type recordingConnectionPlugin struct{ conn *fakeConnection }

func (recordingConnectionPlugin) Name() string { return "connection" }
func (p recordingConnectionPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide(ctx, cordis.NewServiceKey[fetchRegistry](connection.ServiceName), fetchRegistry(p.conn))
	return err
}

type profileFixture struct {
	t       *testing.T
	home    string
	profile *appboot.ProfileContext
	rootYML string
	extra   map[string]registry.Factory
	market  func() cordis.Plugin
}

func newProfileFixture(t *testing.T, rootYML string) *profileFixture {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "profiles", "test")
	mustDo(t, appboot.InitProfile(dir, []string{"test-bundle"}))
	bundle := filepath.Join(dir, "node_modules", "test-bundle")
	mustDo(t, os.MkdirAll(bundle, 0o755))
	mustDo(t, os.WriteFile(filepath.Join(home, "package.json"), []byte(`{"name":"test-installation"}`+"\n"), 0o644))
	mustDo(t, os.WriteFile(filepath.Join(bundle, "package.json"), []byte(`{"name":"test-bundle","version":"1.0.0","dsh":{"bundle":{"patch":"cordis.patch.yml"}}}`), 0o644))
	mustDo(t, os.WriteFile(filepath.Join(bundle, "cordis.patch.yml"), []byte(marketPatch), 0o644))
	mustDo(t, os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte(rootYML), 0o644))
	profile := &appboot.ProfileContext{
		Name: "test", StartedBundles: []string{"test-bundle"}, Dir: dir, PatchPath: filepath.Join(dir, appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	mustDo(t, os.WriteFile(profile.PatchPath, []byte(appboot.ProfilePatchTemplate), 0o644))
	return &profileFixture{t: t, home: home, profile: profile, market: func() cordis.Plugin { return &Plugin{} }}
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// start boots the profile.
func (f *profileFixture) start() cordis.Context {
	t := f.t
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Provide(appboot.ProfileContextKey, f.profile); err != nil {
		t.Fatal(err)
	}
	builtins := map[string]registry.Factory{
		"editor":   func() cordis.Plugin { return &configeditor.Plugin{} },
		"settings": func() cordis.Plugin { return &settings.Plugin{} },
		"manager":  func() cordis.Plugin { return stubManagerPlugin{} },
		"market":   f.market,
	}
	for name, factory := range f.extra {
		builtins[name] = factory
	}
	l, _, err := loader.Start(root, loader.Options{BaseDir: f.home, Builtins: builtins})
	mustDo(t, err)
	patches, err := appboot.ReadProfilePatches("test", f.profile, nil)
	mustDo(t, err)
	if _, err := appboot.MountRootInclude(l, filepath.Join(f.profile.Dir, "cordis.yml"), patches); err != nil {
		t.Logf("mount: %v", err)
	}
	root.WhenIdle()
	return root
}

func indexURLs(market *PluginMarket) []string {
	var urls []string
	for _, summary := range market.ListIndexes() {
		urls = append(urls, summary.URL)
	}
	return urls
}

func TestSavesIndexSourcesWithoutRemountingAndRestoresThemAtRestart(t *testing.T) {
	f := newProfileFixture(t, "[]\n")
	root := f.start()
	market, found := cordis.Get(root, Key)
	if !found || market == nil {
		t.Fatal("pluginMarket not mounted")
	}
	equalJSON(t, market.ListIndexes(), `[{"url":"https://first.example/index.json"}]`)
	changes := 0
	if _, err := root.On(ChangedEvent, func([]cordis.Value) cordis.EventResult { changes++; return cordis.Continue() }); err != nil {
		t.Fatal(err)
	}
	sources := []string{"https://second.example/index.json", "http://127.0.0.1:8080/index.json", "git+ssh://git@git.example/plugins/market.git"}
	if err := market.SetIndexes(append([]string{"https://second.example/index.json "}, sources[1:]...)); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if got := indexURLs(market); !reflect.DeepEqual(got, sources) {
		t.Fatalf("urls = %v", got)
	}
	if same, _ := cordis.Get(root, Key); same != market {
		t.Fatal("the market remounted")
	}
	if changes != 1 {
		t.Fatalf("changes = %d", changes)
	}
	written, err := os.ReadFile(f.profile.PatchPath)
	mustDo(t, err)
	if !strings.Contains(string(written), "https://second.example/index.json") {
		t.Fatalf("patch = %s", written)
	}
	mustDo(t, root.DisposeAll())
	restarted, _ := cordis.Get(f.start(), Key)
	if restarted == nil {
		t.Fatal("pluginMarket not mounted after restart")
	}
	if got := indexURLs(restarted); !reflect.DeepEqual(got, sources) {
		t.Fatalf("restored urls = %v", got)
	}
}

func TestReadsAnEntryDetailAndServesItsImagesThroughTheComposedProfile(t *testing.T) {
	commit := strings.Repeat("c", 40)
	raw := "https://raw.githubusercontent.com/o/r/" + commit + "/pkg"
	files := map[string]any{
		"https://first.example/index.json": map[string]any{"format": 1, "title": "Market", "plugins": []any{map[string]any{
			"name": "from-git", "versions": []any{map[string]any{"version": "1.0.0", "publishTimestamp": 1,
				"source": map[string]any{"type": "git", "url": "https://github.com/o/r", "commit": commit, "path": "pkg"}, "engines": map[string]any{"dsh": "*"}}},
		}}},
		raw + "/locale/en.json":        map[string]any{"meta": map[string]any{"detail": "guide/DETAIL.md"}},
		raw + "/locale/zh.json":        map[string]any{"meta": map[string]any{"detail": "guide/DETAIL.zh.md"}},
		raw + "/guide/DETAIL.md":       "# Test entry\n\n![diagram](img/diagram.svg)\n",
		raw + "/guide/DETAIL.zh.md":    "# 测试条目\n",
		raw + "/guide/img/diagram.svg": `<svg xmlns="http://www.w3.org/2000/svg"/>`,
	}
	// The repository is public, so a file missing from the raw host is
	// missing from the repository (publicSite answers its smart HTTP endpoint).
	site := &publicSite{bodies: files}
	conn := &fakeConnection{}
	f := newProfileFixture(t, "- name: cordis:connection\n")
	f.market = func() cordis.Plugin { return &Plugin{transport: site} }
	f.extra = map[string]registry.Factory{"connection": func() cordis.Plugin { return recordingConnectionPlugin{conn: conn} }}
	root := f.start()
	market, _ := cordis.Get(root, Key)
	if market == nil {
		t.Fatal("pluginMarket not mounted")
	}
	detail, err := market.ReadEntryDetail("https://first.example/index.json", "from-git", "1.0.0", "en-US", nil)
	mustDo(t, err)
	matchJSON(t, detail, `{"status":"found","origin":"locale","markdown":"# Test entry\n\n![diagram](img/diagram.svg)\n"}`)
	zh, err := market.ReadEntryDetail("https://first.example/index.json", "from-git", "1.0.0", "zh-CN", nil)
	mustDo(t, err)
	matchJSON(t, zh, `{"origin":"locale","markdown":"# 测试条目\n"}`)
	serve := conn.route(DetailFilePath)
	if serve == nil {
		t.Fatal("no detail-file route")
	}
	image, err := serve(httptest.NewRequest(http.MethodGet, "http://dsh.local"+DetailFilePath+"?document="+detail.Document+"&path=img%2Fdiagram.svg", nil))
	mustDo(t, err)
	body, _ := io.ReadAll(image.Body)
	if image.Status != 200 || image.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(image.Header.Get("Content-Security-Policy"), "sandbox") ||
		!strings.Contains(string(body), "<svg") {
		t.Fatalf("image = %d %v %s", image.Status, image.Header, body)
	}
	escaping, err := serve(httptest.NewRequest(http.MethodGet, "http://dsh.local"+DetailFilePath+"?document="+detail.Document+"&path=..%2F..%2Fpackage.json", nil))
	mustDo(t, err)
	if escaping.Status != 404 {
		t.Fatalf("escaping = %d", escaping.Status)
	}
	mustDo(t, root.DisposeAll())
	if conn.route(DetailFilePath) != nil {
		t.Fatal("route still registered")
	}
}
