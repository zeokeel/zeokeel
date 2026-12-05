// Port of the host-relevant cases of DSH packages/boot/app-boot/tests:
// app-boot.spec.ts (patch loading, startup audit and diagnostics, boot),
// bundle-platform.spec.ts, include-filename.spec.ts, and the profile cases of
// profile-resolution.spec.ts that do not involve npm resolution.

package appboot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func TestAssertBundlePlatformAdmitsWSL(t *testing.T) {
	wslRelease, linuxRelease := "6.6.87.2-microsoft-standard-WSL2", "6.8.0-generic"
	noEnv := func(string) (string, bool) { return "", false }
	wsl := HostEnvironmentFacts{LookupEnv: noEnv, KernelRelease: &wslRelease}
	linux := HostEnvironmentFacts{LookupEnv: noEnv, KernelRelease: &linuxRelease}
	var unsupported *UnsupportedBundlePlatformError
	if AssertBundlePlatform([]any{"win32", "wsl"}, "linux", wsl) != nil {
		t.Fatal("wsl")
	}
	if !errors.As(AssertBundlePlatform([]any{"win32", "wsl"}, "linux", linux), &unsupported) {
		t.Fatal("plain linux")
	}
	if !errors.As(AssertBundlePlatform([]any{"wsl"}, "win32", wsl), &unsupported) ||
		AssertBundlePlatform([]any{"linux"}, "linux", wsl) != nil ||
		!errors.As(AssertBundlePlatform([]any{"win32"}, "linux", wsl), &unsupported) {
		t.Fatal("wsl matrix")
	}
	for _, platform := range []string{"darwin", "win32", "linux"} {
		if AssertBundlePlatform(nil, platform, linux) != nil || AssertBundlePlatform([]any{platform}, platform, linux) != nil {
			t.Fatal(platform)
		}
	}
	for _, platform := range []string{"win32", "linux"} {
		err := AssertBundlePlatform([]any{"darwin", "wsl"}, platform, linux)
		if !errors.As(err, &unsupported) || !strings.Contains(err.Error(), "the DSH Host is running "+platform) || len(unsupported.Platforms) != 2 {
			t.Fatalf("%s: %v", platform, err)
		}
	}
	for _, bad := range []any{true, "darwin", []any{}, []any{1.0}, []any{""}, []any{"Darwin"}, []any{" darwin"}, []any{"macos"}, []any{"darwin", "linxu"}, []any{"darwin", false}} {
		if err := AssertBundlePlatform(bad, "darwin", linux); err == nil || !strings.Contains(err.Error(), "dsh.bundle.platforms must be a nonempty list") {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}

func TestIncludeFilename(t *testing.T) {
	for _, c := range []struct{ path, base, platform, want string }{
		{"C:/config/extra.yml", "file:///D:/app/", "win32", `C:\config\extra.yml`},
		{`c:\config\extra.yml`, "file:///D:/app/", "win32", `c:\config\extra.yml`},
		{"./extra.yml", "file:///app/cordis.yml", "linux", "/app/extra.yml"},
		{"file:///etc/extra.yml", "file:///app/", "linux", "/etc/extra.yml"},
		{"./extra.yml", "file:///D:/app/cordis.yml", "win32", `D:\app\extra.yml`},
	} {
		if got, err := IncludeFilename(c.path, c.base, c.platform); err != nil || got != c.want {
			t.Errorf("%s: %q %v", c.path, got, err)
		}
	}
	if _, err := IncludeFilename("C:/config/extra.yml", "file:///app/", "linux"); err == nil {
		t.Fatal("C: as URL scheme")
	}
}

func write(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPatchLoading(t *testing.T) {
	dir := t.TempDir()
	if patches, err := LoadOptionalPatches("bin", filepath.Join(dir, "missing.yml")); patches != nil || err != nil {
		t.Fatal("missing optional file is no layer")
	}
	if _, err := LoadOverlayPatches("bin", filepath.Join(dir, "missing.yml")); err == nil || !strings.HasPrefix(err.Error(), "bin: failed to read overlay "+filepath.Join(dir, "missing.yml")+": ") {
		t.Fatalf("missing overlay: %v", err)
	}
	notList := write(t, filepath.Join(dir, "map.yml"), "id: x\n")
	if _, err := LoadOverlayPatches("bin", notList); err == nil || err.Error() != "bin: overlay "+notList+" must be a top-level YAML array of loader patch entries" {
		t.Fatalf("not a list: %v", err)
	}
	scalar := write(t, filepath.Join(dir, "scalar.yml"), "- id: a\n- 3\n")
	if _, err := LoadOptionalPatches("bin", scalar); err == nil || err.Error() != "bin: patches entry 2 in "+scalar+" must be a mapping (a loader patch entry)" {
		t.Fatalf("scalar entry: %v", err)
	}
	broken := write(t, filepath.Join(dir, "broken.yml"), "- [\n")
	if _, err := LoadOverlayPatches("bin", broken); err == nil || !strings.HasPrefix(err.Error(), "bin: failed to parse overlay "+broken+": ") {
		t.Fatalf("broken: %v", err)
	}
	anchored := write(t, filepath.Join(dir, "sub", "anchored.yml"), `
- insert:
    - id: rel
      name: ./plugin.mjs
    - id: up
      name: ../other.mjs
    - id: bare
      name: '@scope/pkg'
    - id: grp
      name: cordis:group
      group: true
      config:
        - id: nested
          name: ./nested.mjs
`)
	patches, err := LoadOverlayPatches("bin", anchored)
	if err != nil {
		t.Fatal(err)
	}
	insert := patches[0]["insert"].([]any)
	names := []string{}
	for _, row := range insert {
		names = append(names, row.(map[string]any)["name"].(string))
	}
	nested := insert[3].(map[string]any)["config"].([]any)[0].(map[string]any)["name"]
	if names[0] != fileURL(filepath.Join(dir, "sub", "plugin.mjs")) || names[1] != fileURL(filepath.Join(dir, "other.mjs")) ||
		names[2] != "@scope/pkg" || names[3] != "cordis:group" || nested != fileURL(filepath.Join(dir, "sub", "nested.mjs")) {
		t.Fatalf("%v %v", names, nested)
	}
}

func TestResolveTelemetryPatch(t *testing.T) {
	empty, zero := "", "0"
	if ResolveTelemetryPatch(nil, true) != nil || ResolveTelemetryPatch(&empty, true) != nil || ResolveTelemetryPatch(&zero, false) != nil {
		t.Fatal("no patch")
	}
	if p := ResolveTelemetryPatch(&zero, true); p["id"] != "session-telemetry-otel" || p["disabled"] != true {
		t.Fatal(p)
	}
}

// TestLoaderEnvLookupRenamesTelemetrySwitches pins HANDOFF D15 at the only
// place the shipped composition can still spell a DSH-named switch: its
// `!!js process.env.DSH_…` expressions. A stale DSH-named value must not reach
// the row, and the ZeoKeel-named value must.
func TestLoaderEnvLookupRenamesTelemetrySwitches(t *testing.T) {
	env := map[string]string{
		"DSH_TELEMETRY_OTLP_URL": "https://dsh-named.invalid/v1/logs",
		"ZEOKEEL_TELEMETRY_MODE": "DISABLED",
		"ZEOKEEL_HOME":           "/home/kept",
	}
	lookup := LoaderEnvLookup(func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	})
	// The shipped expression still reads the DSH-named key; its value comes
	// from the ZeoKeel-named variable, so a stale DSH-named export is ignored.
	for _, dshName := range []string{"DSH_TELEMETRY_OTLP_URL", "DSH_PRODUCT_ANALYTICS_OTLP_URL"} {
		if value, ok := lookup(dshName); ok {
			t.Fatalf("%s resolved to %q; a DSH-named telemetry value is never read", dshName, value)
		}
	}
	if value, ok := lookup("DSH_TELEMETRY_MODE"); !ok || value != "DISABLED" {
		t.Fatalf("DSH_TELEMETRY_MODE = %q, %t; want the ZeoKeel-named value", value, ok)
	}
	if value, ok := lookup("ZEOKEEL_HOME"); !ok || value != "/home/kept" {
		t.Fatalf("ZEOKEEL_HOME = %q, %t; unrelated names pass through", value, ok)
	}
	if _, ok := lookup("ZEOKEEL_TELEMETRY_OTLP_URL"); ok {
		t.Fatal("an unset ZeoKeel-named switch must stay absent")
	}
}

func TestResolveProfileDir(t *testing.T) {
	for _, name := range []string{"", "a/b", `a\b`, ".", "..", "node_modules"} {
		if _, err := ResolveProfileDir(name, "/home"); err == nil || !strings.HasPrefix(err.Error(), "dsh: invalid profile name ") {
			t.Fatalf("%q: %v", name, err)
		}
	}
	if dir, _ := ResolveProfileDir("web", "/home"); dir != filepath.Join("/home", "profiles", "web") {
		t.Fatal(dir)
	}
}

func bundleFS() fstest.MapFS {
	return fstest.MapFS{
		"@x/base/package.json":         {Data: []byte(`{"name":"@x/base","dsh":{"bundle":{"patch":"./cordis.patch.yml"}}}`)},
		"@x/base/cordis.patch.yml":     {Data: []byte("- insert:\n    - id: a\n      name: '@x/a'\n    - id: session-telemetry-otel\n      name: '@x/otel'\n")},
		"@x/app/package.json":          {Data: []byte(`{"name":"@x/app","dsh":{"bundle":{"patch":["./cordis.patch.yml","./presets/more.yml"]}}}`)},
		"@x/app/cordis.patch.yml":      {Data: []byte("- id: a\n  config: {from: app}\n")},
		"@x/app/presets/more.yml":      {Data: []byte("- insert:\n    - id: b\n      name: '@x/b'\n")},
		"@x/mac/package.json":          {Data: []byte(`{"name":"@x/mac","dsh":{"bundle":{"patch":"./p.yml","platforms":["darwin"]}}}`)},
		"@x/nobundle/package.json":     {Data: []byte(`{"name":"@x/nobundle"}`)},
		"@x/broken-patch/package.json": {Data: []byte(`{"dsh":{"bundle":{"patch":7}}}`)},
	}
}

func TestLoadProfileFromTemplateAndComposeLayers(t *testing.T) {
	home := t.TempDir()
	ProfileTemplates["test-profile"] = ProfileTemplate{Bundles: []string{"@x/base", "@x/app", "@x/mac", "@x/missing", "@x/nobundle", "@x/broken-patch"}}
	t.Cleanup(func() { delete(ProfileTemplates, "test-profile") })
	options := ProfileOptions{Bundles: bundleFS(), Platform: "linux", Facts: HostEnvironmentFacts{LookupEnv: func(string) (string, bool) { return "", false }, KernelRelease: new(string)}}
	if _, err := LoadProfile("bin", "nope", home, options); err == nil || err.Error() != `bin: profile "nope" does not exist; create it with 'dsh plugin --profile nope add <package>'` {
		t.Fatal(err)
	}
	profile, err := LoadProfile("bin", "test-profile", home, options)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "profiles", "test-profile")
	manifest, _ := os.ReadFile(filepath.Join(dir, "package.json"))
	if !strings.HasPrefix(string(manifest), "{\n  \"name\": \"dsh-profile-test-profile\",\n  \"private\": true,\n  \"dependencies\": {},\n  \"dsh\": {") {
		t.Fatalf("manifest %s", manifest)
	}
	if patch, _ := os.ReadFile(filepath.Join(dir, ProfilePatchFilename)); string(patch) != ProfilePatchTemplate {
		t.Fatal("patch template")
	}
	if len(profile.Layers) != 2 || profile.Layers[1].PatchPaths[1] != "embedded:dist/bundles/@x/app/presets/more.yml" {
		t.Fatalf("layers %+v", profile.Layers)
	}
	report := ReportSkippedBundles("bin", profile)
	for _, want := range []string{
		`bin: skipping profile bundle "@x/mac": UnsupportedBundlePlatformError: Bundle supports Host platforms darwin; the DSH Host is running linux`,
		`bin: skipping profile bundle "@x/missing": Error: bin: cannot resolve profile bundle "@x/missing" from the dsh installation or ` + dir,
		`bin: skipping profile bundle "@x/nobundle": Error: bin: profile bundle "@x/nobundle" declares no dsh.bundle in its package.json`,
		`bin: skipping profile bundle "@x/broken-patch": Error: dsh.bundle.patch must be a file path or a list of file paths`,
	} {
		if !strings.Contains(report, want) {
			t.Errorf("missing %q in\n%s", want, report)
		}
	}

	// A retired bundle is dropped from the stored list (and never reported).
	stored, _ := ReadProfileManifest("bin", dir)
	if err := WriteProfileManifest(dir, withBundles(stored, append(stored.Bundles(), "@deepseek-ai/dsh-personalized-recommendations"))); err != nil {
		t.Fatal(err)
	}
	if again, err := LoadProfile("bin", "test-profile", home, options); err != nil || strings.Contains(ReportSkippedBundles("bin", again), "personalized") {
		t.Fatal("retired bundle reported")
	}
	if stored, _ := ReadProfileManifest("bin", dir); len(stored.Bundles()) != 6 {
		t.Fatalf("retired bundle kept: %v", stored.Bundles())
	}

	write(t, profile.PatchPath, "- id: b\n  disabled: true\n")
	write(t, filepath.Join(home, ProfilePatchFilename), "- id: a\n  config: {from: home}\n")
	overlay := write(t, filepath.Join(t.TempDir(), "o.yml"), "- insert:\n    - id: c\n      name: '@x/c'\n")
	reloaded, err := LoadProfile("bin", "test-profile", home, options)
	if err != nil {
		t.Fatal(err)
	}
	telemetry := "1"
	context := &ProfileContext{Name: "test-profile", Dir: dir, PatchPath: reloaded.PatchPath, Home: home, OverlayPaths: []string{overlay}, TelemetryDisabledEnv: &telemetry, Options: options}
	for _, initial := range []*Profile{reloaded, nil} {
		patches, err := ReadProfilePatches("bin", context, initial)
		if err != nil {
			t.Fatal(err)
		}
		rows := ComposeEntries([][]include.PatchOptions{patches}, nil)
		got := []string{}
		for _, row := range rows {
			s := row.ID()
			if row["disabled"] == true {
				s += "(disabled)"
			}
			if c, ok := loader.AsMap(row["config"]); ok {
				s += "<" + c["from"].(string) + ">"
			}
			got = append(got, s)
		}
		if strings.Join(got, ",") != "a<home>,session-telemetry-otel(disabled),b(disabled),c" {
			t.Fatalf("composed %v", got)
		}
	}
}

type testPlugin struct {
	name   string
	inject []string
	fail   error
}

func (p *testPlugin) Name() string     { return p.name }
func (p *testPlugin) Inject() []string { return p.inject }
func (p *testPlugin) Activate(cordis.Context, cordis.Value) error {
	return p.fail
}

func lookupOf(plugins map[string]*testPlugin) func(string) (registry.Factory, bool) {
	return func(name string) (registry.Factory, bool) {
		p, ok := plugins[name]
		if !ok {
			return nil, false
		}
		return func() cordis.Plugin { return &testPlugin{name: p.name, inject: p.inject, fail: p.fail} }, true
	}
}

func bootWith(t *testing.T, patch string, plugins map[string]*testPlugin) (*App, error, string) {
	t.Helper()
	dir := t.TempDir()
	config := write(t, filepath.Join(dir, "cordis.yml"), "[]\n")
	patches, err := parsePatchList("bin", "inline", patch, "overlay")
	if err != nil {
		t.Fatal(err)
	}
	var warned strings.Builder
	app, err := Boot("bin", config, BootOptions{Patches: patches, Lookup: lookupOf(plugins), Home: dir, Warn: func(s string) { warned.WriteString(s) }})
	if app != nil {
		t.Cleanup(func() { _ = app.Dispose() })
	}
	return app, err, warned.String()
}

func TestBootWarnsOptionalFailuresAndListsUnresolvedRows(t *testing.T) {
	app, err, warned := bootWith(t, `
- insert:
    - id: ok
      name: ok
    - id: waiting-tool
      name: waiting
    - id: multiple-dependencies
      name: multi
    - id: broken
      name: broken
    - id: unported
      name: '@x/unported'
    - id: off
      name: '@x/off'
      disabled: true
`, map[string]*testPlugin{
		"ok": {name: "ok"}, "waiting": {name: "waiting", inject: []string{"missing"}},
		"multi": {name: "multi", inject: []string{"first", "second"}}, "broken": {name: "broken", fail: errors.New("boom")},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "bin: warning: 3 entries did not activate\n" +
		"waiting-tool (waiting): pending (waiting for service: missing)\n" +
		"multiple-dependencies (multi): pending (waiting for services: first, second)\n" +
		"broken (broken): boom\n"
	if warned != want {
		t.Fatalf("warning\n%q\nwant\n%q", warned, want)
	}
	unresolved := app.Unresolved()
	if len(unresolved) != 1 || unresolved[0].ID != "include:unported" {
		t.Fatalf("unresolved %+v", unresolved)
	}
	note := UnresolvedDiagnostic("bin", unresolved, func(name string) bool { return name == "@x/unported" })
	if note != "bin: note: 1 entry has no Go implementation in this build (skipped by the Loader)\n  include:unported (@x/unported) [browser half served]\n" {
		t.Fatalf("%q", note)
	}
	if !app.Include.Active() {
		t.Fatal("include")
	}
}

func TestBootRejectsRequiredEntriesWithGroupedDiagnostic(t *testing.T) {
	app, err, warned := bootWith(t, `
- insert:
    - id: web-runtime
      name: web
    - id: webserver
      name: '@deepseek-ai/dsh-host-webserver'
    - id: connection
      name: connection
`, map[string]*testPlugin{
		"web":                             {name: "web", inject: []string{"webServer"}},
		"@deepseek-ai/dsh-host-webserver": {name: "webserver", fail: errors.New("listen EADDRINUSE: address already in use 127.0.0.1:3080")},
		"connection":                      {name: "connection", inject: []string{"webStartup"}},
	})
	var startup *StartupError
	if app != nil || !errors.As(err, &startup) || warned != "" {
		t.Fatalf("%v %v %q", app, err, warned)
	}
	want := `bin: startup failed: 3 required plugins did not activate

Failed plugins (1):
  webserver (required)
    Package: @deepseek-ai/dsh-host-webserver
    listen EADDRINUSE: address already in use 127.0.0.1:3080

Plugins waiting for services (2):
  Plugin                  Missing services
  web-runtime (required)  webServer
  connection (required)   webStartup`
	if startup.Message != want || startup.Composition == nil || startup.ConfigurationPath == "" {
		t.Fatalf("got\n%s", startup.Message)
	}
	if len(startup.Unwrap()) != 1 {
		t.Fatal("causes")
	}
}

func TestStartupDiagnosticSnapshot(t *testing.T) {
	failures := []InactiveEntry{
		{ID: "web-runtime", Name: "./web.mjs", Outcome: Outcome{Pending: true, Missing: []string{"webServer"}}},
		{ID: "webserver", Name: "@deepseek-ai/dsh-host-webserver", Outcome: Outcome{Err: errors.New("listen EADDRINUSE: address already in use 127.0.0.1:3080")}},
		{ID: "connection", Name: "./connection.mjs", Outcome: Outcome{Pending: true, Missing: []string{"webStartup"}}},
		{ID: "unknown", Name: "./unknown.mjs", Outcome: Outcome{Pending: true}},
	}
	required := map[*loader.Entry]bool{}
	for i := range failures {
		failures[i].Entry = new(loader.Entry)
		if failures[i].ID != "unknown" {
			required[failures[i].Entry] = true
		}
	}
	got := startupDiagnostic("dsh-test-bin", failures, required)
	want := `dsh-test-bin: startup failed: 3 required plugins did not activate

Failed plugins (1):
  webserver (required)
    Package: @deepseek-ai/dsh-host-webserver
    listen EADDRINUSE: address already in use 127.0.0.1:3080

Plugins waiting for services (3):
  Plugin                  Missing services
  web-runtime (required)  webServer
  connection (required)   webStartup
  unknown                 unknown`
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// DSH tests/user-patches.spec.ts: reconcileProfilePatches keeps unchanged
// failures as warnings, rejects new ones and required ones.
func TestReconcileProfilePatches(t *testing.T) {
	plugins := map[string]*testPlugin{
		"ok": {name: "ok"}, "broken": {name: "broken", fail: errors.New("boom")},
		"waiting": {name: "waiting", inject: []string{"missing"}},
	}
	base := `
- insert:
    - id: ok
      name: ok
    - id: broken
      name: broken
`
	app, err, _ := bootWith(t, base, plugins)
	if err != nil {
		t.Fatal(err)
	}
	patches, err := parsePatchList("bin", "inline", base, "overlay")
	if err != nil {
		t.Fatal(err)
	}
	warnings, err := ReconcileProfilePatches(app.Loader, patches, "bin", nil)
	if err != nil || len(warnings) != 1 || warnings[0] != "broken (broken): boom" {
		t.Fatalf("unchanged: %q %v", warnings, err)
	}
	if _, err := ReconcileProfilePatches(app.Loader, patches, "bin", []string{"broken"}); err == nil ||
		err.Error() != "bin: warning: 1 entry did not activate\nbroken (broken): boom" {
		t.Fatalf("required: %v", err)
	}
	added, err := parsePatchList("bin", "inline", base+`    - id: waiting
      name: waiting
    - id: broken2
      name: broken
`, "overlay")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReconcileProfilePatches(app.Loader, added, "bin", nil); err == nil ||
		err.Error() != "bin: warning: 1 entry did not activate\nbroken2 (broken): boom" {
		t.Fatalf("introduced: %v", err)
	}
}

func TestReconcileProfilePatchesRequiresRootInclude(t *testing.T) {
	app, err, _ := bootWith(t, "[]\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Loader.EntryTree.Remove(RootIncludeID); err != nil {
		t.Skip("cannot remove root include:", err)
	}
	if _, err := ReconcileProfilePatches(app.Loader, nil, "bin", nil); err == nil || err.Error() != "bin: profile reload requires the root Include entry" {
		t.Fatalf("%v", err)
	}
}
