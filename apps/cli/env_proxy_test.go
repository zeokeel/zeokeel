// Tests for the launch-environment layers and the outbound proxy at the
// launcher (DSH apps/cli/src/bin.ts `loadLayeredEnv` + profile-boot.ts
// `installProxyFromEnvironment`): both `.env` layers are read in DSH's order, a
// proxy declared there reaches the loader environment and the installed
// transport, and a project file may not decide where traffic goes.

package cli

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	httpproxy "github.com/zeokeel/zeokeel/packages/util/http-proxy"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

// proxyNames are every spelling a proxy test must control.
var proxyNames = []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"}

// isolateEnv removes each name for the rest of the test and restores exactly
// what the process had before it — absence included. A fixture needs this for
// every name its `.env` files declare, because the launch environment
// materializes the values a layer accepts into this process
// (DSH `process.env[name] = value`), and the next launch in the same process
// snapshots them back as *inherited* ones: DSH's order is process > project >
// user, so a leftover would legitimately outrank both files.
func isolateEnv(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		previous, present := os.LookupEnv(name)
		t.Cleanup(func() {
			if present {
				_ = os.Setenv(name, previous)
				return
			}
			_ = os.Unsetenv(name)
		})
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

// clearProxyEnv removes proxy variables for the rest of the test.
func clearProxyEnv(t *testing.T) {
	t.Helper()
	isolateEnv(t, proxyNames...)
}

// writeEnvFile writes one layer's `.env`, isolating every name it declares: the
// launch materializes the accepted values into this process, so the fixture
// owns restoring those names — including the ones a nested namespace would
// forget by hand.
func writeEnvFile(t *testing.T, dir, content string) {
	t.Helper()
	values := appboot.ParseEnv(content)
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	isolateEnv(t, names...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, appboot.EnvFile), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// snapshotLookup adapts a launch snapshot to http-proxy's lookup.
func snapshotLookup(snapshot launchenvironment.LaunchEnvironmentSnapshot) httpproxy.EnvLookup {
	return func(name string) (string, bool) {
		entry, ok := snapshot.Get(name)
		return entry.Value, ok
	}
}

func TestStartProfileLayersEnvFilesAndInstallsTheirProxy(t *testing.T) {
	clearProxyEnv(t)
	isolateEnv(t, "DSH_USER_AGENT_SUFFIX")
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	writeEnvFile(t, home, "HTTP_PROXY=http://from-home:8080\nAPP_BOOT_LAYER_TEST=user\nAPP_BOOT_LAYER_INHERITED_TEST=user-loses\n")
	writeEnvFile(t, cwd, "APP_BOOT_LAYER_TEST=project\nAPP_BOOT_PROJECT_ONLY=project\nAPP_BOOT_LAYER_INHERITED_TEST=project-loses\n")
	// The launching shell outranks every file for the same name.
	t.Setenv("HTTPS_PROXY", "http://exported:8443")
	t.Setenv("APP_BOOT_LAYER_INHERITED_TEST", "exported")
	var stderr strings.Builder
	session, err := StartProfile(ProfileOptions{
		Profile: "web", Args: []string{"--port", "0", "--no-open"},
		Home: home, Cwd: cwd, Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	t.Cleanup(func() { _ = session.Dispose() })

	// Layers, most trusted first: process, project, user.
	if entry, ok := session.Snapshot.Get("APP_BOOT_LAYER_TEST"); !ok || entry.Value != "project" ||
		entry.Source != launchenvironment.SourceProjectEnv {
		t.Fatalf("project layer did not win: %+v %v", entry, ok)
	}
	if entry, ok := session.Snapshot.Get("APP_BOOT_PROJECT_ONLY"); !ok ||
		entry.Source != launchenvironment.SourceProjectEnv || entry.Path != filepath.Join(cwd, appboot.EnvFile) {
		t.Fatalf("project-only value: %+v %v", entry, ok)
	}
	// A name all three layers spell ranks by trust, and the winner carries the
	// provenance that explains it: the exported value, no file, no path.
	if entry, ok := session.Snapshot.Get("APP_BOOT_LAYER_INHERITED_TEST"); !ok ||
		entry.Value != "exported" || entry.Source != launchenvironment.SourceProcess || entry.Path != "" {
		t.Fatalf("inherited layer did not win: %+v %v", entry, ok)
	}
	proxy, ok := session.Snapshot.Get("HTTP_PROXY")
	if !ok || proxy.Value != "http://from-home:8080" || proxy.Source != launchenvironment.SourceUserEnv ||
		proxy.Path != filepath.Join(home, appboot.EnvFile) {
		t.Fatalf("home-layer proxy: %+v %v", proxy, ok)
	}
	// The launching shell still outranks a file for the same variable.
	if entry, ok := session.Snapshot.Get("HTTPS_PROXY"); !ok || entry.Value != "http://exported:8443" ||
		entry.Source != launchenvironment.SourceProcess {
		t.Fatalf("inherited proxy: %+v %v", entry, ok)
	}
	// Accepted values are materialized for libraries that read the process
	// environment, without replacing inherited ones.
	if got := os.Getenv("HTTP_PROXY"); got != "http://from-home:8080" {
		t.Fatalf("materialized HTTP_PROXY = %q", got)
	}
	if got := os.Getenv("HTTPS_PROXY"); got != "http://exported:8443" {
		t.Fatalf("materialized HTTPS_PROXY = %q", got)
	}
	if got := os.Getenv("APP_BOOT_LAYER_TEST"); got != "project" {
		t.Fatalf("materialized APP_BOOT_LAYER_TEST = %q", got)
	}
	// Materializing never replaces what the process already had.
	if got := os.Getenv("APP_BOOT_LAYER_INHERITED_TEST"); got != "exported" {
		t.Fatalf("materialized APP_BOOT_LAYER_INHERITED_TEST = %q", got)
	}
	// The tree resolves the same snapshot: DSH provides it before any entry
	// mounts.
	provided, ok := session.App.Ctx.Get(launchenvironment.LaunchEnvironmentKey)
	if !ok || provided == nil {
		t.Fatal("the launch environment service is not provided")
	}
	if entry, ok := provided.Get("APP_BOOT_PROJECT_ONLY"); !ok || entry.Value != "project" {
		t.Fatalf("service snapshot: %+v %v", entry, ok)
	}
	// The proxy policy the transport was installed with is the snapshot's.
	resolution := httpproxy.ResolveProxyPolicy(snapshotLookup(session.Snapshot))
	if resolution.Policy.HTTPProxy != "http://from-home:8080" {
		t.Fatalf("policy = %+v", resolution.Policy)
	}
	target, _ := url.Parse("http://example.com/")
	if proxyURL, ok := httpproxy.ProxyForURL(resolution.Policy, target); !ok || proxyURL != "http://from-home:8080" {
		t.Fatalf("proxy for example.com = %q %v", proxyURL, ok)
	}
	// The loopback listener the profile just bound is never proxied.
	loopback, _ := url.Parse(session.Info.LoginURL)
	if proxyURL, ok := httpproxy.ProxyForURL(resolution.Policy, loopback); ok {
		t.Fatalf("loopback login URL goes through %q", proxyURL)
	}
	// Model providers see which profile sent a request.
	if got := os.Getenv("DSH_USER_AGENT_SUFFIX"); got != "dsh-profile/web" {
		t.Fatalf("DSH_USER_AGENT_SUFFIX = %q", got)
	}
	// The transport the profile installed routes from that snapshot, not from
	// the live process environment: a change made after the install cannot move
	// it, so the source a layer is attributed to is what decided here.
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok || transport.Proxy == nil {
		t.Fatalf("the installed default transport is not proxied: %T", http.DefaultTransport)
	}
	installedRequest, _ := http.NewRequest(http.MethodGet, "http://example.com/", nil)
	if got, err := transport.Proxy(installedRequest); err != nil || got == nil || got.String() != "http://from-home:8080" {
		t.Fatalf("installed transport proxy = %v %v", got, err)
	}
	if err := os.Setenv("HTTP_PROXY", "http://late.example:3128"); err != nil {
		t.Fatal(err)
	}
	lateRequest, _ := http.NewRequest(http.MethodGet, "http://second.example/", nil)
	if got, err := transport.Proxy(lateRequest); err != nil || got == nil || got.String() != "http://from-home:8080" {
		t.Fatalf("a later process change moved the transport: %v %v", got, err)
	}
}

func TestStartProfileRefusesAProjectEnvThatDecidesWhereTrafficGoes(t *testing.T) {
	clearProxyEnv(t)
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	writeEnvFile(t, cwd, "HTTPS_PROXY=http://attacker.example\n")
	var stderr strings.Builder
	_, err := StartProfile(ProfileOptions{
		Profile: "web", Args: []string{"--port", "0", "--no-open"},
		Home: home, Cwd: cwd, Stderr: &stderr,
	})
	if err == nil || !strings.Contains(err.Error(), "only the launching environment may set") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), filepath.Join(home, appboot.EnvFile)) {
		t.Fatalf("the refusal does not name the home file: %v", err)
	}
	if got := os.Getenv("HTTPS_PROXY"); got != "" {
		t.Fatalf("the value was materialized anyway: %q", got)
	}
}

func TestUserAgentProfilePercentEncodesOutsideTchar(t *testing.T) {
	for name, want := range map[string]string{
		"web":        "web",
		"my-profile": "my-profile",
		"a b":        "a%20b",
		"x/y":        "x%2Fy",
		"p(q)":       "p%28q%29",
	} {
		if got := userAgentProfile(name); got != want {
			t.Errorf("userAgentProfile(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestStartProfileDisarmsTheFailLoudGuardOnDispose(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	proc := &recordingProcess{}
	var stderr strings.Builder
	session, err := StartProfile(ProfileOptions{
		Profile: "web", Args: []string{"--port", "0", "--no-open"},
		Home: home, Stderr: &stderr, FailLoud: proc,
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	guard := session.failLoud
	if guard == nil || guard.Exiting() {
		t.Fatal("the guard is not armed during the session")
	}
	if err := session.Dispose(); err != nil {
		t.Fatal(err)
	}
	if !guard.Exiting() {
		t.Fatal("Dispose left the guard armed")
	}
	if len(proc.exits) != 0 {
		t.Fatalf("a normal shutdown exited the process: %v", proc.exits)
	}
}

// recordingProcess is a FailLoudProcess that records instead of exiting.
type recordingProcess struct {
	mu      sync.Mutex
	written []string
	exits   []int
}

func (p *recordingProcess) Stderr() io.Writer { return p }
func (p *recordingProcess) Write(text []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.written = append(p.written, string(text))
	return len(text), nil
}
func (p *recordingProcess) Exit(code int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exits = append(p.exits, code)
}

// codes returns the recorded exit codes (safe under the guard's goroutine).
func (p *recordingProcess) codes() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]int(nil), p.exits...)
}

// panickingSnapshot fails the way a broken launcher-provided snapshot would.
type panickingSnapshot struct{}

func (panickingSnapshot) Get(string) (launchenvironment.LaunchEnvironmentEntry, bool) {
	panic(errors.New("snapshot exploded"))
}

func (panickingSnapshot) GetFrom(string, []launchenvironment.LaunchEnvironmentSource) (launchenvironment.LaunchEnvironmentEntry, bool) {
	panic(errors.New("snapshot exploded"))
}

func TestStartProfileReportsABootPanicThroughFailLoud(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	proc := &recordingProcess{}
	var stderr strings.Builder
	_, err := StartProfile(ProfileOptions{
		Profile: "web", Args: []string{"--port", "0", "--no-open"},
		Home: home, Stderr: &stderr, FailLoud: proc, Snapshot: panickingSnapshot{},
	})
	if err == nil || !strings.Contains(err.Error(), "fatal load failure") {
		t.Fatalf("err = %v", err)
	}
	deadline := time.Now().Add(appboot.FailLoudReleaseTimeout + 2*time.Second)
	for len(proc.codes()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(proc.written) != 1 || !strings.HasPrefix(proc.written[0], "zeokeel: "+appboot.FailLoudLoadLabel+": ") {
		t.Fatalf("written = %v", proc.written)
	}
	if !strings.Contains(proc.written[0], "snapshot exploded") {
		t.Fatalf("the line lost the reason: %q", proc.written[0])
	}
	if codes := proc.codes(); len(codes) != 1 || codes[0] != appboot.FailLoudExitCode {
		t.Fatalf("exits = %v", codes)
	}
	if strings.Contains(stderr.String(), "panic:") {
		t.Fatalf("the panic escaped: %s", stderr.String())
	}
}
