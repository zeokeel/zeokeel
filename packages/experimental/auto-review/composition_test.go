// Composition tests for the bundle row this package publishes
// (cordis.patch.yml: `- id: auto-review, name: '@deepseek-ai/dsh-experimental-auto-review'`):
// the row table is pinned against the published patch, and the row resolves
// through the compile-time registry and mounts under a real Loader. The
// Loader cases also pin the application-shutdown versus live-removal split
// (PARITY.md, deviation on root unload).

package autoreview

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	permissionpresets "github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// bundleRows is this package's published bundle patch (`insert` rows).
var bundleRows = []struct{ ID, Name string }{
	{ID: "auto-review", Name: PackageName},
}

// publishedPatch locates the published npm patch of this package.
func publishedPatch(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	repo := filepath.Join(filepath.Dir(file), "..", "..", "..")
	for _, candidate := range []string{
		filepath.Join(repo, "frontend", "node_modules", "@deepseek-ai", "dsh-experimental-auto-review", "cordis.patch.yml"),
		filepath.Join(repo, "frontend", "dist", "bundles", "@deepseek-ai", "dsh-experimental-auto-review", "cordis.patch.yml"),
	} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	t.Skip("published DSH packages are not installed under frontend/ (run tools/dshfrontend)")
	return ""
}

func TestBundleRowsMatchThePublishedPatch(t *testing.T) {
	text, err := os.ReadFile(publishedPatch(t))
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(?m)-\s*id:\s*'?([A-Za-z0-9_@./-]+)'?\s*\n\s*name:\s*'([^']+)'`).FindAllStringSubmatch(string(text), -1)
	if len(found) != len(bundleRows) {
		t.Fatalf("published patch has %d rows, Go table has %d", len(found), len(bundleRows))
	}
	for index, match := range found {
		if bundleRows[index].ID != match[1] || bundleRows[index].Name != match[2] {
			t.Fatalf("row %d = %+v, published %s/%s", index, bundleRows[index], match[1], match[2])
		}
	}
}

func TestBundleRowResolvesThroughTheRegistry(t *testing.T) {
	for _, row := range bundleRows {
		factory, ok := registry.Lookup(row.Name)
		if !ok {
			t.Fatalf("%s is not registered", row.Name)
		}
		plugin := factory()
		if plugin.Name() != "experimental-auto-review" {
			t.Fatalf("plugin name = %s", plugin.Name())
		}
		injector, ok := plugin.(interface{ Inject() []string })
		if !ok || !slices.Equal(injector.Inject(), []string{"approval", "llm", "permissionPresets", "sessions", "tools", "workingDirectory"}) {
			t.Fatalf("inject = %v", injector)
		}
	}
}

// loaderHost is an application-shaped tree: every service is a Loader row,
// as in the shipped profiles, plus this package's bundle row.
type loaderHost struct {
	root      cordis.Context
	loader    *loader.Loader
	adapter   *recordingAdapter
	workspace string
}

func startLoaderHost(t *testing.T, script []reviewScript) *loaderHost {
	t.Helper()
	dir := t.TempDir()
	h := &loaderHost{root: cordis.Root(), adapter: &recordingAdapter{script: script}, workspace: t.TempDir()}
	t.Cleanup(func() { _ = h.root.DisposeAll() })
	l, _, err := loader.Start(h.root, loader.Options{
		BaseDir: dir,
		Lookup: func(name string) (registry.Factory, bool) {
			if name == "test:shell" {
				return func() cordis.Plugin { return shellPlugin{} }, true
			}
			return registry.Lookup(name)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.loader = l
	rows := []any{
		map[string]any{"id": "llm", "name": llm.PackageName},
		map[string]any{"id": "sessions", "name": session.PackageName},
		map[string]any{"id": "projections", "name": sessionprojection.PackageName},
		map[string]any{"id": "agents", "name": coreagent.PackageName},
		map[string]any{"id": "system-prompt", "name": systemprompt.PackageName},
		map[string]any{"id": "tools", "name": tools.PackageName},
		map[string]any{"id": "native", "name": toolregistrynative.PackageName},
		map[string]any{"id": "fs", "name": fslocal.PackageName},
		map[string]any{"id": "cwd", "name": workingdirectory.PackageName, "config": map[string]any{"defaultDirectory": h.workspace}},
		map[string]any{"id": "shell", "name": "test:shell"},
		map[string]any{"id": "approval", "name": userapproval.PackageName, "config": map[string]any{"policy": "ask"}},
		map[string]any{"id": "presets", "name": permissionpresets.PackageName, "config": map[string]any{"presets": presetTable(), "defaultPreset": "workspace-write"}},
	}
	for _, row := range bundleRows {
		rows = append(rows, map[string]any{"id": row.ID, "name": row.Name})
	}
	if err := l.Root.Update(rows); err != nil {
		t.Fatal(err)
	}
	h.root.WhenIdle()
	for _, entry := range l.Entries() {
		if !entry.Disabled() && !entry.IsGroup() && !entry.Active() {
			t.Fatalf("entry %s (%s) did not activate", entry.Name(), entry.ID())
		}
	}
	if _, err := service(t, h.root, llm.Key).RegisterAdapter(h.root, []string{"review"}, h.adapter); err != nil {
		t.Fatal(err)
	}
	return h
}

// liveSession enters one Auto Session the store keeps until detach.
func (h *loaderHost) liveSession(t *testing.T, id string) *session.Session {
	t.Helper()
	sessions := service(t, h.root, session.Key)
	s, err := sessions.Prepare(session.SessionID(id), &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: h.workspace}})
	if err != nil {
		t.Fatal(err)
	}
	detach, err := sessions.Enter(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(detach)
	if err := sessions.Announce(s); err != nil {
		t.Fatal(err)
	}
	if err := service(t, h.root, permissionpresets.Key).Set(s, permissionpresets.AUTO_PRESET); err != nil {
		t.Fatal(err)
	}
	return s
}

func presetEvents(s *session.Session) []string {
	var presets []string
	for _, event := range s.Events() {
		if event.Type == permissionpresets.EventPreset {
			data, _ := session.DecodeData[permissionpresets.PresetData](event)
			presets = append(presets, data.Preset)
		}
	}
	return presets
}

func TestBundleRowMountsUnderTheLoaderAndReviewsCalls(t *testing.T) {
	h := startLoaderHost(t, []reviewScript{chunks(decisionChunks(`{"risk":"low","decision":"allow"}`))})
	presets := service(t, h.root, permissionpresets.Key)
	if !slices.Contains(presets.Names(), permissionpresets.AUTO_PRESET) {
		t.Fatalf("names = %v", presets.Names())
	}
	th := &harness{t: t, root: h.root, adapter: h.adapter, tools: service(t, h.root, tools.Key)}
	probe := th.registerProbe("probe")
	s := h.liveSession(t, "loader-auto")
	appendHeader(t, s, []llm.ToolSchema{probeSchema()})
	probeCallChain(t, s, "loader-call")

	result := th.execute(call{callID: "loader-call", arguments: map[string]any{}, agent: th.agentFor(s)})

	if result.IsError || probe.count() != 1 || len(h.adapter.recorded()) != 1 {
		t.Fatalf("result = %+v, runs = %d, requests = %d", result.Error, probe.count(), len(h.adapter.recorded()))
	}
	if request := h.adapter.recorded()[0]; request.Purpose != RequestPurpose || request.System == nil || *request.System != REVIEW_POLICY {
		t.Fatalf("request = %+v", request)
	}
}

func TestDisablingTheBundleRowMigratesLiveAutoSessions(t *testing.T) {
	h := startLoaderHost(t, nil)
	s := h.liveSession(t, "loader-disable")
	presets := service(t, h.root, permissionpresets.Key)

	if err := h.loader.Update("auto-review", loader.EntryOptions{"id": "auto-review", "name": PackageName, "disabled": true}); err != nil {
		t.Fatal(err)
	}
	h.root.WhenIdle()

	current, err := presets.Current(s)
	if err != nil {
		t.Fatal(err)
	}
	if current != "danger-full-access" || slices.Contains(presets.Names(), permissionpresets.AUTO_PRESET) {
		t.Fatalf("current = %s, names = %v", current, presets.Names())
	}
	if got := presetEvents(s); !slices.Equal(got, []string{permissionpresets.AUTO_PRESET, "danger-full-access"}) {
		t.Fatalf("preset events = %v", got)
	}
}

func TestApplicationShutdownPreservesAutoSessions(t *testing.T) {
	h := startLoaderHost(t, nil)
	s := h.liveSession(t, "loader-shutdown")

	if err := h.root.DisposeAll(); err != nil {
		t.Fatal(err)
	}

	if got := presetEvents(s); !slices.Equal(got, []string{permissionpresets.AUTO_PRESET}) {
		t.Fatalf("preset events = %v", got)
	}
}
