// Port of DSH packages/experimental/webhook-github/tests/config.spec.ts.

package webhookgithub_test

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	webhookgithub "github.com/zeokeel/zeokeel/packages/experimental/webhook-github"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// routeRecorder is a named stub webServer that records one registration and
// returns its remover.
type routeRecorder struct {
	routes  []webserver.WebRoute
	removed int
}

func (r *routeRecorder) Name() string { return webserver.ServiceName }

// validConfig is the spec's baseline.
func validConfig() webhookgithub.Config {
	return webhookgithub.Config{
		Source: "primary", Path: "/github", SecretEnv: "DSH_GITHUB_WEBHOOK_SECRET", MaxBodyBytes: 1024,
	}
}

// configRoot builds a fresh root context for one Apply call.
func configRoot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root
}

// Register implements webhookgithub.RouteRegistrar.
func (r *routeRecorder) Register(route webserver.WebRoute) (func(), error) {
	r.routes = append(r.routes, route)
	return func() { r.removed++ }, nil
}

func TestRegistersOneExactRouteAndRemovesItWithThePluginFiber(t *testing.T) {
	recorder := &routeRecorder{}
	root := configRoot(t)
	if err := webhookgithub.ApplyWith(root, validConfig(), recorder); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(recorder.routes) != 1 {
		t.Fatalf("routes = %d", len(recorder.routes))
	}
	if recorder.routes[0].Kind != webserver.RouteExact || recorder.routes[0].Path != "/github" {
		t.Fatalf("route = %+v", recorder.routes[0])
	}
	if recorder.routes[0].Auth != webserver.AuthAnonymous {
		t.Fatalf("auth = %q", recorder.routes[0].Auth)
	}
	// Disposing the fiber runs the effect's cleanup: the route is removed.
	if err := root.DisposeAll(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
	if recorder.removed != 1 {
		t.Fatalf("removed = %d", recorder.removed)
	}
}

func TestRejectsInvalidConfigBeforeRouteRegistration(t *testing.T) {
	cases := []struct {
		label  string
		config func(webhookgithub.Config) webhookgithub.Config
		want   string
	}{
		{"empty source", func(c webhookgithub.Config) webhookgithub.Config { c.Source = ""; return c }, "source"},
		{"padded source", func(c webhookgithub.Config) webhookgithub.Config { c.Source = " primary"; return c }, "source"},
		{"relative path", func(c webhookgithub.Config) webhookgithub.Config { c.Path = "github"; return c }, "path"},
		{"root path", func(c webhookgithub.Config) webhookgithub.Config { c.Path = "/"; return c }, "path"},
		{"trailing slash", func(c webhookgithub.Config) webhookgithub.Config { c.Path = "/github/"; return c }, "path"},
		{"query", func(c webhookgithub.Config) webhookgithub.Config { c.Path = "/github?q=1"; return c }, "path"},
		{"fragment", func(c webhookgithub.Config) webhookgithub.Config { c.Path = "/github#x"; return c }, "path"},
		{"credential ref", func(c webhookgithub.Config) webhookgithub.Config { c.SecretEnv = "not valid"; return c }, "credential ref"},
	}
	for _, testCase := range cases {
		t.Run(testCase.label, func(t *testing.T) {
			recorder := &routeRecorder{}
			root := configRoot(t)
			err := webhookgithub.ApplyWith(root, testCase.config(validConfig()), recorder)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error = %v, want %q", err, testCase.want)
			}
			if len(recorder.routes) != 0 {
				t.Fatalf("route registered: %+v", recorder.routes)
			}
		})
	}
}
