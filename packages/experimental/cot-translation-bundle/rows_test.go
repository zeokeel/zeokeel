// Port of DSH packages/experimental/cot-translation-bundle: the published
// cordis.patch.yml is this bundle's whole substance, so the tests pin the row
// table against the published patch and then mount those rows through the real
// Loader (compile-time registry) and drive the resulting
// `cotTranslation/*` Remote methods over the real Host transport
// (internal/gatewaytest).
//
// The composition adds the deployment rows the bundle layers over (the same
// services DSH's profiles start) plus two seams nothing under test exercises: an
// attachment store that never stores images and a read-only Session query. The
// anonymous endpoint is a loopback server, so no test touches the network.

package cottranslationbundle

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/workspacetest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	sessioncontroller "github.com/zeokeel/zeokeel/packages/api/session-controller"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	fileupload "github.com/zeokeel/zeokeel/packages/client/file-upload"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	agentloop "github.com/zeokeel/zeokeel/packages/core/agent-loop"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	toolregistrynative "github.com/zeokeel/zeokeel/packages/core/tool-registry-native"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	credentialslocal "github.com/zeokeel/zeokeel/packages/credentials/credentials-local"
	cottranslation "github.com/zeokeel/zeokeel/packages/experimental/client-ui-cot-translation"
	"github.com/zeokeel/zeokeel/packages/experimental/translator"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	authenticationtoken "github.com/zeokeel/zeokeel/packages/host/authentication-token"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// publishedPatch locates the published npm patch of this bundle.
func publishedPatch(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	repo := filepath.Join(filepath.Dir(file), "..", "..", "..")
	for _, candidate := range []string{
		filepath.Join(repo, "frontend", "node_modules", "@deepseek-ai", "dsh-experimental-cot-translation-bundle", "cordis.patch.yml"),
		filepath.Join(repo, "frontend", "dist", "bundles", "@deepseek-ai", "dsh-experimental-cot-translation-bundle", "cordis.patch.yml"),
	} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	t.Skipf("published DSH packages are not installed at %s", filepath.Join(repo, "frontend"))
	return ""
}

// patchInsert is one `insert` row of a published patch.
type patchInsert struct {
	ID     string         `yaml:"id"`
	Name   string         `yaml:"name"`
	Config map[string]any `yaml:"config"`
}

func TestRowsMatchThePublishedPatch(t *testing.T) {
	text, err := os.ReadFile(publishedPatch(t))
	if err != nil {
		t.Fatal(err)
	}
	var patch []struct {
		Insert []patchInsert `yaml:"insert"`
	}
	if err := yaml.Unmarshal(text, &patch); err != nil {
		t.Fatal(err)
	}
	if len(patch) != 1 || len(patch[0].Insert) != len(Rows) {
		t.Fatalf("published patch = %+v, Go table has %d rows", patch, len(Rows))
	}
	for index, row := range patch[0].Insert {
		want := Rows[index]
		if row.ID != want.ID || row.Name != want.Name {
			t.Fatalf("row %d = %s/%s, published %s/%s", index, want.ID, want.Name, row.ID, row.Name)
		}
		if len(row.Config) == 0 && len(want.Config) == 0 {
			continue
		}
		if !reflect.DeepEqual(row.Config, want.Config) {
			t.Fatalf("row %d config = %v, published %v", index, want.Config, row.Config)
		}
	}
}

func TestRowsHaveUniqueIDsNamesAndDeclaredOrder(t *testing.T) {
	if len(Rows) != 2 || Rows[0].Name != translator.PackageName || Rows[1].Name != cottranslation.PackageName {
		t.Fatalf("rows = %+v", Rows)
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, row := range Rows {
		if row.ID == "" || row.Name == "" {
			t.Fatalf("incomplete row: %+v", row)
		}
		if ids[row.ID] || names[row.Name] {
			t.Fatalf("duplicate row: %+v", row)
		}
		ids[row.ID], names[row.Name] = true, true
	}
	// The composer inserts the service before its consumer, and the consumer's
	// config is the bundle's only config (DSH plugin page preferences).
	if Rows[0].Config != nil {
		t.Fatalf("translator row config = %v", Rows[0].Config)
	}
	if !reflect.DeepEqual(Rows[1].Config, map[string]any{"provider": "bing", "targetLanguage": "auto"}) {
		t.Fatalf("cot-translation row config = %v", Rows[1].Config)
	}
	// Every row resolves through the compile-time registry this build links in,
	// with the DSH inject lists: the translator row is a service with no
	// dependencies, the UI row waits for the translator, the typert registry
	// and the session controller.
	injects := map[string][]string{
		Rows[0].Name: nil,
		Rows[1].Name: {translator.ServiceName, typertregistry.ServiceName, sessioncontroller.ServiceName},
	}
	for _, row := range Rows {
		factory, ok := registry.Lookup(row.Name)
		if !ok {
			t.Fatalf("%s is not registered", row.Name)
		}
		plugin := factory()
		if plugin == nil || plugin.Name() == "" {
			t.Fatalf("%s resolved to %v", row.Name, plugin)
		}
		var inject []string
		if injector, ok := plugin.(interface{ Inject() []string }); ok {
			inject = injector.Inject()
		}
		if !slices.Equal(inject, injects[row.Name]) {
			t.Fatalf("%s inject = %v, want %v", row.Name, inject, injects[row.Name])
		}
	}
}

// seamPlugin provides one service the deployment needs as a stand-in.
type seamPlugin struct {
	name    string
	provide func(ctx cordis.Context) error
}

func (p seamPlugin) Name() string { return p.name }

func (p seamPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.provide(ctx) }

// readOnlyQuery serves real stored-Session reads; full-text search is unexpected.
type readOnlyQuery struct{}

func (readOnlyQuery) SearchSessions(context.Context, sessionquery.SessionSearchRequest) (sessionquery.SessionSearchPage[sessionquery.SessionSearchHit], error) {
	return sessionquery.SessionSearchPage[sessionquery.SessionSearchHit]{}, errors.New("Unexpected full-text Session search")
}

func (readOnlyQuery) SearchEvents(context.Context, sessionquery.SessionEventSearchRequest) (sessionquery.SessionEventSearchPage, error) {
	return sessionquery.SessionEventSearchPage{}, errors.New("Unexpected full-text event search")
}

// noAttachments is the attachment store stand-in; translation never stores images.
type noAttachments struct{ attachment.Unsupported }

func (noAttachments) ImageLimits() attachment.ImageAttachmentLimits {
	return attachment.ImageAttachmentLimits{MaxImageBytes: 4 << 20, MaxImagesPerMessage: 10, MaxMessageImageBytes: 16 << 20,
		MaxImagePixels: 4096 * 4096, MaxImageDimension: 4096, MediaTypes: []attachment.ImageMediaType{"image/png"}}
}

func (noAttachments) ValidateImage(attachment.SaveImageAttachment) error {
	return errors.New("unexpected image validation")
}

func (noAttachments) SaveImages([]attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	return nil, errors.New("unexpected image save")
}

func (noAttachments) SaveImage(attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	return attachment.ImageAttachmentRef{}, errors.New("unexpected image save")
}

func (noAttachments) ReadImage(context.Context, attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return attachment.StoredImageAttachment{}, errors.New("unexpected image read")
}

// endpointRecorder captures the anonymous provider requests the composition sends.
type endpointRecorder struct {
	mu     sync.Mutex
	bodies []string
	urls   []string
}

func (r *endpointRecorder) record(url, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.urls = append(r.urls, url)
	r.bodies = append(r.bodies, body)
}

func (r *endpointRecorder) requests() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.urls...), append([]string{}, r.bodies...)
}

// bundleHost is one Loader-composed application with the bundle's rows.
type bundleHost struct {
	host     *gatewaytest.Host
	loader   *loader.Loader
	recorder *endpointRecorder
}

// seamBuiltins are the `cordis:<name>` rows the deployment seams resolve to;
// every other row name resolves through the compile-time registry.
func seamBuiltins() map[string]registry.Factory {
	return map[string]registry.Factory{
		"test-attachments": func() cordis.Plugin {
			return seamPlugin{name: "test-attachments", provide: func(ctx cordis.Context) error {
				_, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(&noAttachments{}))
				return err
			}}
		},
		"test-session-query": func() cordis.Plugin {
			return seamPlugin{name: "test-session-query", provide: func(ctx cordis.Context) error {
				engine, err := sessionquery.NewSessionQueryEngine(ctx, sessionquery.Config{}, readOnlyQuery{})
				if err != nil {
					return err
				}
				return engine.Provide()
			}}
		},
	}
}

func bundleFixture(t *testing.T) *bundleHost {
	t.Helper()
	recorder := &endpointRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		recorder.record(r.URL.String(), string(body))
		w.Header().Set("content-type", "application/json")
		_, _ = io.WriteString(w, `[{"translations":[{"text":"翻译后的推理","to":"zh-Hans"}]}]`)
	}))
	t.Cleanup(server.Close)
	home := t.TempDir()
	workspace := t.TempDir()
	sessions := filepath.Join(t.TempDir(), "sessions")
	dir := t.TempDir()

	builtins := seamBuiltins()
	rows := []map[string]any{
		{"id": "webserver", "name": webserver.PackageName, "config": map[string]any{"host": "127.0.0.1", "port": 0}},
		{"id": "credentials", "name": credentialslocal.PackageName,
			"config": map[string]any{"path": filepath.Join(home, ".credentials.yaml"), "watch": false}},
		{"id": "connection", "name": connection.PackageName},
		{"id": "authentication", "name": authenticationtoken.PackageName},
		{"id": "typert", "name": typertregistry.PackageName},
		{"id": "gateway", "name": gateway.PackageName},
		{"id": "session", "name": session.PackageName},
		{"id": "projections", "name": sessionprojection.PackageName},
		{"id": "agents", "name": agent.PackageName},
		{"id": "llm", "name": llm.PackageName},
		{"id": "system-prompt", "name": systemprompt.PackageName, "config": map[string]any{"includeHarnessIdentity": false}},
		{"id": "tools", "name": tools.PackageName},
		{"id": "native", "name": toolregistrynative.PackageName},
		{"id": "agent-loop", "name": agentloop.PackageName, "config": map[string]any{"agents": []any{}}},
		{"id": "commands", "name": commands.PackageName},
		{"id": "fs", "name": fslocal.PackageName, "config": map[string]any{"cwd": workspace}},
		{"id": "remote-access", "name": remoteaccess.PackageName},
		{"id": "default-model", "name": agentdefaultmodel.PackageName,
			"config": map[string]any{"provider": "unused", "model": "unused"}},
		{"id": "attachments", "name": "cordis:test-attachments"},
		{"id": "persistence", "name": sessionpersistencejsonl.PackageName,
			"config": map[string]any{"root": sessions, "compression": "none"}},
		{"id": "session-query", "name": "cordis:test-session-query"},
		{"id": "file-upload", "name": fileupload.PackageName},
		{"id": "workspace", "name": "cordis:test-workspace-registry"},
		{"id": "session-controller", "name": sessioncontroller.PackageName},
	}
	builtins["test-workspace-registry"] = func() cordis.Plugin { return workspacetest.Plugin{} }
	// The patch rows come from the package's own table; the Loader resolves both
	// names through the registry. The translator's endpoint config is this
	// test's only deviation from the published patch: it points both anonymous
	// protocols at the loopback recorder so the journey stays offline.
	rows = append(rows,
		map[string]any{"id": Rows[0].ID, "name": Rows[0].Name, "config": map[string]any{
			"bingEndpoint": server.URL + "/bing", "googleEndpoint": server.URL + "/google"}},
		map[string]any{"id": Rows[1].ID, "name": Rows[1].Name, "config": Rows[1].Config},
	)
	document, err := yaml.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "cordis.yml")
	if err := os.WriteFile(path, document, 0o600); err != nil {
		t.Fatal(err)
	}

	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{
		BaseDir:  dir,
		Builtins: builtins,
		Lookup:   registry.Lookup,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, path, nil); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	return &bundleHost{loader: l, recorder: recorder, host: login(t, root, home)}
}

// login starts the composed webserver and authenticates one client, exactly as
// the real launch path does (internal/gatewaytest's login flow).
func login(t *testing.T, root cordis.Context, home string) *gatewaytest.Host {
	t.Helper()
	info, err := webserver.Launch(root)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(info.LoginURL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	setCookie := response.Header.Get("Set-Cookie")
	if response.StatusCode != 303 || !strings.HasPrefix(setCookie, "dsh-auth-") {
		t.Fatalf("login: %d %v", response.StatusCode, response.Header)
	}
	return &gatewaytest.Host{Root: root, Home: home, Info: info, Cookie: strings.SplitN(setCookie, ";", 2)[0]}
}

// entries walks the Loader tree: the include row owns the profile's rows as its
// subtree, so entry ids carry the include prefix and only the local id is the
// patch's id.
func (h *bundleHost) entries() []*loader.Entry { return h.loader.Entries() }

// entry returns the Loader entry for one patch row id.
func (h *bundleHost) entry(t *testing.T, id string) *loader.Entry {
	t.Helper()
	for _, entry := range h.entries() {
		if entry.LocalID() == id {
			return entry
		}
	}
	t.Fatalf("no Loader entry %s", id)
	return nil
}

// plainConfig renders a config value for comparison: a config object read from
// YAML is an ordered session-format object (D12), so it reads as the plain
// object with the same members. Every member and value is still compared.
func plainConfig(value any) any {
	switch x := value.(type) {
	case *sf.Object:
		if x == nil {
			return nil
		}
		out := make(map[string]any, x.Len())
		x.Range(func(key string, item sf.Value) bool {
			out[key] = plainConfig(item)
			return true
		})
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for key, item := range x {
			out[key] = plainConfig(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for index, item := range x {
			out[index] = plainConfig(item)
		}
		return out
	}
	return value
}

func TestBundleRowsParseAndActivateUnderTheRealLoader(t *testing.T) {
	h := bundleFixture(t)
	for _, entry := range h.entries() {
		if entry.Disabled() || entry.IsGroup() {
			continue
		}
		if entry.Unresolved() {
			t.Fatalf("entry %s (%s) did not resolve", entry.LocalID(), entry.Name())
		}
		if !entry.Active() {
			t.Fatalf("entry %s (%s) did not activate", entry.LocalID(), entry.Name())
		}
	}
	// Both patch rows keep the published identity and the bundle's config.
	service := h.entry(t, Rows[0].ID)
	if service.Name() != Rows[0].Name {
		t.Fatalf("translator row = %s", service.Name())
	}
	preferences := h.entry(t, Rows[1].ID)
	if preferences.Name() != Rows[1].Name {
		t.Fatalf("cot-translation row = %s", preferences.Name())
	}
	// The row's raw config keeps the ordered session-format object the YAML
	// patch produced (D12); rendering it plainly compares members and values
	// against the Go row table. The config is keyed by field name, not by a
	// tool or preset table, so member order does not decide it.
	if got, want := plainConfig(preferences.Options().Config()), plainConfig(Rows[1].Config); !reflect.DeepEqual(got, want) {
		t.Fatalf("cot-translation config = %v", got)
	}
	if _, ok := cordis.Get(h.host.Root, translator.Key); !ok {
		t.Fatal("translator service is not provided")
	}
	if _, ok := cordis.Get(h.host.Root, cottranslation.Key); !ok {
		t.Fatal("cotTranslation service is not provided")
	}
}

func TestRemoteLimitsReadsTheComposedPreferences(t *testing.T) {
	h := bundleFixture(t)
	status, body := h.host.Call(t, "cotTranslation/limits", `{}`)
	want := gatewaytest.Value(`{"maxTextChars":4000,"preferences":{"provider":"bing","targetLanguage":"auto"},"availableProviders":["bing","google"]}`)
	if status != 200 || body != want {
		t.Fatalf("%d %s", status, body)
	}
}

func TestRemoteTranslateUsesTheComposedTranslator(t *testing.T) {
	h := bundleFixture(t)
	status, body := h.host.Call(t, "cotTranslation/translate", `{"request":{"text":"Reasoning shown to the reader","targetLanguage":"zh"}}`)
	if status != 200 || body != gatewaytest.Value(`"翻译后的推理"`) {
		t.Fatalf("%d %s", status, body)
	}
	urls, bodies := h.recorder.requests()
	if len(urls) != 1 || len(bodies) != 1 {
		t.Fatalf("%v %v", urls, bodies)
	}
	// DSH's Bing route: `from` omitted for automatic detection, the normalized
	// Chinese target, and a single-element JSON body carrying the fragment.
	if !strings.HasSuffix(urls[0], "/bing?to=zh-Hans&isEnterpriseClient=false") {
		t.Fatal(urls[0])
	}
	if bodies[0] != `["Reasoning shown to the reader"]` {
		t.Fatal(bodies[0])
	}
	// A provider the bundle's config does not select is redacted, not dispatched.
	status, body = h.host.Call(t, "cotTranslation/translate", `{"request":{"text":"x","targetLanguage":"zh","provider":"google"}}`)
	if strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"code":"cotTranslation/failed"`) {
		t.Fatalf("%d %s", status, body)
	}
	if urls, _ := h.recorder.requests(); len(urls) != 1 {
		t.Fatalf("dispatched %v", urls)
	}
}
