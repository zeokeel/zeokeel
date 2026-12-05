// Go-only acceptance: the cua-mcp profile composed the way the CLI host
// composes it. The bundle's own package.json and cordis.patch.yml are
// installed as the profile's only bundle, the profile is loaded through
// app-boot's LoadProfile / ReadProfilePatches, and the tree is booted by
// app-boot's Boot with the registry Lookup, so every row's `!!js` value is
// evaluated by the production Loader. On Linux every enabled row mounts from
// the Go registry; the frontend then serves a real stdio MCP connection
// (DSH tests/composition.spec.ts drives the same profile; see PARITY.md for
// the cases that need a native provider).

package cuamcp

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"

	// The rows of the bundle patch.
	_ "github.com/zeokeel/zeokeel/packages/attachment/attachment-local"
	_ "github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	_ "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	_ "github.com/zeokeel/zeokeel/packages/core/session"
	_ "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	_ "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	_ "github.com/zeokeel/zeokeel/packages/core/tools"
	_ "github.com/zeokeel/zeokeel/packages/fs/fs-sandbox"
	_ "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	_ "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	_ "github.com/zeokeel/zeokeel/packages/llm/llm"
	_ "github.com/zeokeel/zeokeel/packages/preset/agent-preset"
	_ "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	_ "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	_ "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	_ "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	_ "github.com/zeokeel/zeokeel/packages/session/session-projection"
	_ "github.com/zeokeel/zeokeel/packages/session/working-directory"
	_ "github.com/zeokeel/zeokeel/packages/storage/storage"
	_ "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	_ "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	_ "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// profileRootConfig is the CLI's empty profile root (DSH
// PROFILE_ROOT_CONFIG).
const profileRootConfig = "# dsh profile root — an empty entry list. The tree is composed as patches:\n" +
	"# each bundle in package.json's dsh.profile.bundles, then cordis.patch.yml, then any\n" +
	"# --patch overlays. Edit cordis.patch.yml, not this file.\n" +
	"[]\n"

// installedBundles is the installation's bundle directory holding this
// package's published files.
func installedBundles(t *testing.T) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	for _, name := range []string{"package.json", "cordis.patch.yml"} {
		content, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		files[PackageName+"/"+name] = &fstest.MapFile{Data: content}
	}
	return files
}

type composedProfile struct {
	app       *appboot.App
	home      string
	client    *testClient
	exit      *exitRecorder
	stderr    *lockedLines
	ready     *testReady
	mu        sync.Mutex
	looked    []string
	warnings  []string
	workspace string
}

func (p *composedProfile) lookups() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{}, p.looked...)
}

// bootProfile composes and boots the cua-mcp profile with the given launch
// environment.
func bootProfile(t *testing.T, env map[string]string) *composedProfile {
	t.Helper()
	home := t.TempDir()
	bundles := installedBundles(t)
	dir, err := appboot.ResolveProfileDir("cua-mcp", home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"dsh-profile-cua-mcp","private":true,"dependencies":{},"dsh":{"profile":{"bundles":["` + PackageName + `"]}}}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	options := appboot.ProfileOptions{Bundles: bundles, Platform: "linux"}
	profile, err := appboot.LoadProfile("dsh", "cua-mcp", home, options)
	if err != nil {
		t.Fatal(err)
	}
	if len(profile.SkippedBundles) != 0 || len(profile.Layers) != 1 {
		t.Fatalf("profile layers %+v skipped %+v", profile.Layers, profile.SkippedBundles)
	}
	rootConfig := filepath.Join(profile.Dir, "cordis.yml")
	if err := os.WriteFile(rootConfig, []byte(profileRootConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	profileContext := &appboot.ProfileContext{
		Name: "cua-mcp", Dir: profile.Dir, PatchPath: profile.PatchPath, InstallAnchor: "embedded:dist/bundles",
		Cwd: t.TempDir(), Home: home, StartedBundles: []string{PackageName}, OverlayPaths: []string{}, Options: options,
	}
	patches, err := appboot.ReadProfilePatches("dsh", profileContext, profile)
	if err != nil {
		t.Fatal(err)
	}

	p := &composedProfile{home: home, exit: &exitRecorder{}, stderr: &lockedLines{}, ready: &testReady{}}
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	restore := cmdline.SetInternals(cmdline.Streams{Stdin: NewEndNotifyingReader(serverIn), Stdout: serverOut, Stderr: p.stderr})
	t.Cleanup(restore)
	t.Cleanup(func() { _ = serverOut.Close() })
	p.client = newTestClient(t, clientOut, clientIn)

	loaderEnv := cordisloader.DefaultEnv()
	loaderEnv.Platform = "linux"
	loaderEnv.LookupEnv = appboot.LoaderEnvLookup(func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	})
	app, err := appboot.Boot("dsh", rootConfig, appboot.BootOptions{
		Patches: patches,
		Home:    home,
		Env:     &loaderEnv,
		Warn: func(text string) {
			p.mu.Lock()
			p.warnings = append(p.warnings, text)
			p.mu.Unlock()
		},
		Lookup: func(name string) (registry.Factory, bool) {
			p.mu.Lock()
			p.looked = append(p.looked, name)
			p.mu.Unlock()
			return registry.Lookup(name)
		},
		Prepare: func(ctx cordis.Context) error {
			if _, err := cordis.Provide(ctx, appboot.ProfileContextKey, profileContext); err != nil {
				return err
			}
			return cmdline.ProvideCmdline(ctx, cmdline.CmdlineHost{Args: []string{}, Exit: p.exit.exit, Ready: p.ready})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	p.app = app
	t.Cleanup(func() { _ = app.Dispose() })
	return p
}

func TestCompositionMountsEveryLinuxRowAndServesTheProfileOverStdio(t *testing.T) {
	p := bootProfile(t, map[string]string{})
	// Every enabled row resolved from the Go registry; the two native
	// provider rows are disabled off their Hosts and never looked up.
	if unresolved := p.app.Unresolved(); len(unresolved) != 0 {
		t.Fatalf("unresolved rows: %+v", unresolved)
	}
	looked := p.lookups()
	for _, row := range insertedRows(t) {
		name := row["name"].(string)
		native := name == "@deepseek-ai/dsh-cua-macos" || name == "@deepseek-ai/dsh-cua-windows"
		if slices.Contains(looked, name) == native {
			t.Fatalf("row %s looked up = %v: %v", row["id"], !native, looked)
		}
		if !native {
			if _, ok := registry.Lookup(name); !ok {
				t.Fatalf("row %s is not registered", name)
			}
		}
	}
	p.mu.Lock()
	warnings := strings.Join(p.warnings, "")
	p.mu.Unlock()
	if warnings != "" {
		t.Fatalf("boot warnings: %s", warnings)
	}

	// The launcher commits readiness: the default workspace inside the
	// Harness home is created and the connection is served.
	workspace := filepath.Join(p.home, "cua-mcp", "workspace")
	p.ready.commit()
	initialized := p.client.connect(true)
	var info struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    map[string]any
		ServerInfo      Implementation `json:"serverInfo"`
		Instructions    string         `json:"instructions"`
	}
	if err := json.Unmarshal(initialized, &info); err != nil {
		t.Fatal(err)
	}
	if info.ProtocolVersion != "2025-06-18" || info.ServerInfo != (Implementation{Name: MCP_SERVER_NAME, Version: MCP_SERVER_VERSION}) ||
		info.Instructions != INSTRUCTIONS || !reflect.DeepEqual(info.Capabilities, map[string]any{"tools": map[string]any{"listChanged": false}}) {
		t.Fatalf("initialize %s", initialized)
	}
	if stat, err := os.Stat(workspace); err != nil || !stat.IsDir() {
		t.Fatalf("workspace %s: %v", workspace, err)
	}

	// Without a native provider the Agent has no cua_run_code registration:
	// only the reference and reset tools are listed, and both answer the
	// no-provider failure.
	if names := p.client.listToolNames(); !reflect.DeepEqual(names, []string{"cua_get_api_reference", "cua_reset"}) {
		t.Fatalf("tools %v", names)
	}
	for _, name := range []string{"cua_get_api_reference", "cua_reset"} {
		result := p.client.callTool(name, map[string]any{})
		if !result.failed() || !reflect.DeepEqual(result.texts(), []string{NO_PROVIDER}) {
			t.Fatalf("%s: %+v", name, result)
		}
	}
	unknown := p.client.callTool("cua_run_code", map[string]any{"code": "1"})
	if !unknown.failed() || !reflect.DeepEqual(unknown.texts(), []string{`unknown tool "cua_run_code"`}) {
		t.Fatalf("cua_run_code without a provider: %+v", unknown)
	}
	if _, err := p.client.request("ping", nil); err != nil {
		t.Fatal(err)
	}
	if stderr := joined(p.stderr.all()); stderr != "" {
		t.Fatalf("stderr %q", stderr)
	}
	agents, ok := cordis.Get(p.app.Ctx, coreagent.Key)
	if !ok || len(agents.List()) != 1 {
		t.Fatal("the connection Agent is not live")
	}

	// The client closes stdin: the launcher's bounded successful shutdown.
	p.client.close()
	waitFor(t, "exit", func() bool { return len(p.exit.calls()) == 1 })
	if got := p.exit.calls(); got[0] != 0 {
		t.Fatalf("exit %v", got)
	}
	if err := p.app.Dispose(); err != nil {
		t.Fatal(err)
	}
	// Disposal releases the connection Agent.
	if live := agents.List(); len(live) != 0 {
		t.Fatalf("live agents after disposal: %d", len(live))
	}
}

func TestCompositionResolvesTheConfiguredWorkspaceAndConsentFromTheLaunchEnvironment(t *testing.T) {
	pinned := filepath.Join(t.TempDir(), "projects", "desk")
	p := bootProfile(t, map[string]string{"DSH_CUA_WORKSPACE": pinned, "DSH_CUA_CONSENT": "allow"})
	p.ready.commit()
	p.client.connect(false)
	if stat, err := os.Stat(pinned); err != nil || !stat.IsDir() {
		t.Fatalf("workspace %s: %v", pinned, err)
	}
	if _, err := os.Stat(filepath.Join(p.home, "cua-mcp", "workspace")); err == nil {
		t.Fatal("the default workspace was created although DSH_CUA_WORKSPACE names another directory")
	}
	if names := p.client.listToolNames(); !reflect.DeepEqual(names, []string{"cua_get_api_reference", "cua_reset"}) {
		t.Fatalf("tools %v", names)
	}
}
