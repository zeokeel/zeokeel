// Shared fixtures for the ported DSH connection specs.

package connection

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// funcPlugin is DSH's inline `{inject, apply}` plugin object.
type funcPlugin struct {
	name   string
	inject []string
	apply  func(cordis.Context) error
}

func (p funcPlugin) Name() string {
	if p.name == "" {
		return "fixture"
	}
	return p.name
}
func (p funcPlugin) Inject() []string { return p.inject }
func (p funcPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	if p.apply == nil {
		return nil
	}
	return p.apply(ctx)
}

func newRoot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	return root
}

func plugin(t *testing.T, ctx cordis.Context, p cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(p, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", p.Name(), err)
	}
	return fiber
}

func ok[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// mounted composes WebServer and the Connection plugin on a fresh root.
type mountedHost struct {
	root       cordis.Context
	server     *webserver.WebServer
	connection *HostConnectionService
	fiber      *cordis.Fiber
	origin     string
}

func mount(t *testing.T, config cordis.Value) *mountedHost {
	t.Helper()
	root := newRoot(t)
	plugin(t, root, webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0})
	fiber := plugin(t, root, Plugin{}, config)
	server, _ := root.Get(webserver.Key)
	service, found := root.Get(Key)
	if !found {
		t.Fatal("connection not provided")
	}
	port, _ := server.Port()
	return &mountedHost{root: root, server: server, connection: service, fiber: fiber, origin: "http://127.0.0.1:" + strconv.Itoa(port)}
}

type httpResult struct {
	status int
	header http.Header
	body   []byte
}

func do(t *testing.T, method, target string, header http.Header, body []byte) httpResult {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, values := range header {
		if http.CanonicalHeaderKey(name) == "Host" {
			request.Host = values[0]
			continue
		}
		request.Header[http.CanonicalHeaderKey(name)] = values
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return httpResult{status: response.StatusCode, header: response.Header, body: data}
}

func jsonHeader() http.Header { return http.Header{"Content-Type": {"application/json"}} }
