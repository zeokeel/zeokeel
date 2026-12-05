// Go-only composition test: the bundle's `cordis.patch.yml` row (verbatim from
// `@deepseek-ai/dsh-client-ui-connectors`) mounted in a real profile next to the
// real configEditor, pluginManager, mcpManager, and credentials-local rows, and
// driven through the real gateway.

package clientuiconnectors

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	boothmr "github.com/zeokeel/zeokeel/packages/boot/hmr"
	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	mcpmanager "github.com/zeokeel/zeokeel/packages/mcp/mcp-manager"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/timer"
)

// bundlePatch is the published bundle patch of
// `@deepseek-ai/dsh-client-ui-connectors`, verbatim.
const bundlePatch = "- insert:\n    - id: client-ui-connectors\n      name: '@deepseek-ai/dsh-client-ui-connectors'\n"

type readySignal struct{}

func (*readySignal) OnReady(func()) func() { return func() {} }

// profileHost mounts what the launcher mounts before any row: the profile
// context, the Loader with the root Include and its composed patches, the HMR
// row that applies saved changes live, and the host services mcpManager needs.
type profileHost struct {
	profile *appboot.ProfileContext
	loader  **loader.Loader
}

func (*profileHost) Name() string { return "profile-host" }

func (h *profileHost) Activate(ctx cordis.Context, _ cordis.Value) error {
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{session.Plugin{}, nil},
		{sessionprojection.Plugin{}, nil},
		{&systemprompt.Plugin{}, map[string]any{"includeHarnessIdentity": false}},
		{&tools.Plugin{}, nil},
	} {
		if _, err := ctx.Plugin(step.plugin, step.config); err != nil {
			return err
		}
	}
	if _, err := ctx.Provide(appboot.ProfileContextKey, h.profile); err != nil {
		return err
	}
	l, _, err := loader.Start(ctx, loader.Options{BaseDir: h.profile.Dir, Lookup: registry.Lookup})
	if err != nil {
		return err
	}
	*h.loader = l
	if _, err := ctx.Provide(cmdline.AppReadyKey, cmdline.AppReady(&readySignal{})); err != nil {
		return err
	}
	if _, err := ctx.Plugin(timer.Plugin{}, nil); err != nil {
		return err
	}
	if _, err := ctx.Plugin(&boothmr.Plugin{}, nil); err != nil {
		return err
	}
	patches, err := appboot.ReadProfilePatches("dsh", h.profile, nil)
	if err != nil {
		return err
	}
	_, err = appboot.MountRootInclude(l, filepath.Join(h.profile.Dir, "cordis.yml"), patches)
	return err
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// composeProfile writes a profile whose `core` bundle composes the editor,
// plugin manager, and MCP manager rows, whose `connectors` bundle carries the
// published patch, and whose own patch layer holds one custom server row.
func composeProfile(t *testing.T) (*gatewaytest.Host, *loader.Loader, string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "profile")
	writeFile(t, filepath.Join(home, "package.json"), `{"name":"installation"}`)
	writeFile(t, filepath.Join(dir, "package.json"), `{"name":"profile","dsh":{"profile":{"bundles":["core","connectors"]}}}`)
	writeFile(t, filepath.Join(dir, "cordis.yml"), "[]\n")
	writeFile(t, filepath.Join(dir, appboot.ProfilePatchFilename), strings.TrimSuffix(appboot.ProfilePatchTemplate, "[]\n")+
		`[{"insert":[{"id":"mcp-server-docs","name":"`+mcpmanager.ServerRowPackageName+`","config":`+
		`{"serverName":"docs","transport":"stdio","command":"docs-mcp","args":["--quiet"]}}]}]`+"\n")
	bundle := func(name, patch string) {
		writeFile(t, filepath.Join(dir, "node_modules", name, "package.json"),
			`{"name":"`+name+`","version":"1.0.0","dsh":{"bundle":{"patch":"./cordis.patch.yml"}}}`)
		writeFile(t, filepath.Join(dir, "node_modules", name, appboot.ProfilePatchFilename), patch)
	}
	bundle("core", `[{"insert":[`+
		`{"id":"config-editor","name":"`+configeditor.PackageName+`"},`+
		`{"id":"plugin-manager","name":"`+pluginmanager.PackageName+`"},`+
		`{"id":"mcp-manager","name":"`+mcpmanager.PackageName+`"}]}]`)
	bundle("connectors", bundlePatch)
	profile := &appboot.ProfileContext{
		Name: "test", Dir: dir, PatchPath: filepath.Join(dir, appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home,
		StartedBundles: []string{"core", "connectors"}, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	var l *loader.Loader
	h := gatewaytest.Compose(t, gatewaytest.Step{Plugin: &profileHost{profile: profile, loader: &l}})
	if l == nil {
		t.Fatal("no loader")
	}
	return h, l, profile.PatchPath
}

func streamValue(t *testing.T, frame string) CustomServersListWire {
	t.Helper()
	var envelope struct {
		Type  string                `json:"type"`
		Value CustomServersListWire `json:"value"`
	}
	if err := json.Unmarshal([]byte(frame), &envelope); err != nil || envelope.Type != "item" {
		t.Fatalf("not a stream item: %s (%v)", frame, err)
	}
	return envelope.Value
}

// CustomServersListWire reads a listing back from the wire.
type CustomServersListWire struct {
	Available bool   `json:"available"`
	Revision  string `json:"revision"`
	Servers   []struct {
		ID        string         `json:"id"`
		Name      string         `json:"name"`
		State     string         `json:"state"`
		Error     string         `json:"error"`
		Raw       map[string]any `json:"raw"`
		Inherited bool           `json:"inherited"`
	} `json:"servers"`
}

// readUntil reads stream items until one satisfies done.
func readUntil(t *testing.T, mux interface{ Read() string }, done func(CustomServersListWire) bool) CustomServersListWire {
	t.Helper()
	for range 20 {
		if value := streamValue(t, mux.Read()); done(value) {
			return value
		}
	}
	t.Fatal("the stream never reached the expected listing")
	return CustomServersListWire{}
}

func serverState(list CustomServersListWire, name string) string {
	for _, server := range list.Servers {
		if server.Name == name {
			return server.State
		}
	}
	return ""
}

func TestBundlePatchMountsWithTheRealServices(t *testing.T) {
	h, l, patchPath := composeProfile(t)
	var mounted bool
	for _, entry := range l.Entries() {
		if entry.LocalID() == "client-ui-connectors" && entry.Name() == PackageName {
			mounted = entry.Active()
		}
	}
	if !mounted {
		t.Fatal("the bundle patch row did not start")
	}

	mux := h.Dial(t)
	mux.Open("servers", "connectors/watchServers", `{}`)
	first := readUntil(t, mux, func(v CustomServersListWire) bool { return serverState(v, "docs") == StateOn })
	if !first.Available || len(first.Servers) != 1 || first.Servers[0].ID != "mcp-server-docs" || first.Servers[0].Inherited {
		t.Fatalf("listing: %+v", first)
	}

	// saveServer writes a new row through configEditor and its token through
	// the real credentials store.
	draft := `{"name":"wiki","transport":"streamable-http","url":"https://wiki.example/mcp","headers":[],"command":"","args":[],"env":[],"cwd":"",` +
		`"auth":"token","token":"t0ken","clientId":"","scope":""}`
	if status, body := h.Call(t, "connectors/saveServer", `{"draft":`+draft+`,"revision":"`+first.Revision+`"}`); status != 200 {
		t.Fatalf("saveServer: %d %s", status, body)
	}
	saved := readUntil(t, mux, func(v CustomServersListWire) bool { return serverState(v, "wiki") != "" })
	patch, err := os.ReadFile(patchPath)
	if err != nil || !strings.Contains(string(patch), "mcp-server-wiki") || strings.Contains(string(patch), "t0ken") {
		t.Fatalf("the profile patch after save: %v\n%s", err, patch)
	}
	credentialStore, ok := h.Root.Get(credentials.Key)
	if !ok {
		t.Fatal("no credentials service")
	}
	var wiki map[string]any
	for _, server := range saved.Servers {
		if server.Name == "wiki" {
			wiki = server.Raw
		}
	}
	headers, _ := wiki["headers"].(map[string]any)
	token, _ := headers["Authorization"].(string)
	key := strings.TrimSuffix(strings.TrimPrefix(token, "Bearer ${credential:"), "}")
	if value, err := credentialStore.Resolve(credentials.CredentialRef(key)); err != nil || value == nil || value.Value != "t0ken" {
		t.Fatalf("the token %q was not stored: %v %v", token, value, err)
	}

	// setServerEnabled goes through the real plugin manager.
	if status, body := h.Call(t, "connectors/setServerEnabled", `{"id":"mcp-server-docs","enabled":false,"revision":"`+saved.Revision+`"}`); status != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("setServerEnabled: %d %s", status, body)
	}
	off := readUntil(t, mux, func(v CustomServersListWire) bool { return serverState(v, "docs") == StateOff })

	// A stale revision is refused as a conflict.
	if _, body := h.Call(t, "connectors/removeServer", `{"id":"mcp-server-wiki","revision":"`+first.Revision+`"}`); !strings.Contains(body, `"code":"connectors/conflict"`) {
		t.Fatalf("stale removeServer: %s", body)
	}

	// removeServer drops the row and the credential it owned.
	if status, body := h.Call(t, "connectors/removeServer", `{"id":"mcp-server-wiki","revision":"`+off.Revision+`"}`); status != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("removeServer: %d %s", status, body)
	}
	readUntil(t, mux, func(v CustomServersListWire) bool { return serverState(v, "wiki") == "" })
	if value, _ := credentialStore.Resolve(credentials.CredentialRef(key)); value != nil {
		t.Fatalf("the removed server's token is still stored")
	}
}
