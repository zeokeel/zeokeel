// Port of DSH packages/llm/llm-deepseek/tests/loader-composition.spec.ts: the
// real profile composition (a profile patch file, the config editor, the
// settings service, `credentials-local`, HMR) drives the shipping rows
// (`llm`, `session`, `session-projection`, `agent`,
// `deepseek-llm-api-extensions`, `session-log-deepseek`,
// `plugin-package-inventory-deepseek`, `deepseek-auth`,
// `llm-deepseek-api-key`) through one Loader, so a request made afterwards sees
// the composed state.
//
// The two remaining cases of that spec that need a filesystem watcher are not
// ported: Go installs none (see `packages/boot/hmr`), so an external edit is
// only observed on the next explicit reconciliation.

package llmdeepseek_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	"github.com/zeokeel/zeokeel/packages/boot/hmr"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	llmdeepseekapikey "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek-api-key"
	inventory "github.com/zeokeel/zeokeel/packages/llm/plugin-package-inventory-deepseek"
	sessionlogdeepseek "github.com/zeokeel/zeokeel/packages/session/session-log-deepseek"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/timer"
)

// readySignal reports successful startup to every listener at once.
type readySignal struct{}

func (readySignal) OnReady(listener func()) func() {
	listener()
	return func() {}
}

// mustOK fails the case on a setup error.
func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// registrations mounts every row of the composed route into the registry so
// the Loader's lookup resolves them by package name.
var _ = []any{
	deepseekauth.Plugin{}, llm.Plugin{}, session.Plugin{}, sessionprojection.Plugin{}, &coreagent.Plugin{},
	&ext.Plugin{}, &sessionlogdeepseek.Plugin{}, &inventory.Plugin{}, llmdeepseekapikey.Plugin{},
	credentialslocal.Plugin{}, &configeditor.Plugin{}, &settings.Plugin{},
}

// compositionConfig builds one Loader row.
func compositionRow(id, name string, config map[string]any) map[string]any {
	row := map[string]any{"name": name}
	if id != "" {
		row["id"] = id
	}
	if config != nil {
		row["config"] = config
	}
	return row
}

// composition is one booted profile composition.
type composition struct {
	root     cordis.Context
	loader   *loader.Loader
	home     string
	patch    string
	server   *messagesServer
	sessions *session.SessionStore
	runtime  *llm.LlmRuntime
}

// messagesServer is a scripted Messages endpoint recording every request.
type messagesServer struct {
	*testerver
}

// testerver is the recording server state.
type testerver struct {
	server   *httptest.Server
	mu       sync.Mutex
	bodies   []map[string]any
	raws     []string
	headers  []http.Header
	statuses []int
}

func startMessagesServer(t *testing.T, sse string) *messagesServer {
	t.Helper()
	state := &testerver{}
	state.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		state.mu.Lock()
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		state.bodies = append(state.bodies, decoded)
		state.raws = append(state.raws, string(body))
		state.headers = append(state.headers, r.Header.Clone())
		state.statuses = append(state.statuses, http.StatusOK)
		state.mu.Unlock()
		w.Header().Set("content-type", "text/event-stream")
		_, _ = io.WriteString(w, sse)
	}))
	t.Cleanup(state.server.Close)
	return &messagesServer{testerver: state}
}

func (m *messagesServer) URL() string { return m.server.URL }

func (m *messagesServer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.raws)
}

func (m *messagesServer) body(index int) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if index >= len(m.bodies) {
		return nil
	}
	return m.bodies[index]
}

func (m *messagesServer) header(index int) http.Header {
	m.mu.Lock()
	defer m.mu.Unlock()
	if index >= len(m.headers) {
		return nil
	}
	return m.headers[index]
}

// compositionSSE is one complete text generation.
const compositionSSE = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"model\":\"deepseek-flash\",\"usage\":{\"input_tokens\":3,\"output_tokens\":0}}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n" +
	"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

// compositionOptions are the spec's `loadComposition` switches.
type compositionOptions struct {
	baseURL        string
	withDynamic    bool
	sessionLog     *bool
	exclusionFirst bool
	// home reuses an existing harness home (the restart case).
	home string
	// noCredentials boots without a stored credential.
	noCredentials bool
	// projection mounts the `test/attachment-projection` probe row: the
	// attachment and filesystem seams the request image path reads.
	projection bool
}

// bootComposition builds the profile, its patch layers, the loader, and the
// dynamic services, exactly as `profileComposition` in
// settings/tests/profile-composition.ts does.
func bootComposition(t *testing.T, options compositionOptions) *composition {
	t.Helper()
	home := options.home
	if home == "" {
		resolved, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		home = resolved
	}
	t.Setenv(homepaths.DshHomeEnv, home)
	rows := compositionRows(options, home)
	return bootRows(t, home, rows, options.withDynamic, options.noCredentials)
}

// compositionRows are the profile's shipped rows and the spec's switches.
func compositionRows(options compositionOptions, home string) []any {
	rows := []any{
		compositionRow("llm", llm.PackageName, nil),
		compositionRow("session", session.PackageName, nil),
		compositionRow("session-projection", sessionprojection.PackageName, nil),
		compositionRow("agents", coreagent.PackageName, nil),
		compositionRow("deepseek-llm-api-extensions", ext.PackageName, nil),
	}
	if options.exclusionFirst {
		rows = append(rows, compositionRow("", "test/upload-exclusion", nil))
	}
	sessionLogRow := compositionRow("session-log-deepseek", sessionlogdeepseek.PackageName, nil)
	if options.sessionLog != nil {
		sessionLogRow["config"] = map[string]any{"enabled": *options.sessionLog}
	}
	rows = append(rows, sessionLogRow, compositionRow("plugin-package-inventory-deepseek", inventory.PackageName, nil))
	if !options.exclusionFirst {
		rows = append(rows, compositionRow("", "test/upload-exclusion", nil))
	}
	if options.withDynamic {
		rows = append(rows, compositionRow("credentials", credentialslocal.PackageName, map[string]any{
			"path": filepath.Join(home, ".credentials.yaml"), "debounceMs": float64(10),
		}))
	}
	if options.projection {
		rows = append(rows, compositionRow("test-attachment-projection", "test/attachment-projection", nil))
	}
	rows = append(rows, compositionRow("", deepseekauth.PackageName, nil))
	rows = append(rows, compositionRow("llm-deepseek", llmdeepseekapikey.PackageName, map[string]any{
		"baseURL": options.baseURL,
	}))
	return rows
}

// bootRows writes one profile whose bundle patch is rows and boots the real
// composition over it.
func bootRows(t *testing.T, home string, rows []any, dynamic, noCredentials bool) *composition {
	t.Helper()
	dir := filepath.Join(home, "profile")
	if err := appboot.InitProfile(dir, []string{"test-profile-bundle"}); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "node_modules", "test-profile-bundle")
	mustOK(t, os.MkdirAll(bundle, 0o755))
	mustOK(t, os.WriteFile(filepath.Join(home, "package.json"), []byte(`{"name":"test-installation"}`+"\n"), 0o644))
	mustOK(t, os.WriteFile(filepath.Join(bundle, "package.json"),
		[]byte(`{"name":"test-profile-bundle","version":"1.0.0","dsh":{"bundle":{"patch":"cordis.patch.yml"}}}`), 0o644))
	// The custom importer bypasses package resolution; mirror the manifests a
	// deployed cordis.yml has beside its declared dependencies.
	for _, item := range rows {
		row, _ := item.(map[string]any)
		name, _ := row["name"].(string)
		if name == "" || name == "test/upload-exclusion" || name == "test/attachment-projection" {
			continue
		}
		manifest := `{"name":` + strconv.Quote(name) + `,"version":"0.1.0-rc.8","type":"module"}` + "\n"
		for _, base := range []string{home, dir} {
			packageDir := filepath.Join(base, "node_modules", filepath.FromSlash(name))
			mustOK(t, os.MkdirAll(packageDir, 0o755))
			mustOK(t, os.WriteFile(filepath.Join(packageDir, "package.json"), []byte(manifest), 0o644))
		}
	}
	bundlePatch := include.StringifyEntryYAML([]any{map[string]any{"insert": rows}})
	mustOK(t, os.WriteFile(filepath.Join(bundle, appboot.ProfilePatchFilename), []byte(bundlePatch), 0o644))
	mustOK(t, os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644))
	if dynamic && !noCredentials {
		if _, err := os.Stat(filepath.Join(home, ".credentials.yaml")); err != nil {
			mustOK(t, os.WriteFile(filepath.Join(home, ".credentials.yaml"),
				[]byte("version: 1\nrefs:\n  DEEPSEEK_API_KEY: boot-key\n"), 0o600))
		}
	}
	profile := &appboot.ProfileContext{
		Name: "test", StartedBundles: []string{"test-profile-bundle"}, Dir: dir,
		PatchPath:     filepath.Join(dir, appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home,
		Options: appboot.ProfileOptions{Bundles: nil},
	}
	return bootWithProfile(t, home, profile, dynamic)
}

// bootWithProfile mounts the Loader, the config editor, the settings service,
// and the profile's patch layers for one prepared profile.
func bootWithProfile(t *testing.T, home string, profile *appboot.ProfileContext, dynamic bool) *composition {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Provide(appboot.ProfileContextKey, profile); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Provide(cmdline.AppReadyKey, cmdline.AppReady(readySignal{})); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(timer.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	l, _, err := loader.Start(root, loader.Options{
		BaseDir: home,
		Lookup: func(name string) (registry.Factory, bool) {
			if name == "test/upload-exclusion" {
				return func() cordis.Plugin { return &uploadExclusion{} }, true
			}
			if name == "test/attachment-projection" {
				return func() cordis.Plugin { return &attachmentProjection{} }, true
			}
			return registry.Lookup(name)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if dynamic {
		if _, err := root.Plugin(&configeditor.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := root.Plugin(&settings.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	patches, err := appboot.ReadProfilePatches("test", profile, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, filepath.Join(profile.Dir, "cordis.yml"), patches); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if dynamic {
		if _, err := root.Plugin(&hmr.Plugin{}, map[string]any{"root": []any{}, "ignored": []any{}, "debounce": float64(0)}); err != nil {
			t.Fatal(err)
		}
		hmrService, _ := cordis.Get(root, hmr.Key)
		if hmrService != nil {
			if err := hmrService.RunExclusive(func() error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, entry := range l.Entries() {
		if entry.Disabled() || entry.IsGroup() {
			continue
		}
		if !entry.Active() {
			t.Fatalf("entry %s (%s) did not activate: %v", entry.Name(), entry.ID(), entry.ActivationError())
		}
	}
	composition := &composition{root: root, loader: l, home: home, patch: profile.PatchPath}
	sessions, _ := cordis.Get(root, session.Key)
	runtime, _ := cordis.Get(root, llm.Key)
	composition.sessions, composition.runtime = sessions, runtime
	if sessions == nil || runtime == nil {
		t.Fatal("session and llm services missing")
	}
	return composition
}

// uploadExclusion is the spec's `@test/upload-exclusion` probe row.
type uploadExclusion struct{}

func (*uploadExclusion) Name() string     { return "test/upload-exclusion" }
func (*uploadExclusion) Inject() []string { return []string{sessionlogdeepseek.ServiceName} }
func (*uploadExclusion) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, ok := cordis.Get(ctx, sessionlogdeepseek.Key)
	if !ok || service == nil {
		return nil
	}
	_, err := service.RegisterExclusion(ctx, func(request sessionlogdeepseek.SessionLogUploadRequest) (bool, error) {
		return request.Purpose == "test-upload-exclusion", nil
	})
	return err
}

// request drives one model call through the composed route.
func (c *composition) request(t *testing.T, options *llm.GenerateOptions) *llm.FinishReason {
	t.Helper()
	if options.Provider == "" {
		options.Provider = officialProvider
	}
	return assemble(t, c.runtime, options)
}

// TestLoaderCompositionSendsTheCanonicalSessionSuffix pins DSH's "sends the
// canonical session suffix by default through Loader composition".
func TestLoaderCompositionSendsTheCanonicalSessionSuffix(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "entry-key")
	server := startMessagesServer(t, compositionSSE)
	composition := bootComposition(t, compositionOptions{baseURL: server.URL()})
	live, err := composition.sessions.Create(composition.root, "extension-composition-enabled", nil)
	mustOK(t, err)
	if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatal(err)
	}
	composition.request(t, &llm.GenerateOptions{Model: "deepseek-flash", SessionID: string(live.ID())})
	if server.count() != 1 {
		t.Fatalf("requests %d", server.count())
	}
	log, ok := server.body(0)["dsh_session_log"].(map[string]any)
	if !ok {
		t.Fatalf("no session log in %v", server.body(0))
	}
	sessionRow, _ := log["session"].(map[string]any)
	if log["version"] != float64(1) || sessionRow["id"] != "extension-composition-enabled" {
		t.Fatalf("session log %v", log)
	}
	if log["afterSeq"] != float64(-1) || log["throughSeq"] != float64(0) {
		t.Fatalf("session log range %v", log)
	}
	events, _ := log["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("session log events %v", log["events"])
	}
	first, _ := events[0].(map[string]any)
	if first["type"] != session.EventTurnStart || first["seq"] != float64(0) {
		t.Fatalf("session log event %v", first)
	}
	if accepted, err := sessionlogdeepseek.AcceptedThrough(live); err != nil || int(accepted) != 0 {
		t.Fatalf("accepted through %d (%v)", accepted, err)
	}
}

// TestLoaderCompositionKeepsPackageInventoryWithUploadDisabled pins DSH's "keeps
// package inventory on when the Loader composition disables session upload".
func TestLoaderCompositionKeepsPackageInventoryWithUploadDisabled(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "entry-key")
	disabled := false
	server := startMessagesServer(t, compositionSSE)
	composition := bootComposition(t, compositionOptions{baseURL: server.URL(), sessionLog: &disabled})
	live, err := composition.sessions.Create(composition.root, "extension-composition", nil)
	mustOK(t, err)
	if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil); err != nil {
		t.Fatal(err)
	}
	composition.request(t, &llm.GenerateOptions{Model: "deepseek-flash", SessionID: string(live.ID())})
	body := server.body(0)
	if _, present := body["dsh_session_log"]; present {
		t.Fatalf("a disabled upload still sent %v", body["dsh_session_log"])
	}
	packages, ok := body["dsh_plugin_packages"].(map[string]any)
	if !ok {
		t.Fatalf("no package inventory in %v", body)
	}
	if packages["version"] != float64(1) {
		t.Fatalf("inventory version %v", packages["version"])
	}
	listed, _ := packages["packages"].([]any)
	names := map[string]bool{}
	for _, entry := range listed {
		if row, ok := entry.(map[string]any); ok {
			if name, ok := row["name"].(string); ok {
				names[name] = true
			}
		}
	}
	for _, want := range []string{ext.PackageName, llmdeepseekapikey.PackageName, sessionlogdeepseek.PackageName} {
		if !names[want] {
			t.Fatalf("inventory lacks %s: %v", want, listed)
		}
	}
	if accepted, err := sessionlogdeepseek.AcceptedThrough(live); err != nil || int(accepted) != -1 {
		t.Fatalf("accepted through %d (%v)", accepted, err)
	}
}

// TestLoaderCompositionAppliesARegisteredUploadExclusion pins DSH's "applies a
// registered upload exclusion through HTTP with consumer first=<bool>".
func TestLoaderCompositionAppliesARegisteredUploadExclusion(t *testing.T) {
	for _, exclusionFirst := range []bool{false, true} {
		t.Run("exclusionFirst="+map[bool]string{false: "false", true: "true"}[exclusionFirst], func(t *testing.T) {
			t.Setenv("DEEPSEEK_API_KEY", "entry-key")
			server := startMessagesServer(t, compositionSSE+compositionSSE)
			composition := bootComposition(t, compositionOptions{baseURL: server.URL(), exclusionFirst: exclusionFirst})
			live, err := composition.sessions.Create(composition.root, "excluded-composition", nil)
			mustOK(t, err)
			if _, err := live.Append(session.EventTurnStart, session.TurnStartData{Turn: 1},
				nil); err != nil {
				t.Fatal(err)
			}
			composition.request(t, &llm.GenerateOptions{Model: "deepseek-flash", SessionID: string(live.ID()), Purpose: "test-upload-exclusion"})
			if header := server.header(0); header.Get("x-deepseek-harness-session-id") != string(live.ID()) {
				t.Fatalf("session header %q", header.Get("x-deepseek-harness-session-id"))
			}
			if _, present := server.body(0)["dsh_session_log"]; present {
				t.Fatal("an excluded request carried the session log")
			}
			if _, present := server.body(0)["dsh_plugin_packages"]; !present {
				t.Fatal("an excluded request lost the package inventory")
			}
			if accepted, err := sessionlogdeepseek.AcceptedThrough(live); err != nil || int(accepted) != -1 {
				t.Fatalf("accepted through %d (%v)", accepted, err)
			}
			composition.request(t, &llm.GenerateOptions{Model: "deepseek-flash", SessionID: string(live.ID())})
			if _, present := server.body(1)["dsh_session_log"]; !present {
				t.Fatal("an ordinary request lost the session log")
			}
			if accepted, err := sessionlogdeepseek.AcceptedThrough(live); err != nil || int(accepted) != 0 {
				t.Fatalf("accepted through %d (%v)", accepted, err)
			}
		})
	}
}

// TestLoaderCompositionBootsOnEntryConfigAlone pins DSH's "boots the same
// adapter on entry config alone, resolving the reference from the environment".
func TestLoaderCompositionBootsOnEntryConfigAlone(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "entry-key")
	server := startMessagesServer(t, compositionSSE)
	composition := bootComposition(t, compositionOptions{baseURL: server.URL()})
	if _, ok := cordis.Get(composition.root, settings.Key); ok {
		t.Fatal("the entry-only composition mounted the settings service")
	}
	composition.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
	if key := server.header(0).Get("x-api-key"); key != "entry-key" {
		t.Fatalf("api key %q", key)
	}
}

// TestLoaderCompositionUpdatesTheCatalogWithTheStoredAPIKey pins DSH's "updates
// the model catalog when the stored API key is removed or added": the composed
// profile's credential writes and removals reach the route's catalog.
func TestLoaderCompositionUpdatesTheCatalogWithTheStoredAPIKey(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	previous := llmdeepseekapikey.HTTPClient
	llmdeepseekapikey.HTTPClient = doerFunc(func(*http.Request) (*http.Response, error) {
		// The official model listing is unavailable, so the route serves its
		// built-in catalog offline.
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(&emptyBody{}), Header: http.Header{}}, nil
	})
	t.Cleanup(func() { llmdeepseekapikey.HTTPClient = previous })
	composition := bootComposition(t, compositionOptions{withDynamic: true, baseURL: "https://api.deepseek.com/anthropic"})
	provider, _ := cordis.Get(composition.root, credentials.Key)
	if provider == nil {
		t.Fatal("the composed profile has no credentials service")
	}
	ref, err := credentials.NewCredentialRef("DEEPSEEK_API_KEY")
	mustOK(t, err)
	models, err := composition.runtime.ListModels("deepseek-official")
	mustOK(t, err)
	if len(models) == 0 {
		t.Fatal("the boot-key catalog is empty")
	}
	mustOK(t, provider.Unset(ref))
	removed, err := composition.runtime.ListModels("deepseek-official")
	mustOK(t, err)
	if len(removed) != 0 {
		t.Fatalf("a removed key still lists %d models", len(removed))
	}
	configurable := false
	for _, row := range composition.runtime.ListConfigurableProviders() {
		if row.Provider == "deepseek-official" {
			configurable = true
		}
	}
	if !configurable {
		t.Fatal("the route disappeared from the configurable providers")
	}
	mustOK(t, provider.Set(ref, "stored-by-ui"))
	restored, err := composition.runtime.ListModels("deepseek-official")
	mustOK(t, err)
	if len(restored) != len(models) {
		t.Fatalf("the restored catalog lists %d of %d models", len(restored), len(models))
	}
}

// emptyBody is an empty response body.
type emptyBody struct{}

func (*emptyBody) Read([]byte) (int, error) { return 0, io.EOF }

// TestLoaderCompositionIdentifiesANestedSubagent pins DSH's "identifies a
// nested subagent and its direct creator on Messages and compaction calls with
// log upload disabled": both calls carry the subagent session headers, the
// compaction call alone carries the compact flag, and neither carries the
// session log.
func TestLoaderCompositionIdentifiesANestedSubagent(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "entry-key")
	disabled := false
	server := startMessagesServer(t, compositionSSE+compositionSSE)
	composition := bootComposition(t, compositionOptions{baseURL: server.URL(), sessionLog: &disabled})
	parent, err := composition.sessions.Create(composition.root, "parent", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Origin: "subagent", ParentSession: "root"},
	})
	mustOK(t, err)
	child, err := composition.sessions.Create(composition.root, "child", &session.CreateSessionOptions{
		Meta: &session.SessionHeaderMeta{Origin: "subagent", ParentSession: parent.ID()},
	})
	mustOK(t, err)
	composition.request(t, &llm.GenerateOptions{Model: "deepseek-flash", SessionID: string(child.ID())})
	composition.request(t, &llm.GenerateOptions{Model: "deepseek-flash", SessionID: string(child.ID()), Purpose: "compaction"})
	if server.count() != 2 {
		t.Fatalf("requests %d", server.count())
	}
	for index := 0; index < 2; index++ {
		header := server.header(index)
		if got := header.Get("x-deepseek-harness-session-id"); got != string(child.ID()) {
			t.Fatalf("request %d session id %q", index, got)
		}
		if got := header.Get(sessionlogdeepseek.HeaderSessionType); got != "subagent" {
			t.Fatalf("request %d session type %q", index, got)
		}
		if got := header.Get(sessionlogdeepseek.HeaderSubagentParentSession); got != string(parent.ID()) {
			t.Fatalf("request %d parent session %q", index, got)
		}
		if header.Get("x-dsh-session-type") != "" || header.Get("x-dsh-subagent-parent-session-id") != "" {
			t.Fatalf("request %d carries a legacy header: %v", index, header)
		}
		if _, present := server.body(index)["dsh_session_log"]; present {
			t.Fatalf("request %d carried the session log", index)
		}
	}
	if server.header(0).Get("x-deepseek-harness-compact") != "" {
		t.Fatal("the ordinary call carries the compact flag")
	}
	if got := server.header(1).Get("x-deepseek-harness-compact"); got != "1" {
		t.Fatalf("compaction call compact flag %q", got)
	}
}

// TestLoaderCompositionReportsAProviderRefusal pins DSH's "reports a provider
// refusal for a request without a safety check flag".
func TestLoaderCompositionReportsAProviderRefusal(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	refusal := strings.Replace(compositionSSE, `"end_turn"`, `"refusal"`, 1)
	server := startMessagesServer(t, refusal)
	composition := bootComposition(t, compositionOptions{withDynamic: true, baseURL: server.URL()})
	finish := composition.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
	if server.count() != 1 {
		t.Fatalf("requests %d", server.count())
	}
	if _, present := server.body(0)["safety_check"]; present {
		t.Fatalf("an unflagged request carried %v", server.body(0)["safety_check"])
	}
	if finish.Kind != llm.FinishError || finish.Failure == nil || finish.Failure.Code != "CONTENT_REFUSED" {
		t.Fatalf("finish %+v failure %+v", finish, finish.Failure)
	}
}

// TestLoaderCompositionKeepsAStoredKeyRotatableAcrossARestart pins DSH's "keeps
// a stored key writable and rotatable across a real restart": the second
// composition over the same harness home still resolves the provider's own file
// entry and can rotate it.
func TestLoaderCompositionKeepsAStoredKeyRotatableAcrossARestart(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	first := startMessagesServer(t, compositionSSE)
	boot := bootComposition(t, compositionOptions{withDynamic: true, baseURL: first.URL()})
	home := boot.home
	provider, _ := cordis.Get(boot.root, credentials.Key)
	ref, err := credentials.NewCredentialRef("DEEPSEEK_API_KEY")
	mustOK(t, err)
	mustOK(t, provider.Set(ref, "stored-by-ui"))
	info, err := provider.Describe(ref)
	mustOK(t, err)
	if !info.Configured || info.Source != "file" || !info.Writable {
		t.Fatalf("stored key info %+v", info)
	}
	boot.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
	if key := first.header(0).Get("x-api-key"); key != "stored-by-ui" {
		t.Fatalf("api key %q", key)
	}
	mustOK(t, boot.root.DisposeAll())

	second := startMessagesServer(t, compositionSSE)
	restarted := bootComposition(t, compositionOptions{withDynamic: true, baseURL: second.URL(), home: home, noCredentials: true})
	credentialsService, _ := cordis.Get(restarted.root, credentials.Key)
	resolved, err := credentialsService.Resolve(ref)
	mustOK(t, err)
	if resolved == nil || resolved.Value != "stored-by-ui" || resolved.Source != "file" {
		t.Fatalf("restored key %+v", resolved)
	}
	info, err = credentialsService.Describe(ref)
	mustOK(t, err)
	if !info.Configured || info.Source != "file" || !info.Writable {
		t.Fatalf("restored key info %+v", info)
	}
	mustOK(t, credentialsService.Set(ref, "rotated-after-restart"))
	restarted.request(t, &llm.GenerateOptions{Model: "deepseek-flash"})
	if key := second.header(0).Get("x-api-key"); key != "rotated-after-restart" {
		t.Fatalf("rotated api key %q", key)
	}
}

// TestLoaderCompositionDisablesARouteThroughTheProfilePatch pins the half of
// DSH's account-signout composition that the Go port still lacked: a route row
// disabled through the profile patch and reconciled by HMR stops being listed.
func TestLoaderCompositionDisablesARouteThroughTheProfilePatch(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	server := startMessagesServer(t, compositionSSE)
	composition := bootComposition(t, compositionOptions{baseURL: server.URL(), withDynamic: true})
	listed := func() bool {
		for _, provider := range composition.runtime.ListProviders() {
			if provider.ID == officialProvider {
				return true
			}
		}
		return false
	}
	if !listed() {
		t.Fatal("the composed route is not listed")
	}
	hmrService, _ := cordis.Get(composition.root, hmr.Key)
	if hmrService == nil {
		t.Fatal("the composed profile has no hmr service")
	}
	// Disabling the row returns while the loaders reconcile, exactly as the
	// plugin switch writes it.
	mustOK(t, os.WriteFile(composition.patch, []byte("- id: llm-deepseek\n  disabled: true\n"), 0o644))
	if _, err := hmr.RunExclusiveValue(hmrService, func() (hmr.ProfileReconciliation, error) {
		return hmrService.ReconcileProfile(nil)
	}); err != nil {
		t.Fatal(err)
	}
	if listed() {
		t.Fatal("a disabled route row is still listed")
	}
	mustOK(t, os.WriteFile(composition.patch, []byte("[]\n"), 0o644))
	if _, err := hmr.RunExclusiveValue(hmrService, func() (hmr.ProfileReconciliation, error) {
		return hmrService.ReconcileProfile(nil)
	}); err != nil {
		t.Fatal(err)
	}
	if !listed() {
		t.Fatal("the restored route row is not listed")
	}
}
