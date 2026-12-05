// End-to-end test (Go-only, no DSH counterpart): the plugin manager over the
// real gateway — webserver, credentials-local, client-connection,
// authentication-token, the typert registry, api-gateway, a Loader with the
// profile's composed rows, and this plugin — driven over real HTTP.

package pluginmanager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	boothmr "github.com/zeokeel/zeokeel/packages/boot/hmr"
	officialbundles "github.com/zeokeel/zeokeel/packages/util/official-bundles"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/timer"
)

// bootstrap mounts the profile context and the Loader with the profile's
// composed rows, then mounts the root Include — the host setup the launcher
// performs before any row activates.
type bootstrap struct {
	profile *appboot.ProfileContext
	loader  **loader.Loader
	// hmr mounts the host HMR row after the Loader (the launcher's composition
	// for a profile that lists it), so a saved change applies live.
	hmr bool
}

func (b *bootstrap) Name() string { return "bootstrap" }

func (b *bootstrap) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Provide(appboot.ProfileContextKey, b.profile); err != nil {
		return err
	}
	l, _, err := loader.Start(ctx, loader.Options{
		BaseDir: b.profile.Dir,
		Lookup:  registry.Lookup,
		Builtins: map[string]registry.Factory{
			"manager": func() cordis.Plugin { return &quietPlugin{name: "manager"} },
			"probe":   func() cordis.Plugin { return &quietPlugin{name: "probe"} },
		},
	})
	if err != nil {
		return err
	}
	*b.loader = l
	if b.hmr {
		if _, err := ctx.Provide(cmdline.AppReadyKey, cmdline.AppReady(&readySignal{})); err != nil {
			return err
		}
		if _, err := ctx.Plugin(timer.Plugin{}, nil); err != nil {
			return err
		}
		if _, err := ctx.Plugin(&boothmr.Plugin{}, nil); err != nil {
			return err
		}
	}
	patches, err := appboot.ReadProfilePatches(binName, b.profile, nil)
	if err != nil {
		return err
	}
	if _, err := appboot.MountRootInclude(l, filepath.Join(b.profile.Dir, "cordis.yml"), patches); err != nil {
		return err
	}
	return nil
}

// bootProfile composes a real profile directory, the root Include with its rows
// and the plugin manager over the real gateway; withHMR also mounts the host
// HMR row, as a launcher composition that lists it does.
func bootProfile(t *testing.T, withHMR bool) (*gatewaytest.Host, *loader.Loader) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "profile")
	mustPath(t, loadProfileFixture(dir, home))
	officialbundles.ProtectedPlugins[managerModule] = true
	t.Cleanup(func() { delete(officialbundles.ProtectedPlugins, managerModule) })
	profile := &appboot.ProfileContext{
		Name: "test", Dir: dir, PatchPath: filepath.Join(dir, appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home,
		StartedBundles: []string{"core", "extra"}, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	var l *loader.Loader
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: &bootstrap{profile: profile, loader: &l, hmr: withHMR}},
		gatewaytest.Step{Plugin: &Plugin{}},
	)
	if l == nil {
		t.Fatal("no loader")
	}
	return h, l
}

// TestRemoteCallsOverTheRealGateway drives `pluginManager/*` the way the DSH
// client does and compares the whole response envelope byte for byte.
func TestRemoteCallsOverTheRealGateway(t *testing.T) {
	h, _ := bootProfile(t, false)

	// listPlugins: the composed rows, with the management row read-only.
	status, body := h.Call(t, "pluginManager/listPlugins", "{}")
	plugins := []map[string]any{}
	data, _ := json.Marshal(mustJSON(t, body, "value"))
	if err := json.Unmarshal(data, &plugins); err != nil {
		t.Fatal(err)
	}
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	// The root Include is itself a Loader row (moduleName `cordis:include`);
	// no profile patch addresses it.
	if len(plugins) != 3 {
		t.Fatalf("plugins: %s", body)
	}
	if plugins[0]["entryId"] != "include" || plugins[0]["moduleName"] != "cordis:include" ||
		plugins[0]["readOnlyReason"] != "unaddressable" {
		t.Fatalf("include row: %v", plugins[0])
	}
	managed := plugins[1]
	if managed["entryId"] != "include:manager" || managed["readOnlyReason"] != "management-required" {
		t.Fatalf("manager row: %v", managed)
	}
	if managed["moduleName"] != managerModule || managed["enabled"] != true || managed["fiberPhase"] != "active" {
		t.Fatalf("manager row: %v", managed)
	}
	if _, present := managed["patchId"]; present {
		t.Fatalf("manager row carries a patchId: %v", managed)
	}
	if plugins[2]["entryId"] != "include:managed" || plugins[2]["patchId"] != "managed" || plugins[2]["fiberPhase"] != "active" {
		t.Fatalf("managed row: %v", plugins[2])
	}

	// This profile composes no `hmr` row (a startup-only profile): the toggle is
	// saved and the answer reports the restart it needs, as DSH does.
	status, body = h.Call(t, "pluginManager/setPluginEnabled", `{"id":"include:managed","enabled":false}`)
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	want := `{"changed":true,"application":"restart-required","restartReason":"no-hmr","stage":"enable","target":"include:managed","enabled":false}`
	if body != gatewaytest.Value(want) {
		t.Fatalf("setPluginEnabled\n got %s\nwant %s", body, gatewaytest.Value(want))
	}

	// A refusal the client renders itself.
	status, body = h.Call(t, "pluginManager/setPluginEnabled", `{"id":"missing","enabled":true}`)
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	want = `{"changed":false,"application":"failed","stage":"enable","target":"missing","enabled":true,"error":{"code":"unknown-plugin"}}`
	if body != gatewaytest.Value(want) {
		t.Fatalf("unknown plugin\n got %s\nwant %s", body, gatewaytest.Value(want))
	}

	// Installation is refused with DSH's failed-installation record; the answer
	// names the registry it asked (this profile configures none, so the plan is
	// DSH's single publisher-defined entry, `null`).
	status, body = h.Call(t, "pluginManager/installBundle", `{"spec":"@acme/plugin"}`)
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	want = `{"changed":false,"application":"failed","stage":"install","target":"@acme/plugin","enabled":true,"error":{"code":"operation-error","diagnostic":"` + UnsupportedText + `"},"registries":[null]}`
	if body != gatewaytest.Value(want) {
		t.Fatalf("installBundle\n got %s\nwant %s", body, gatewaytest.Value(want))
	}

	// No installation ever runs: DSH's answers for an unknown request id.
	if _, body = h.Call(t, "pluginManager/waitForInstall", `{"requestId":"r1"}`); body != gatewaytest.Value("null") {
		t.Fatalf("waitForInstall: %s", body)
	}
	if _, body = h.Call(t, "pluginManager/cancelInstall", `{"requestId":"r1"}`); body != gatewaytest.Value(`{"status":"not-running"}`) {
		t.Fatalf("cancelInstall: %s", body)
	}

	// listBundles lists the profile's layers with their declared rows.
	status, body = h.Call(t, "pluginManager/listBundles", "{}")
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	bundles := []map[string]any{}
	data, _ = json.Marshal(mustJSON(t, body, "value"))
	if err := json.Unmarshal(data, &bundles); err != nil {
		t.Fatal(err)
	}
	// The listing also carries the offline Official catalog, as DSH lists it.
	if len(bundles) < 2 {
		t.Fatalf("bundles: %s", body)
	}
	for _, bundle := range bundles {
		if name := bundle["name"]; name != "core" && name != "extra" {
			continue
		}
		if failure, present := bundle["error"]; present {
			t.Fatalf("%v reports %v", bundle["name"], failure)
		}
	}
	var extra map[string]any
	for _, bundle := range bundles {
		if bundle["name"] == "extra" {
			extra = bundle
		}
	}
	if extra == nil {
		t.Fatalf("no extra bundle: %s", body)
	}
	if extra["installed"] != true || extra["removable"] != true ||
		extra["availability"] != "profile" || extra["source"] != "extra@1.0.0" || extra["version"] != "1.0.0" {
		t.Fatalf("extra: %v", extra)
	}
	if _, present := extra["update"]; present {
		t.Fatalf("extra advertises an update: %v", extra)
	}
	rows, _ := extra["rows"].([]any)
	if len(rows) != 1 {
		t.Fatalf("extra rows: %v", extra["rows"])
	}
}

// The same Remote call on a profile that composes the `hmr` row (every
// launcher profile does): the saved toggle applies to the running tree and the
// wire answer is DSH's live one, with no restart reason. Go-only (DSH's case
// needs a module cache), and the composition is the real one — the HMR service
// and app-boot's recomposition, driven over the real gateway.
func TestSetPluginEnabledOverTheRealGatewayAppliesLive(t *testing.T) {
	h, l := bootProfile(t, true)
	status, body := h.Call(t, "pluginManager/setPluginEnabled", `{"id":"include:managed","enabled":false}`)
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	want := `{"changed":true,"application":"applied","stage":"enable","target":"include:managed","enabled":false}`
	if body != gatewaytest.Value(want) {
		t.Fatalf("setPluginEnabled\n got %s\nwant %s", body, gatewaytest.Value(want))
	}
	// The row stopped in the running tree: the listing reports the live state.
	for _, entry := range l.Entries() {
		if entry.ID() == "include:managed" && !entry.Disabled() {
			t.Fatalf("the disabled row still runs: %+v", entry)
		}
	}
	status, body = h.Call(t, "pluginManager/listPlugins", "{}")
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	plugins := []map[string]any{}
	data, _ := json.Marshal(mustJSON(t, body, "value"))
	if err := json.Unmarshal(data, &plugins); err != nil {
		t.Fatal(err)
	}
	managed := plugins[2]
	if managed["entryId"] != "include:managed" || managed["enabled"] != false {
		t.Fatalf("managed row after disable: %v", managed)
	}
	if phase, present := managed["fiberPhase"]; present && phase == "active" {
		t.Fatalf("managed row still active: %v", managed)
	}
}

// mustJSON extracts one field of the response envelope as raw JSON.
func mustJSON(t *testing.T, body, field string) any {
	t.Helper()
	var envelope struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil {
		t.Fatalf("envelope: %v: %s", err, body)
	}
	var value any
	if err := json.Unmarshal(envelope.Result.Value, &value); err != nil {
		t.Fatalf("value: %v: %s", err, envelope.Result.Value)
	}
	return value
}

// loadProfileFixture writes the profile the e2e test boots.
func loadProfileFixture(dir, home string) error {
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "core"), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "extra"), 0o755); err != nil {
		return err
	}
	manifest := `{"name":"profile","dsh":{"profile":{"bundles":["core","extra"]}},"dependencies":{"extra":"1.0.0"}}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(manifest), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, appboot.ProfilePatchFilename), []byte(appboot.ProfilePatchTemplate), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644); err != nil {
		return err
	}
	core := `{"name":"core","version":"1.0.0","dsh":{"bundle":{"patch":"./cordis.patch.yml"}}}`
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "core", "package.json"), []byte(core), 0o644); err != nil {
		return err
	}
	corePatch := `[{"insert":[{"id":"manager","name":"` + managerModule + `"}]}]`
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "core", appboot.ProfilePatchFilename), []byte(corePatch), 0o644); err != nil {
		return err
	}
	extra := `{"name":"extra","version":"1.0.0","dsh":{"bundle":{"patch":"./cordis.patch.yml"}}}`
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "extra", "package.json"), []byte(extra), 0o644); err != nil {
		return err
	}
	extraPatch := `[{"insert":[{"id":"managed","name":"` + probeModule + `"}]}]`
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "extra", appboot.ProfilePatchFilename), []byte(extraPatch), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(home, "package.json"), []byte(`{"name":"installation"}`), 0o644)
}
