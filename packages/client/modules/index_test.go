// Port of DSH packages/client/modules/tests/node-half.client.spec.ts (the
// Host half). The Loader is a fake EntrySource and packages live in an
// fstest.MapFS, as DSH's spec fakes `ctx.loader` over a temporary
// node_modules tree. Browser-half assertions (running the facade in a VM,
// createClientModuleSystem) belong to the browser bundle and are not ported;
// the facade script is compared byte-for-byte instead.

package modules

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/frontend"
	"github.com/zeokeel/zeokeel/internal/buildinfo"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

const modulesID = ClientModulesID
const uiRendererID = "@deepseek-ai/dsh-client-ui-renderer"

func comboRef(ids []string, rev string) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = id + "/client.js"
	}
	return "plugins/??" + strings.Join(parts, ",") + "&rev=" + rev
}

var clientJS = regexp.MustCompile(`/client\.js(,|&rev=)`)

func mapURL(u string) string { return clientJS.ReplaceAllString(u, "/client.js.map$1") }

type fixture struct {
	mu      sync.Mutex
	fs      fstest.MapFS
	names   []string
	extra   map[string]map[string]any
	scans   int
	failing []error
}

func newFixture() *fixture {
	return &fixture{fs: fstest.MapFS{}, extra: map[string]map[string]any{}}
}

// writePackage creates a package whose client export points at the returned path.
func (f *fixture) writePackage(name string, metadata map[string]any) string {
	if metadata == nil {
		metadata = map[string]any{"dsh": map[string]any{"client": map[string]any{"platform": "web"}}}
	}
	manifest := map[string]any{
		"name":    name,
		"exports": map[string]any{"./client": "./lib/client.js", "./package.json": "./package.json"},
	}
	for k, v := range metadata {
		manifest[k] = v
	}
	data, _ := json.Marshal(manifest)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fs["dist/packages/"+name+"/package.json"] = &fstest.MapFile{Data: data}
	return "dist/packages/" + name + "/lib/client.js"
}

func (f *fixture) writeFile(path, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fs[path] = &fstest.MapFile{Data: []byte(content)}
}

func (f *fixture) removeFile(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.fs, path)
}

// writeBuiltPackage creates a built package with the supplied client declaration.
func (f *fixture) writeBuiltPackage(name string, client map[string]any) string {
	decl := map[string]any{"platform": "web"}
	for k, v := range client {
		decl[k] = v
	}
	clientPath := f.writePackage(name, map[string]any{"dsh": map[string]any{"client": decl}})
	f.writeFile(clientPath, "module.exports = {}\n")
	return clientPath
}

func (f *fixture) setNames(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append([]string(nil), names...)
}

func (f *fixture) source() EntrySource {
	return func() ([]LoaderEntry, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.scans++
		if len(f.failing) > 0 {
			err := f.failing[0]
			f.failing = f.failing[1:]
			if err != nil {
				return nil, err
			}
		}
		var out []LoaderEntry
		for _, name := range f.names {
			options := map[string]any{"id": name, "name": name}
			for k, v := range f.extra[name] {
				options[k] = v
			}
			out = append(out, LoaderEntry{ID: name, Name: name, Started: true, BaseURL: "file:///profile/", Options: options})
		}
		return out, nil
	}
}

func (f *fixture) construct(t *testing.T, names ...string) (*ClientModuleRegistry, error) {
	t.Helper()
	f.setNames(names...)
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return New(root, Options{Entries: f.source(), FS: f.fs, Release: &WebBootRelease{Version: "test"}})
}

func (f *fixture) mustConstruct(t *testing.T, names ...string) *ClientModuleRegistry {
	t.Helper()
	r, err := f.construct(t, names...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func get(r *ClientModuleRegistry, ref string) BundleResponse {
	return r.FetchBundle(http.MethodGet, "/"+strings.TrimPrefix(ref, "/"), "")
}

func graphIDs(g WebBootGraph) []string {
	ids := make([]string, len(g.Entries))
	for i, e := range g.Entries {
		ids[i] = e.ID
	}
	return ids
}

func bootGraph() WebBootGraph {
	return WebBootGraph{
		Rev: "graph",
		Entries: []WebBootEntry{
			{ID: modulesID, URL: comboRef([]string{modulesID}, "m"), Rev: "m"},
			{ID: uiRendererID, URL: comboRef([]string{uiRendererID}, "r"), Rev: "r"},
		},
		Batches: []WebBootBatch{
			{Phase: PhaseBootstrap, URL: comboRef([]string{modulesID}, "boot"), Rev: "boot", Entries: []string{modulesID}},
			{Phase: PhaseApplication, URL: comboRef([]string{uiRendererID}, "app"), Rev: "app", Entries: []string{uiRendererID}},
		},
	}
}

// dshQueueScript is DSH's bootInjections() queue text with the bootstrap id substituted.
const dshQueueScript = `(()=>{
const pendingQueue=[]
window.__ModuleLoader__={
  mode:"queue",
  pendingQueue,
  load(registration){pendingQueue.push(registration)},
  create(options){
    if(this.mode!=="queue")throw new Error("client-modules: window.__ModuleLoader__.create called after module-system boot")
    const index=pendingQueue.findIndex(registration=>registration.id==="@deepseek-ai/dsh-client-modules")
    const registration=pendingQueue[index]
    if(registration===undefined)throw new Error("client-modules: HTML did not preload @deepseek-ai/dsh-client-modules/client.js")
    pendingQueue.splice(index,1)
    const exports=registration.factory(specifier=>{
      throw new Error('client-modules: @deepseek-ai/dsh-client-modules/client.js requested external "'+specifier+'" before the module system existed')
    })
    if(typeof exports!=="object"||exports===null||typeof exports.createClientModuleSystem!=="function"||typeof exports.apply!=="function"){
      throw new Error("client-modules: @deepseek-ai/dsh-client-modules/client.js did not export the bootstrap module face")
    }
    return exports.createClientModuleSystem(this,{id:registration.id,exports},options)
  }
}
})()`

func TestHTMLBootstrapFacadePrecedesPreloadsAndGraph(t *testing.T) {
	graph := bootGraph()
	rows := BootInjections(graph)
	if rows[0].Kind != webserver.KindScript || rows[0].Placement != webserver.PlacementHead || rows[0].Text != dshQueueScript {
		t.Fatalf("queue row %+v", rows[0])
	}
	html, err := webserver.RenderIndexInjections(`<html><head></head><body><script type="module" src="/index.js"></script></body></html>`, rows)
	if err != nil {
		t.Fatal(err)
	}
	appURL := strings.ReplaceAll(graph.Batches[1].URL, "&", "&amp;")
	bootURL := strings.ReplaceAll(graph.Batches[0].URL, "&", "&amp;")
	positions := []int{
		strings.Index(html, "window.__ModuleLoader__="),
		strings.Index(html, `<link rel="preload" as="script" href="`+appURL+`">`),
		strings.Index(html, `<script src="`+bootURL+`"></script>`),
		strings.Index(html, `globalThis["__DSH_BOOT__"] = `),
		strings.Index(html, `<script type="module" src="/index.js"></script>`),
	}
	for i, p := range positions {
		if p < 0 || (i > 0 && p <= positions[i-1]) {
			t.Fatalf("order %v in %s", positions, html)
		}
	}
	if last := rows[len(rows)-1]; last.Kind != webserver.KindGlobal || last.Name != "__DSH_BOOT__" {
		t.Fatalf("last row %+v", last)
	}
}

func TestPreloadsEveryApplicationCombo(t *testing.T) {
	graph := bootGraph()
	second := "@fixture/second-application-combo"
	secondURL := comboRef([]string{second}, "app-2")
	graph.Entries = append(graph.Entries, WebBootEntry{ID: second, URL: comboRef([]string{second}, "row-2"), Rev: "row-2"})
	graph.Batches = append(graph.Batches, WebBootBatch{Phase: PhaseApplication, URL: secondURL, Rev: "app-2", Entries: []string{second}})
	var preloads []string
	for _, row := range BootInjections(graph) {
		if row.Kind == webserver.KindScriptPreload {
			preloads = append(preloads, row.Src)
		}
	}
	if strings.Join(preloads, " ") != graph.Batches[1].URL+" "+secondURL {
		t.Fatalf("preloads %v", preloads)
	}
}

func TestPublishesReleaseInEveryComposedGraph(t *testing.T) {
	f := newFixture()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	r, err := New(root, Options{Entries: f.source(), FS: f.fs, Release: &WebBootRelease{Version: "0.2.3-alpha.3", Commit: "abc1234"}})
	if err != nil {
		t.Fatal(err)
	}
	graph := r.Graph()
	data, _ := json.Marshal(graph)
	wire, _ := decodeJSON(data)
	manifest, err := ParseBootManifest(wire)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Release == nil || *manifest.Release != (WebBootRelease{Version: "0.2.3-alpha.3", Commit: "abc1234"}) {
		t.Fatalf("release %+v", manifest.Release)
	}
	// Default: the embedded published release identity — this package's version
	// plus the commit the published client build fixed into its Host artifact
	// (DSH `process.env.DSH_CLIENT_COMMIT_HASH`).
	r2, err := New(root, Options{Entries: f.source()})
	if err != nil {
		t.Fatal(err)
	}
	published := buildinfo.FromFrontend(frontend.FS, buildinfo.FrontendDir)
	if got := r2.Graph().Release; got == nil || got.Version != published.Version || got.Commit != published.Commit {
		t.Fatalf("default release %+v, want %+v", got, published)
	}
	if published.Version == "" || published.Commit == "" {
		t.Fatalf("the embedded frontend publishes no release identity: %+v", published)
	}
}

func TestEnumeratesLoaderEntriesOncePerBatch(t *testing.T) {
	f := newFixture()
	names := []string{"@fixture/scan-first", "@fixture/scan-second", "@fixture/scan-retained"}
	for _, n := range names {
		f.writeBuiltPackage(n, nil)
	}
	r := f.mustConstruct(t, names...)
	if f.scans != 2 {
		t.Fatalf("scans %d", f.scans)
	}
	if len(r.Graph().Entries) != 3 {
		t.Fatalf("entries %v", graphIDs(r.Graph()))
	}
	f.scans = 0
	f.setNames(names[2])
	r.MarkDirty(names[0])
	r.MarkDirty(names[1], names[0])
	r.Flush()
	if got := graphIDs(r.Graph()); len(got) != 1 || got[0] != names[2] {
		t.Fatalf("graph %v", got)
	}
	if f.scans < 1 || f.scans > 2 {
		t.Fatalf("scans %d", f.scans)
	}
	for _, n := range names[:2] {
		if _, ok := r.ClientPath(n); ok {
			t.Fatalf("%s retained", n)
		}
	}
	f.scans = 0
	r.Flush()
	if f.scans != 0 {
		t.Fatalf("an empty batch enumerated %d times", f.scans)
	}
	empty := newFixture()
	er := empty.mustConstruct(t)
	if len(er.Graph().Entries) != 0 || empty.scans != 1 {
		t.Fatalf("empty: %v scans %d", graphIDs(er.Graph()), empty.scans)
	}
}

func TestKeepsSharedSourceUntilLastEntryUnloads(t *testing.T) {
	f := newFixture()
	name := "@fixture/shared-source-owners"
	f.writeBuiltPackage(name, nil)
	r := f.mustConstruct(t, name, name)
	initial := r.Graph()
	f.setNames(name)
	r.MarkDirty(name)
	r.Flush()
	if r.Graph().Rev != initial.Rev {
		t.Fatal("graph changed")
	}
	f.setNames()
	r.MarkDirty(name)
	r.Flush()
	if len(r.Graph().Entries) != 0 {
		t.Fatal("row retained")
	}
}

func TestActivationEnumerationFailureIsCompositionError(t *testing.T) {
	f := newFixture()
	f.writeBuiltPackage("@fixture/failed-activation-scan", nil)
	f.failing = []error{nil, errors.New("Loader enumeration failed")}
	_, err := f.construct(t, "@fixture/failed-activation-scan")
	var composition *ClientPackageCompositionError
	if !errors.As(err, &composition) {
		t.Fatalf("err %v", err)
	}
}

func TestRetainsGraphWhenEnumerationThrows(t *testing.T) {
	f := newFixture()
	names := []string{"@fixture/failed-scan-first", "@fixture/failed-scan-second", "@fixture/failed-scan-retained"}
	for _, n := range names {
		f.writeBuiltPackage(n, nil)
	}
	r := f.mustConstruct(t, names...)
	initial := r.Graph()
	f.setNames(names[2])
	f.failing = []error{errors.New("Loader enumeration failed")}
	var warned []error
	r.MarkDirty(names[0], names[1])
	r.flush(func(err error) { warned = append(warned, err) })
	if len(warned) != 1 || warned[0].Error() != "Loader enumeration failed" {
		t.Fatalf("warned %v", warned)
	}
	if r.Graph().Rev != initial.Rev {
		t.Fatal("graph changed after a failed enumeration")
	}
	r.MarkDirty(names[0], names[1])
	r.Flush()
	if got := graphIDs(r.Graph()); len(got) != 1 || got[0] != names[2] {
		t.Fatalf("graph %v", got)
	}
}

func TestRejectsDistinctActiveLoaderSources(t *testing.T) {
	f := newFixture()
	name := "@fixture/two-sources"
	f.writeBuiltPackage(name, nil)
	f.setNames(name)
	src := f.source()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	_, err := New(root, Options{FS: f.fs, Entries: func() ([]LoaderEntry, error) {
		entries, _ := src()
		second := entries[0]
		second.BaseURL = "file:///overlay/"
		return append(entries, second), nil
	}})
	if err == nil || !strings.Contains(err.Error(), "client-modules: package @fixture/two-sources resolves from multiple active Loader sources: \"@fixture/two-sources\" from file:///profile/, \"@fixture/two-sources\" from file:///overlay/; remove one entry") {
		t.Fatalf("err %v", err)
	}
}

func TestGroupsMissingBundlesUnderOneInstruction(t *testing.T) {
	f := newFixture()
	f.writePackage("@fixture/missing-a", nil)
	f.writePackage("@fixture/missing-b", nil)
	f.writePackage("@fixture/bad-export", map[string]any{"dsh": map[string]any{"client": map[string]any{"platform": "web"}}, "exports": map[string]any{"./client": 1}})
	_, err := f.construct(t, "@fixture/missing-a", "@fixture/missing-b", "@fixture/bad-export")
	want := strings.Join([]string{
		"client-modules: 3 client packages failed to compose:",
		"  client bundles not found; run `pnpm run build` before launch:",
		"    - package: @fixture/missing-a",
		"      path: dist/packages/@fixture/missing-a/lib/client.js",
		"    - package: @fixture/missing-b",
		"      path: dist/packages/@fixture/missing-b/lib/client.js",
		"  other failures:",
		"    - client-modules: @fixture/bad-export exports[\"./client\"] must be a string or an object with a string default",
	}, "\n")
	if err == nil || err.Error() != want {
		t.Fatalf("err:\n%v\nwant:\n%s", err, want)
	}
}

func TestSkipsBuiltinsSubpathsHostOnlyAndDisabledRows(t *testing.T) {
	f := newFixture()
	f.writeBuiltPackage("@fixture/browser", nil)
	f.writePackage("@fixture/host-only", map[string]any{})
	f.writeBuiltPackage("@fixture/disabled", nil)
	f.writeBuiltPackage("@fixture/pending-host", nil)
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	r, err := New(root, Options{FS: f.fs, Entries: func() ([]LoaderEntry, error) {
		base := "file:///profile/"
		return []LoaderEntry{
			{ID: "include", Name: "cordis:include", Started: true, BaseURL: base},
			{ID: "sub", Name: "@fixture/browser/sub", Started: true, BaseURL: base},
			{ID: "host", Name: "@fixture/host-only", Unresolved: true, BaseURL: base},
			{ID: "off", Name: "@fixture/disabled", Unresolved: true, Disabled: true, BaseURL: base},
			// A resolved row that has not started (never activated) is not a source.
			{ID: "never", Name: "@fixture/pending-host", BaseURL: base},
			// A browser-only row: enabled and unresolved.
			{ID: "browser", Name: "@fixture/browser", Unresolved: true, BaseURL: base},
		}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := graphIDs(r.Graph()); len(got) != 1 || got[0] != "@fixture/browser" {
		t.Fatalf("graph %v", got)
	}
}

func TestFallsBackToGeneratedFileMapWhenAuthoredMapIsMalformed(t *testing.T) {
	f := newFixture()
	name := "@fixture/malformed-map"
	clientPath := f.writeBuiltPackage(name, nil)
	f.writeFile(clientPath, "module.exports = {}\n//# sourceMappingURL=client.js.map")
	f.writeFile(clientPath+".map", `{"version":3,"sources":[1]}`)
	r := f.mustConstruct(t, name)
	row := r.Graph().Entries[0]
	answer := get(r, mapURL(row.URL))
	if answer.Status != 200 {
		t.Fatalf("status %d", answer.Status)
	}
	want := `{"version":3,"file":"client.js","sections":[{"offset":{"line":0,"column":0},"map":{"version":3,"names":[],"sources":["/plugins/@fixture/malformed-map/client.js"],"sourcesContent":["module.exports = {}\n"],"mappings":"AAAA"}}]}` + "\n"
	if string(answer.Body) != want {
		t.Fatalf("map %s", answer.Body)
	}
}

func TestIdentityMapsWithoutAuthoredMaps(t *testing.T) {
	f := newFixture()
	a, b := "@fixture/identity-a", "@fixture/identity-b"
	f.writeFile(f.writePackage(a, nil), "one\ntwo\n//# sourceURL=dsh-worker/a.js\n")
	f.writeFile(f.writePackage(b, nil), "three")
	r := f.mustConstruct(t, a, b)
	batch := r.Graph().Batches[0]
	script := get(r, batch.URL)
	wantScript := "one\ntwo\n;\nthree\n;\n//# sourceMappingURL=??" + a + "/client.js.map," + b + "/client.js.map&rev=" + batch.Rev + "\n"
	if string(script.Body) != wantScript || script.Header.Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatalf("script %q", script.Body)
	}
	m := get(r, mapURL(batch.URL))
	want := `{"version":3,"file":"client.js","sections":[` +
		`{"offset":{"line":0,"column":0},"map":{"version":3,"names":[],"sources":["/dsh-worker/a.js"],"sourcesContent":["one\ntwo\n"],"mappings":"AAAA;AACA"}},` +
		`{"offset":{"line":3,"column":0},"map":{"version":3,"names":[],"sources":["/plugins/` + b + `/client.js"],"sourcesContent":["three\n"],"mappings":"AAAA"}}]}` + "\n"
	if string(m.Body) != want {
		t.Fatalf("map\n%s\nwant\n%s", m.Body, want)
	}
}

func TestServesSourceMapBesideRegisteredBundle(t *testing.T) {
	f := newFixture()
	name := "@fixture/source-map"
	clientPath := f.writeBuiltPackage(name, nil)
	f.writeFile(clientPath, "module.exports = {}\n//# sourceMappingURL=client.js.map")
	f.writeFile(clientPath+".map", `{"version":3,"names":[],"mappings":"AAAA","sources":["../../../packages/client/demo/src/index.tsx","https://cdn.example.test/library.js"]}`+"\n")
	r := f.mustConstruct(t, name)
	row := r.Graph().Entries[0]
	single := get(r, row.URL)
	if !strings.Contains(string(single.Body), "sourceMappingURL="+strings.TrimPrefix(mapURL(row.URL), "plugins/")) {
		t.Fatalf("script %s", single.Body)
	}
	m := get(r, mapURL(row.URL))
	if m.Status != 200 || m.Header.Get("Content-Type") != "application/json; charset=utf-8" || m.Header.Get("Cache-Control") != immutableCache {
		t.Fatalf("map %+v", m)
	}
	want := `{"version":3,"file":"client.js","sections":[{"offset":{"line":0,"column":0},"map":{"version":3,"names":[],"mappings":"AAAA","sources":["/packages/client/demo/src/index.tsx","https://cdn.example.test/library.js"]}}]}` + "\n"
	if string(m.Body) != want {
		t.Fatalf("map %s", m.Body)
	}
	batch := r.Graph().Batches[0]
	if batch.Phase != PhaseApplication || len(batch.Entries) != 1 || batch.Entries[0] != name {
		t.Fatalf("batch %+v", batch)
	}
	if head := r.FetchBundle(http.MethodHead, "/"+batch.URL, ""); head.Status != 200 || head.Body != nil {
		t.Fatalf("head %+v", head)
	}
	if post := r.FetchBundle(http.MethodPost, "/"+batch.URL, ""); post.Status != 405 {
		t.Fatalf("post %d", post.Status)
	}
	stale := strings.Replace(row.URL, "rev="+row.Rev, "rev=stale", 1)
	if get(r, stale).Status != 404 {
		t.Fatal("stale rev served")
	}
	// A rebuilt bundle gets a new rev, and its map reads the new authored map.
	f.writeFile(clientPath, "module.exports = { generation: 2 }\n")
	f.writeFile(clientPath+".map", `{"version":3,"names":[],"mappings":"AAAA","sources":["src/changed.tsx"]}`)
	var rebuilt []string
	r.OnRebuilt(func(id, rev string) { rebuilt = append(rebuilt, id+"@"+rev) })
	changes := 0
	r.OnGraphChanged(func() { changes++ })
	next, ok, err := r.Rebuilt(name)
	if err != nil || !ok || next == row.Rev || len(rebuilt) != 1 || changes != 1 {
		t.Fatalf("rebuilt %s %v %v %v %d", next, ok, err, rebuilt, changes)
	}
	nextRow := r.Graph().Entries[0]
	nm := get(r, mapURL(nextRow.URL))
	if !strings.Contains(string(nm.Body), `"sources":["/plugins/@fixture/source-map/src/changed.tsx"]`) {
		t.Fatalf("next map %s", nm.Body)
	}
	// Identical artifacts keep the graph and notify nobody.
	if again, _, _ := r.Rebuilt(name); again != next || changes != 1 {
		t.Fatalf("unchanged rebuild %s %d", again, changes)
	}
	// One prior batch generation survives a rebuild recomposition.
	if get(r, batch.URL).Status != 200 {
		t.Fatal("prior batch generation dropped")
	}
}

func TestPreservesRevisionsAcrossRegistryRestartsAndScanOrder(t *testing.T) {
	f := newFixture()
	a, b := "@fixture/rev-a", "@fixture/rev-b"
	f.writeBuiltPackage(a, nil)
	f.writeBuiltPackage(b, nil)
	first := f.mustConstruct(t, a, b).Graph()
	second := f.mustConstruct(t, b, a).Graph()
	revs := map[string]string{}
	for _, e := range first.Entries {
		revs[e.ID] = e.Rev
	}
	for _, e := range second.Entries {
		if revs[e.ID] != e.Rev {
			t.Fatalf("rev of %s changed", e.ID)
		}
	}
	again := f.mustConstruct(t, a, b).Graph()
	if again.Rev != first.Rev {
		t.Fatal("graph rev unstable across restarts")
	}
}

func TestSplitsStartupCombosBeforeMapURLExceeds3KiB(t *testing.T) {
	f := newFixture()
	var names []string
	for i := 0; i < 48; i++ {
		name := fmt.Sprintf("@fixture/combo-url-%03d-%s", i, strings.Repeat("x", 40))
		names = append(names, name)
		f.writeBuiltPackage(name, nil)
	}
	r := f.mustConstruct(t, names...)
	var batches []WebBootBatch
	for _, b := range r.Graph().Batches {
		if b.Phase == PhaseApplication {
			batches = append(batches, b)
		}
	}
	if len(batches) < 2 {
		t.Fatalf("batches %d", len(batches))
	}
	var all []string
	for _, b := range batches {
		all = append(all, b.Entries...)
		if len(b.URL) > 3*1024 || len(mapURL(b.URL)) > 3*1024 {
			t.Fatalf("url too long: %d", len(mapURL(b.URL)))
		}
		if get(r, b.URL).Status != 200 || get(r, mapURL(b.URL)).Status != 200 {
			t.Fatal("batch not served")
		}
	}
	if strings.Join(all, ",") != strings.Join(names, ",") {
		t.Fatal("batches reorder entries")
	}
	for i := 0; i < len(batches)-1; i++ {
		entries := append(append([]string(nil), batches[i].Entries...), batches[i+1].Entries[0])
		if len(mapURL(comboRef(entries, strings.Repeat("0", 12)))) <= 3*1024 {
			t.Fatal("a batch was split early")
		}
	}
}

func TestServesPackageLocalChunkOnlyAtVersionedURL(t *testing.T) {
	f := newFixture()
	name := "@fixture/chunked"
	clientPath := f.writeBuiltPackage(name, nil)
	r := f.mustConstruct(t, name)
	row := r.Graph().Entries[0]
	chunk := "plugins/" + name + "/client.terminal.js?rev=" + row.Rev
	if get(r, chunk).Status != 404 {
		t.Fatal("missing chunk served")
	}
	f.writeFile(strings.TrimSuffix(clientPath, "client.js")+"client.terminal.js", "module.exports = { marker: \"terminal loaded\" }\n")
	if head := r.FetchBundle(http.MethodHead, "/"+chunk, ""); head.Status != 200 || head.Body != nil {
		t.Fatalf("head %+v", head)
	}
	answer := get(r, chunk)
	if answer.Status != 200 || !strings.Contains(string(answer.Body), "terminal loaded") ||
		!strings.Contains(string(answer.Body), "sourceMappingURL=client.terminal.js.map?rev="+row.Rev) {
		t.Fatalf("chunk %d %s", answer.Status, answer.Body)
	}
	if get(r, strings.Replace(chunk, ".js?", ".js.map?", 1)).Status != 200 {
		t.Fatal("chunk map not served")
	}
	if get(r, strings.Replace(chunk, "rev="+row.Rev, "rev=stale", 1)).Status != 404 {
		t.Fatal("stale chunk served")
	}
	// Node bundles are never served as chunks.
	f.writeFile(strings.TrimSuffix(clientPath, "client.js")+"client.node.js", "node")
	if get(r, "plugins/"+name+"/client.node.js?rev="+row.Rev).Status != 404 {
		t.Fatal("node bundle served")
	}
}

func TestServesChunkOfPackageNamedScopeAssets(t *testing.T) {
	f := newFixture()
	name := "@fixture/assets"
	clientPath := f.writeBuiltPackage(name, nil)
	f.writeFile(strings.TrimSuffix(clientPath, "client.js")+"client.extra.js", "module.exports = { marker: \"extra chunk\" }\n")
	r := f.mustConstruct(t, name)
	row := r.Graph().Entries[0]
	answer := get(r, "plugins/"+name+"/client.extra.js?rev="+row.Rev)
	if answer.Status != 200 || !strings.Contains(string(answer.Body), "extra chunk") {
		t.Fatalf("chunk %d", answer.Status)
	}
}

func TestSharedModuleDeclarations(t *testing.T) {
	f := newFixture()
	f.writeBuiltPackage("@fixture/requests", map[string]any{"external": []any{"react", "@fixture/plain/client"}})
	f.writeBuiltPackage("@fixture/plain", nil)
	r := f.mustConstruct(t, "@fixture/requests", "@fixture/plain")
	g := r.Graph()
	if graphIDs(g)[0] != "@fixture/plain" || strings.Join(g.Entries[1].External, ",") != "react,@fixture/plain/client" || g.Entries[0].External != nil && len(g.Entries[0].External) != 0 {
		t.Fatalf("graph %+v", g.Entries)
	}
	data, _ := json.Marshal(g.Entries[0])
	if strings.Contains(string(data), "external") {
		t.Fatalf("empty external serialized: %s", data)
	}
	bad := newFixture()
	bad.writeBuiltPackage("@fixture/bad", map[string]any{"external": "react"})
	if _, err := bad.construct(t, "@fixture/bad"); err == nil || !strings.Contains(err.Error(), "client-modules: @fixture/bad dsh.client.external must be a string array") {
		t.Fatalf("err %v", err)
	}
}

func row(id string, external ...string) WebBootEntry {
	return WebBootEntry{ID: id, URL: id, Rev: "r", External: external}
}

func TestModuleGraphOrder(t *testing.T) {
	ids := func(entries []WebBootEntry) string {
		out := make([]string, len(entries))
		for i, e := range entries {
			out[i] = e.ID
		}
		return strings.Join(out, " ")
	}
	chain, _ := OrderByModuleGraph([]WebBootEntry{row("c", "b"), row("b", "a"), row("a")})
	if ids(chain) != "a b c" {
		t.Fatalf("chain %s", ids(chain))
	}
	diamond, _ := OrderByModuleGraph([]WebBootEntry{row("d", "b", "c"), row("b", "a"), row("c", "a"), row("a")})
	if ids(diamond) != "a b c d" {
		t.Fatalf("diamond %s", ids(diamond))
	}
	client, _ := OrderByModuleGraph([]WebBootEntry{row("consumer", "dep/client"), row("dep")})
	if ids(client) != "dep consumer" {
		t.Fatalf("client %s", ids(client))
	}
	static, _ := OrderByModuleGraph([]WebBootEntry{row("x", "react"), row("y")})
	if ids(static) != "x y" {
		t.Fatalf("static %s", ids(static))
	}
	if _, err := OrderByModuleGraph([]WebBootEntry{row("a", "b"), row("b", "a")}); err == nil ||
		err.Error() != "client-modules: module graph cycle a -> b -> a — a requested package row must precede its consumers, and factory-form CJS cannot deliver partial exports" {
		t.Fatalf("cycle %v", err)
	}
	if _, err := OrderByModuleGraph([]WebBootEntry{row("a", "a/client")}); err == nil ||
		err.Error() != `client-modules: "a" requests module "a/client" that it answers itself — a row must not declare its own package in dsh.client.external` {
		t.Fatalf("self %v", err)
	}
}

func TestFailsActivationLoudOnModuleCycle(t *testing.T) {
	f := newFixture()
	f.writeBuiltPackage("@fixture/cycle-a", map[string]any{"external": []any{"@fixture/cycle-b"}})
	f.writeBuiltPackage("@fixture/cycle-b", map[string]any{"external": []any{"@fixture/cycle-a"}})
	if _, err := f.construct(t, "@fixture/cycle-a", "@fixture/cycle-b"); err == nil || !strings.Contains(err.Error(), "module graph cycle") {
		t.Fatalf("err %v", err)
	}
}

func TestPackageManifestRefresh(t *testing.T) {
	f := newFixture()
	name := "@fixture/refresh"
	f.writeBuiltPackage(name, nil)
	r := f.mustConstruct(t, name)
	initial := r.Graph()
	var changes atomic.Int32
	r.OnGraphChanged(func() { changes.Add(1) })
	r.MarkDirty(name)
	r.Flush()
	if changes.Load() != 0 || r.Graph().Rev != initial.Rev {
		t.Fatal("an unchanged restart republished")
	}
	f.writeBuiltPackage(name, map[string]any{"inject": []any{"@fixture/other"}})
	r.MarkDirty(name)
	r.Flush()
	if changes.Load() != 1 || strings.Join(r.Graph().Entries[0].Inject, ",") != "@fixture/other" {
		t.Fatalf("reinstalled declaration not published: %d %+v", changes.Load(), r.Graph().Entries)
	}
	f.writePackage(name, map[string]any{})
	r.MarkDirty(name)
	r.Flush()
	if len(r.Graph().Entries) != 0 {
		t.Fatal("lost declaration kept its row")
	}
}

func TestClientIsolationSwitch(t *testing.T) {
	f := newFixture()
	a, b, c := "@fixture/isolated", "@fixture/styled", "@fixture/plain-row"
	for _, n := range []string{a, b, c} {
		f.writeBuiltPackage(n, nil)
	}
	f.extra[a] = map[string]any{"__unstable_enable_client_isolation": "script"}
	f.extra[b] = map[string]any{"__unstable_enable_client_isolation": "style"}
	r := f.mustConstruct(t, a, b, c)
	g := r.Graph()
	if g.Entries[0].Isolation != IsolationScript || g.Entries[1].Isolation != IsolationStyle || g.Entries[2].Isolation != "" {
		t.Fatalf("isolation %+v", g.Entries)
	}
	for _, batch := range g.Batches {
		for _, id := range batch.Entries {
			if id == a {
				t.Fatal("script-isolated row in a batch")
			}
		}
	}
	data, _ := json.Marshal(g)
	wire, _ := decodeJSON(data)
	if _, err := ParseBootManifest(wire); err != nil {
		t.Fatal(err)
	}
	bad := newFixture()
	bad.writeBuiltPackage("@fixture/bad-mode", nil)
	bad.extra["@fixture/bad-mode"] = map[string]any{"__unstable_enable_client_isolation": "iframe"}
	if _, err := bad.construct(t, "@fixture/bad-mode"); err == nil || !strings.Contains(err.Error(), `client-modules: loader entry "@fixture/bad-mode" (@fixture/bad-mode) __unstable_enable_client_isolation must be "script", "style", or "scriptandstyle", received "iframe"`) {
		t.Fatalf("err %v", err)
	}
	stage := newFixture()
	stage.writeBuiltPackage("@fixture/stage-one", map[string]any{"immediately": true})
	stage.extra["@fixture/stage-one"] = map[string]any{"__unstable_enable_client_isolation": "scriptandstyle"}
	if _, err := stage.construct(t, "@fixture/stage-one"); err == nil || !strings.Contains(err.Error(), "client-modules: @fixture/stage-one is a stage-one (immediately) row and cannot isolate its scripts") {
		t.Fatalf("err %v", err)
	}
}

func TestBootstrapBatchCarriesClientModules(t *testing.T) {
	f := newFixture()
	f.writeBuiltPackage(modulesID, map[string]any{"immediately": true})
	f.writeBuiltPackage(uiRendererID, nil)
	r := f.mustConstruct(t, uiRendererID, modulesID)
	g := r.Graph()
	if len(g.Batches) != 2 || g.Batches[0].Phase != PhaseBootstrap || g.Batches[0].Entries[0] != modulesID ||
		g.Batches[1].Phase != PhaseApplication || strings.Join(g.Batches[1].Entries, ",") != uiRendererID {
		t.Fatalf("batches %+v", g.Batches)
	}
	rows := BootInjections(g)
	if rows[1].Kind != webserver.KindScriptPreload || rows[2].Kind != webserver.KindScriptSrc || rows[2].Src != g.Batches[0].URL {
		t.Fatalf("rows %+v", rows)
	}
}

func TestGraphRevisionMatchesJSONStringify(t *testing.T) {
	entries := []WebBootEntry{{ID: "a", URL: "u", Rev: "r", Inject: []string{}, Immediately: true, External: []string{"x"}, Isolation: IsolationStyle, Config: SyncedConfigValues{{"k", "<v> "}}}}
	batches := []WebBootBatch{{Phase: PhaseApplication, URL: "b&c", Rev: "1", Entries: []string{"a"}}}
	got := jsonStringify(jsObject{{"entries", []any{entries[0].jsValue()}}, {"batches", []any{batches[0].jsValue()}}})
	want := `{"entries":[{"id":"a","url":"u","rev":"r","inject":[],"immediately":true,"external":["x"],"isolation":"style","config":{"k":"<v>` + " " + `"}}],"batches":[{"phase":"application","url":"b&c","rev":"1","entries":["a"]}]}`
	if got != want {
		t.Fatalf("got %s", got)
	}
}
