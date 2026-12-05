// End-to-end ports of DSH packages/host/open-in-app/tests/host-routes.spec.ts
// through the real webserver and subprocess-local compositions.

package openinapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

type peer struct {
	kind   string
	ctx    cordis.Context
	signal context.Context
}

func (p *peer) ID() protocol.PeerID           { return protocol.PeerID("peer-" + p.kind) }
func (p *peer) Ctx() cordis.Context           { return p.ctx }
func (p *peer) Principal() protocol.Principal { return protocol.Principal{Kind: p.kind} }
func (p *peer) Signal() context.Context       { return p.signal }
func (p *peer) Interactions() string          { return "none" }
func (p *peer) Dispose() error                { return nil }

var defaultConfig = map[string]any{"probeTimeoutMs": 10000, "iconTimeoutMs": 10000, "launchWatchMs": 1000}

type harness struct {
	root  cordis.Context
	base  string
	fiber *cordis.Fiber
}

// boot composes webServer + subprocess + open-in-app; "Bearer owner" admits
// an owner Peer, "Bearer guest" a non-owner, anything else is denied 401.
func boot(t *testing.T, catalog OpenInAppInternals) *harness {
	t.Helper()
	Internals.Catalog = catalog
	t.Cleanup(func() { Internals.Catalog = OpenInAppInternals{} })
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(subprocesslocal.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	signal := context.Background()
	if _, err := webserver.OnAuthorize(root, func(request *webserver.WebAuthRequest, _ webserver.WebAuthPolicy) (*webserver.WebAdmission, error) {
		var admission webserver.WebAdmission
		switch request.Headers.Get("Authorization") {
		case "Bearer owner":
			admission = webserver.Allow(&peer{kind: protocol.PrincipalOwner, ctx: root, signal: signal})
		case "Bearer guest":
			admission = webserver.Allow(&peer{kind: "guest", ctx: root, signal: signal})
		default:
			admission = webserver.Deny(http.StatusUnauthorized)
		}
		return &admission, nil
	}); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, defaultConfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatal(err)
	}
	server, _ := root.Get(webserver.Key)
	port, _ := server.Port()
	return &harness{root: root, base: "http://127.0.0.1:" + strconv.Itoa(port), fiber: fiber}
}

type response struct {
	status int
	header http.Header
	body   string
}

func (h *harness) do(t *testing.T, method, path, auth, contentType, body string) response {
	t.Helper()
	request, err := http.NewRequest(method, h.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		request.Header.Set("Authorization", "Bearer "+auth)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	res, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return response{res.StatusCode, res.Header, string(data)}
}

func (h *harness) open(t *testing.T, body string) response {
	return h.do(t, http.MethodPost, OpenInAppOpenPath, "owner", "application/json; charset=utf-8", body)
}

func pathTable(table map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		path, ok := table[name]
		return path, ok
	}
}

type launches struct {
	mu    sync.Mutex
	calls [][]string
	fail  error
}

func (l *launches) launch(command string, args []string, _ LaunchOptions) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, append([]string{command}, args...))
	return l.fail
}

func (l *launches) snapshot() [][]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([][]string(nil), l.calls...)
}

func rejectRun(context.Context, string, []string, nativecommand.Window) (nativecommand.NativeCommandResult, error) {
	return nativecommand.NativeCommandResult{}, errors.New("fixture rejects")
}

// linuxFixture: a home with a code.desktop entry whose Icon is an SVG.
func linuxFixture(t *testing.T, recorder *launches) (OpenInAppInternals, string) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	applications := filepath.Join(home, ".local", "share", "applications")
	for _, dir := range []string{workspace, applications} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	svg := filepath.Join(home, "code.svg")
	_ = os.WriteFile(svg, []byte("<svg/>"), 0o644)
	_ = os.WriteFile(filepath.Join(applications, "code.desktop"), []byte("[Desktop Entry]\nExec=code\nIcon="+svg+"\n"), 0o644)
	noSSH := false
	return OpenInAppInternals{
		SSH:               &noSSH,
		Platform:          "linux",
		Home:              home,
		Env:               map[string]string{"XDG_DATA_DIRS": filepath.Join(home, "xdg-empty"), "DISPLAY": ":0"},
		Run:               rejectRun,
		Launch:            recorder.launch,
		ResolveExecutable: pathTable(map[string]string{"xdg-open": "/usr/bin/xdg-open", "code": "/usr/bin/code"}),
	}, workspace
}

func TestAnswersTheAdmissionRejectionOnEveryRoute(t *testing.T) {
	recorder := &launches{}
	catalog, _ := linuxFixture(t, recorder)
	h := boot(t, catalog)
	for _, route := range []struct{ method, path string }{{"GET", OpenInAppAppsPath}, {"GET", OpenInAppIconPrefixPath + "/vscode"}, {"POST", OpenInAppOpenPath}} {
		if res := h.do(t, route.method, route.path, "", "", ""); res.status != 401 {
			t.Fatal(route, res.status)
		}
		res := h.do(t, route.method, route.path, "guest", "application/json", `{"app":"vscode","path":"/"}`)
		if res.status != 403 || res.header.Get("Cache-Control") != "no-store" || res.body != `{"code":"forbidden","message":"owner access required"}` {
			t.Fatal(route, res)
		}
	}
	if len(recorder.snapshot()) != 0 {
		t.Fatal("launched for a non-owner")
	}
}

func TestServesALinuxCatalogItsDesktopEntryIconAndLaunches(t *testing.T) {
	recorder := &launches{}
	catalog, workspace := linuxFixture(t, recorder)
	h := boot(t, catalog)
	apps := h.do(t, "GET", OpenInAppAppsPath, "owner", "", "")
	if apps.status != 200 || apps.header.Get("Cache-Control") != "no-store" || apps.header.Get("Content-Type") != "application/json; charset=utf-8" || apps.body != `{"apps":["filemanager","vscode"]}` {
		t.Fatal(apps)
	}
	icon := h.do(t, "GET", OpenInAppIconPrefixPath+"/vscode", "owner", "", "")
	if icon.status != 200 || icon.header.Get("Content-Type") != "image/svg+xml" || icon.body != "<svg/>" || icon.header.Get("Cache-Control") != "public, max-age=3600" {
		t.Fatal(icon)
	}
	if res := h.do(t, "GET", OpenInAppIconPrefixPath+"/filemanager", "owner", "", ""); res.status != 404 || res.body != `{"code":"not-found","message":"no icon for filemanager"}` {
		t.Fatal(res)
	}
	if res := h.do(t, "GET", OpenInAppIconPrefixPath+"/nonesuch", "owner", "", ""); res.status != 404 {
		t.Fatal(res)
	}
	body, _ := json.Marshal(OpenInAppOpenPayload{App: "vscode", Path: workspace})
	if res := h.open(t, string(body)); res.status != 200 || res.body != `{"ok":true}` {
		t.Fatal(res)
	}
	if got := recorder.snapshot(); !reflect.DeepEqual(got, [][]string{{"/usr/bin/code", workspace}}) {
		t.Fatal(got)
	}
}

func TestRejectsWrongMethodsMediaTypesBodiesAppsAndPaths(t *testing.T) {
	recorder := &launches{}
	catalog, workspace := linuxFixture(t, recorder)
	home := filepath.Dir(workspace)
	h := boot(t, catalog)
	if res := h.do(t, "POST", OpenInAppAppsPath, "owner", "", ""); res.status != 405 || res.header.Get("Allow") != "GET" {
		t.Fatal(res)
	}
	if res := h.do(t, "POST", OpenInAppIconPrefixPath+"/vscode", "owner", "", ""); res.status != 405 {
		t.Fatal(res)
	}
	if res := h.do(t, "GET", OpenInAppOpenPath, "owner", "", ""); res.status != 405 || res.header.Get("Allow") != "POST" {
		t.Fatal(res)
	}
	if res := h.do(t, "POST", OpenInAppOpenPath, "owner", "application/x-www-form-urlencoded", "app=vscode"); res.status != 415 {
		t.Fatal(res)
	}
	if res := h.do(t, "POST", OpenInAppOpenPath, "owner", "text/plain;x=application/json", `{"app":"vscode"}`); res.status != 415 {
		t.Fatal(res)
	}
	if res := h.do(t, "POST", OpenInAppOpenPath, "owner", "", `{}`); res.status != 415 || res.body != `{"code":"unsupported-media-type","message":"content-type must be application/json"}` {
		t.Fatal(res)
	}
	bad := func(app any, path any) string {
		data, _ := json.Marshal(map[string]any{"app": app, "path": path})
		return string(data)
	}
	cases := []struct {
		body   string
		status int
	}{
		{"not json", 400}, {"7", 400}, {"null", 400}, {`["array"]`, 400},
		{bad(7, "/tmp"), 400},
		{bad("cursor", home), 400},
		{bad("nonesuch", home), 400},
		{bad("vscode", "relative/dir"), 400},
		{bad("vscode", ""), 400},
		{bad("vscode", filepath.Join(home, "missing")), 404},
		{`{"app":"vscode","path":"` + strings.Repeat("x", maxBodyBytes) + `"}`, 413},
	}
	for _, c := range cases {
		if res := h.open(t, c.body); res.status != c.status {
			t.Fatal(c.body[:min(len(c.body), 40)], res.status, res.body)
		}
	}
	if res := h.open(t, bad("nonesuch", home)); res.body != `{"code":"bad-request","message":"unknown or unavailable app: nonesuch"}` {
		t.Fatal(res.body)
	}
	if len(recorder.snapshot()) != 0 {
		t.Fatal("launched on a refused request")
	}
}

func TestRefreshesOneEntryAfterAMissingLauncherAndDropsIt(t *testing.T) {
	recorder := &launches{fail: &LaunchError{Code: "ENOENT", Message: "spawn ENOENT"}}
	catalog, workspace := linuxFixture(t, recorder)
	var mu sync.Mutex
	table := map[string]string{"xdg-open": "/usr/bin/xdg-open", "code": "/usr/bin/code"}
	catalog.ResolveExecutable = func(name string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		path, ok := table[name]
		return path, ok
	}
	h := boot(t, catalog)
	body, _ := json.Marshal(OpenInAppOpenPayload{App: "vscode", Path: workspace})
	// Uninstalled since resolution: the entry no longer resolves.
	h.do(t, "GET", OpenInAppAppsPath, "owner", "", "")
	mu.Lock()
	delete(table, "code")
	mu.Unlock()
	// The code.desktop entry's Exec=code no longer resolves either.
	if res := h.open(t, string(body)); res.status != 502 || res.body != `{"code":"launch-failed","message":"failed to launch vscode"}` {
		t.Fatal(res)
	}
	if res := h.do(t, "GET", OpenInAppAppsPath, "owner", "", ""); res.body != `{"apps":["filemanager"]}` {
		t.Fatal(res.body)
	}
	if res := h.open(t, string(body)); res.status != 400 {
		t.Fatal(res)
	}
}

func TestSSHLaunchServesAnEmptyCatalog(t *testing.T) {
	recorder := &launches{}
	catalog, _ := linuxFixture(t, recorder)
	ssh := true
	catalog.SSH = &ssh
	h := boot(t, catalog)
	if res := h.do(t, "GET", OpenInAppAppsPath, "owner", "", ""); res.body != `{"apps":[]}` {
		t.Fatal(res.body)
	}
}

func TestRemovesAllThreeRoutesWhenDisposed(t *testing.T) {
	recorder := &launches{}
	catalog, _ := linuxFixture(t, recorder)
	h := boot(t, catalog)
	if res := h.do(t, "GET", OpenInAppAppsPath, "owner", "", ""); res.status != 200 {
		t.Fatal(res)
	}
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, path string }{{"GET", OpenInAppAppsPath}, {"GET", OpenInAppIconPrefixPath + "/vscode"}, {"POST", OpenInAppOpenPath}} {
		if res := h.do(t, route.method, route.path, "owner", "", ""); res.status != 404 {
			t.Fatal(route, res.status)
		}
	}
}

func TestRejectsAnOutOfRangeConfig(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := ConfigSchema.Validate(map[string]any{"probeTimeoutMs": 0, "iconTimeoutMs": 1, "launchWatchMs": 1}); err == nil {
		t.Fatal("0 accepted")
	}
	if _, err := ConfigSchema.Validate(map[string]any{"probeTimeoutMs": 1, "iconTimeoutMs": 1}); err == nil {
		t.Fatal("missing launchWatchMs accepted")
	}
	if _, err := ConfigSchema.Validate(defaultConfig); err != nil {
		t.Fatal(err)
	}
}
