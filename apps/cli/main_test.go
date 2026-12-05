// Go-only tests: the `web` flag family (DSH packages/bundle/web-app
// tests/startup.spec.ts and public-url.spec.ts cases), and an end-to-end
// boot of the real web profile from the embedded bundles, driven over HTTP.

package cli

import (
	"encoding/json"
	webapp "github.com/zeokeel/zeokeel/packages/bundle/web-app"
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/frontend"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/hmr"
	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	modules "github.com/zeokeel/zeokeel/packages/client/modules"
	directorypickerauto "github.com/zeokeel/zeokeel/packages/host/directory-picker-auto"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func TestParseWebStartup(t *testing.T) {
	w, err := webapp.ParseWebStartup(nil)
	if err != nil || !w.OpenBrowser || len(w.Values()) != 2 {
		t.Fatalf("%+v %v", w, err)
	}
	w, err = webapp.ParseWebStartup([]string{"--host", "10.0.0.7", "--port=0", "--no-open", "--trusted-host", "a.example", "b.example:8443", "--public-url", "https://app.example/ui"})
	if err != nil {
		t.Fatal(err)
	}
	values := w.Values()
	if values["host"] != "10.0.0.7" || values["port"] != 0 || values["openBrowser"] != false || values["publicUrl"] != "https://app.example/ui" ||
		len(values["trustedHosts"].([]any)) != 2 {
		t.Fatalf("%v", values)
	}
	for args, want := range map[string]string{
		"--host 0.0.0.0":            "error: --host 0.0.0.0 is an unspecified (wildcard) address, which is not supported: binding every interface would expose remote code execution to the network; bind one concrete IPv4 or IPv6 address instead",
		"--host ::":                 "error: --host :: is an unspecified (wildcard) address, which is not supported: binding every interface would expose remote code execution to the network; bind one concrete IPv4 or IPv6 address instead",
		"--port abc":                `error: --port must be a number, got "abc"`,
		"--port -1":                 `error: --port must be a number, got "-1"`,
		"--port":                    "error: option '--port <port>' argument missing",
		"--tls-cert c.pem":          "error: --tls-cert and --tls-key must be supplied together",
		"--public-url ftp://x":      "error: --public-url must be an absolute http or https URL of the form http(s)://host[/prefix]",
		"--public-url https://u@x/": "error: --public-url must not include credentials (a username or password before @, including an empty user)",
		"--public-url https://x/?q": "error: --public-url must not include a query or fragment (? or #)",
		"--bogus":                   "error: unknown option '--bogus'",
	} {
		if _, err := webapp.ParseWebStartup(strings.Fields(args)); err == nil || err.Error() != want {
			t.Errorf("%s: %v", args, err)
		}
	}
	if _, err := webapp.ParseWebStartup([]string{"--help"}); err != webapp.ErrHelp {
		t.Fatal(err)
	}
	if u, err := webapp.ParsePublicURL("https://app.example/ui", "publicUrl"); err != nil || u.String() != "https://app.example/ui/" {
		t.Fatal(u, err)
	}
	patches, rest, err := splitLauncherArgs([]string{"--patch", "a.yml", "--port", "1", "--patch=b.yml"})
	if err != nil || strings.Join(patches, ",") != "a.yml,b.yml" || strings.Join(rest, ",") != "--port,1" {
		t.Fatal(patches, rest, err)
	}
}

func TestRunUsage(t *testing.T) {
	var out, errOut strings.Builder
	if code := Run([]string{"web", "--help"}, &out, &errOut, nil); code != 0 || !strings.Contains(out.String(), "Usage: zeokeel web") {
		t.Fatal(code, out.String())
	}
	// A bare name is a profile name (DSH `dsh <name>`), so an unknown one is
	// resolved — and reported — by the profile loader.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"nope"}, &out, &errOut, nil); code != 1 ||
		!strings.Contains(errOut.String(), `profile "nope" does not exist`) {
		t.Fatalf("%d %q %q", code, out.String(), errOut.String())
	}
	errOut.Reset()
	if code := Run(nil, &out, &errOut, nil); code != 1 || errOut.String() != "error: --profile <name> is required\n" {
		t.Fatalf("%d %q", code, errOut.String())
	}
	errOut.Reset()
	if code := Run([]string{"web", "--port", "x"}, &out, &errOut, nil); code != 1 || errOut.String() != "error: --port must be a number, got \"x\"\n" {
		t.Fatalf("%d %q", code, errOut.String())
	}
}

func get(t *testing.T, client *http.Client, url string) (*http.Response, string) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

// expectedClientRows composes the profile's YAML layers and keeps every
// enabled row (groups included) whose package ships a browser half.
func expectedClientRows(t *testing.T, session *WebSession) map[string]bool {
	t.Helper()
	entries := map[string]*loader.Entry{}
	for _, entry := range session.App.Loader.Entries() {
		entries[entry.Options().ID()] = entry
	}
	expected := map[string]bool{}
	var visit func(rows []any)
	visit = func(rows []any) {
		for _, item := range rows {
			row, ok := loader.AsMap(item)
			if !ok {
				continue
			}
			id, _ := row["id"].(string)
			disabled := row["disabled"] == true
			if _, isExpr := row["disabled"].(bool); !isExpr && row["disabled"] != nil {
				entry, ok := entries[id]
				if !ok {
					t.Fatalf("row %s has no Loader entry", id)
				}
				disabled = entry.Disabled()
			}
			if disabled {
				continue
			}
			if row["group"] == true {
				if list, ok := loader.AsSlice(row["config"]); ok {
					visit(list)
				}
				continue
			}
			name, _ := row["name"].(string)
			pkg := modules.ExactPackageSpecifier(modules.StripClientSuffix(name))
			if pkg != "" && hasClientHalf(pkg) {
				expected[pkg] = true
			}
		}
	}
	composed := appboot.ComposeEntries([][]include.PatchOptions{session.Patches}, nil)
	list := make([]any, len(composed))
	for i, row := range composed {
		list[i] = map[string]any(row)
	}
	visit(list)
	// directory-picker-auto mounts its resolved client surface as a runtime
	// Loader entry (DSH composes it the same way), not as a YAML row.
	for _, entry := range session.App.Loader.Entries() {
		for _, surface := range directorypickerauto.SurfacePackages {
			if entry.Options().Name() == surface && !entry.Disabled() {
				expected[surface] = true
			}
		}
	}
	return expected
}

var (
	bootGlobal  = regexp.MustCompile(`globalThis\["__DSH_BOOT__"\] = `)
	scriptSrc   = regexp.MustCompile(`<script src="([^"]+)"></script>`)
	preloadHref = regexp.MustCompile(`<link rel="preload" as="script" href="([^"]+)">`)
)

func TestWebProfileServesTheClientGraph(t *testing.T) {
	home := t.TempDir()
	var stderr strings.Builder
	session, err := StartWeb(WebOptions{
		Args: []string{"--port", "0", "--no-open"}, Home: home, Stderr: &stderr,
		LookupEnv: func(name string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = session.Dispose() })
	// Every preset row either activates or is reported: the skip note appears
	// exactly while some row still has no Go implementation in this build.
	if skipped := session.App.Unresolved(); len(skipped) > 0 && !strings.Contains(stderr.String(), "zeokeel: note: ") {
		t.Fatalf("diagnostics:\n%s", stderr.String())
	}
	if strings.Contains(stderr.String(), "did not activate") {
		t.Fatalf("diagnostics:\n%s", stderr.String())
	}
	// The launcher's readiness signal lets the profile HMR row activate.
	if _, ok := session.App.Ctx.Get(hmr.Key); !ok {
		t.Error("hmr service is not provided")
	}
	// Browser-only rows (empty DSH `apply`) mount as no-op fibers, not unresolved rows.
	for _, row := range session.App.Unresolved() {
		if strings.HasPrefix(row.Name, "@deepseek-ai/dsh-client-ui-layout") || row.Name == "@deepseek-ai/dsh-client-ui-slots" {
			t.Errorf("browser-only row %s (%s) is unresolved", row.ID, row.Name)
		}
	}
	if _, err := os.Stat(session.Profile.Dir + "/cordis.yml"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(session.Info.LoginURL, "?token=") {
		t.Fatalf("login URL %s", session.Info.LoginURL)
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	if resp, _ := get(t, client, session.Info.LoginURL); resp.StatusCode != 200 {
		t.Fatalf("login %d", resp.StatusCode)
	}
	resp, html := get(t, client, session.Info.BaseURL)
	if resp.StatusCode != 200 {
		t.Fatalf("index %d", resp.StatusCode)
	}

	// The facade queue script runs before every module.
	if !strings.Contains(html, "window.__ModuleLoader__={\n  mode:\"queue\",") {
		t.Fatal("no __ModuleLoader__ queue script")
	}
	// The bootstrap batch carrying the module system.
	var bootstrap string
	for _, m := range scriptSrc.FindAllStringSubmatch(html, -1) {
		if strings.Contains(m[1], "plugins/??@deepseek-ai/dsh-client-modules/client.js") {
			bootstrap = strings.ReplaceAll(m[1], "&amp;", "&")
		}
	}
	if bootstrap == "" {
		t.Fatal("no bootstrap script-src")
	}

	at := bootGlobal.FindStringIndex(html)
	if at == nil {
		t.Fatal("no __DSH_BOOT__")
	}
	// The page's remote-access baseline is the last injection row, so it lands
	// after `__DSH_BOOT__` exactly as in the DSH reference trace
	// (testdata/dsh/boot-empty-home.ndjson: the baseline script follows the boot
	// graph script). DSH's row order is its listener order; this port orders the
	// row explicitly because its loader activates that entry earlier (D26).
	if remote, boot := strings.Index(html, `globalThis["__DSH_REMOTE_ACCESS__"]`), at[0]; remote < 0 || remote < boot {
		t.Fatalf("remote-access baseline at %d, boot graph at %d in %s", remote, boot, html)
	}
	var graph struct {
		Rev     string `json:"rev"`
		Entries []struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"entries"`
		Batches []struct {
			Phase   string   `json:"phase"`
			URL     string   `json:"url"`
			Entries []string `json:"entries"`
		} `json:"batches"`
	}
	if err := json.NewDecoder(strings.NewReader(html[at[1]:])).Decode(&graph); err != nil {
		t.Fatal(err)
	}
	expected := expectedClientRows(t, session)
	got := map[string]bool{}
	for _, entry := range graph.Entries {
		got[entry.ID] = true
	}
	if len(got) != len(graph.Entries) || len(got) != len(expected) {
		t.Errorf("graph has %d entries, the composed YAML %d enabled client rows", len(graph.Entries), len(expected))
	}
	for id := range expected {
		if !got[id] {
			t.Errorf("missing graph entry %s", id)
		}
	}
	for id := range got {
		if !expected[id] {
			t.Errorf("unexpected graph entry %s", id)
		}
	}
	t.Logf("graph %s: %d entries, %d batches", graph.Rev, len(graph.Entries), len(graph.Batches))

	// Preload rows name application batches; every batch serves JavaScript.
	batchURLs := map[string]bool{}
	sawBootstrap := false
	for _, batch := range graph.Batches {
		batchURLs[batch.URL] = true
		if batch.Phase == "bootstrap" {
			sawBootstrap = batch.URL == bootstrap && strings.Contains(strings.Join(batch.Entries, ","), modules.PackageName)
		}
		resp, body := get(t, client, session.Info.BaseURL+batch.URL)
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "javascript") || len(body) == 0 {
			t.Fatalf("batch %s: %d %s", batch.URL, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	if !sawBootstrap {
		t.Fatal("bootstrap batch does not match the script-src")
	}
	preloads := preloadHref.FindAllStringSubmatch(html, -1)
	if len(preloads) == 0 {
		t.Fatal("no preload rows")
	}
	for _, m := range preloads {
		if !batchURLs[strings.ReplaceAll(m[1], "&amp;", "&")] {
			t.Errorf("preload %s names no batch", m[1])
		}
	}

	// A package asset of a graph package, with its etag.
	name, asset := findAsset(t, got)
	resp, body := get(t, client, session.Info.BaseURL+modules.PackageAssetReference(name, asset))
	if resp.StatusCode != 200 || resp.Header.Get("Etag") == "" || len(body) == 0 {
		t.Fatalf("asset %s %s: %d etag=%q", name, asset, resp.StatusCode, resp.Header.Get("Etag"))
	}
	t.Logf("asset %s/%s etag %s", name, asset, resp.Header.Get("Etag"))
}

// findAsset returns a graph package exporting `./assets/*` and one of its
// asset files with a served media type.
func findAsset(t *testing.T, graph map[string]bool) (string, string) {
	t.Helper()
	for name := range graph {
		dir := path.Join("dist/packages", name)
		data, err := fs.ReadFile(frontend.FS, path.Join(dir, "package.json"))
		if err != nil || !strings.Contains(string(data), `"./assets/*"`) {
			continue
		}
		var found string
		_ = fs.WalkDir(frontend.FS, path.Join(dir, "lib/assets"), func(p string, d fs.DirEntry, err error) error {
			if err == nil && found == "" && !d.IsDir() && modules.PackageAssetMediaType(p) != "" && !strings.ContainsAny(path.Base(p), "#?%") {
				found = strings.TrimPrefix(p, path.Join(dir, "lib/assets")+"/")
			}
			return nil
		})
		if found != "" {
			return name, found
		}
	}
	t.Fatal("no graph package ships an asset")
	return "", ""
}

// Go-only end to end: the launcher's HMR wiring makes an enablement saved
// through the plugin manager take effect in the running profile — the real
// home, the real composed rows, the real patch file, no restart. The row is a
// browser-only UI row (a no-op host fiber), so the toggle has no dependents.
func TestWebProfileAppliesPluginEnablementWithoutARestart(t *testing.T) {
	home := t.TempDir()
	var stderr strings.Builder
	session, err := StartWeb(WebOptions{
		Args: []string{"--port", "0", "--no-open"}, Home: home, Stderr: &stderr,
		LookupEnv: func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = session.Dispose() })
	service, ok := session.App.Ctx.Get(hmr.Key)
	if !ok || service == nil || service.Recompose == nil {
		t.Fatalf("the launcher did not wire HMR recomposition: %+v", service)
	}
	manager, ok := session.App.Ctx.Get(pluginmanager.Key)
	if !ok || manager == nil {
		t.Fatal("the plugin manager service is not provided")
	}
	const id = "include:ui-message-feedback"
	row := func() *loader.Entry {
		for _, entry := range session.App.Loader.Entries() {
			if entry.ID() == id {
				return entry
			}
		}
		return nil
	}
	if entry := row(); entry == nil || entry.Disabled() {
		t.Fatalf("row before toggle: %+v", entry)
	}
	result, err := manager.SetPluginEnabled(id, false)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || result.Application != pluginmanager.ApplicationApplied || result.RestartReason != "" {
		t.Fatalf("disable: %+v", result)
	}
	if entry := row(); entry == nil || !entry.Disabled() {
		t.Fatalf("the disabled row still runs: %+v", entry)
	}
	if entry := row(); entry.Fiber() != nil && entry.Fiber().State() == cordis.Active {
		t.Fatal("the disabled row still has an active fiber")
	}
	result, err = manager.SetPluginEnabled(id, true)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || result.Application != pluginmanager.ApplicationApplied || result.RestartReason != "" {
		t.Fatalf("enable: %+v", result)
	}
	entry := row()
	if entry == nil || entry.Disabled() {
		t.Fatalf("row after enable: %+v", entry)
	}
	if fiber := entry.Fiber(); fiber == nil || fiber.State() != cordis.Active {
		t.Fatalf("the re-enabled row has no active fiber: %+v", entry)
	}
}
