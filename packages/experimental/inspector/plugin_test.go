// Mounting the Loader row on a real kernel with the real `webServer` and
// `connection` services: the row activates, provides `ctx.inspector`, registers
// the bootstrap fetch route and the authenticated DevTools routes, and injects
// the browser bootstrap into the index.

package inspector

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func mountPlugin(t *testing.T) (cordis.Context, *webserver.WebServer, *connection.HostConnectionService) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{connection.Plugin{}, nil},
		{&Plugin{}, map[string]any{"captureFetch": false}},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	webServer, ok := cordis.Get(root, webserver.Key)
	if !ok || webServer == nil {
		t.Fatal("webServer service is missing")
	}
	conn, ok := cordis.Get(root, connection.Key)
	if !ok || conn == nil {
		t.Fatal("connection service is missing")
	}
	return root, webServer, conn
}

func TestTheLoaderRowProvidesTheInspectorServiceAndRoutes(t *testing.T) {
	root, webServer, conn := mountPlugin(t)

	service, ok := cordis.Get(root, ServiceKey)
	if !ok || service == nil {
		t.Fatal("the inspector service is not provided")
	}

	// The bootstrap route answers the owner with the browser bootstrap JSON.
	peer, err := connection.NewPeer(root, connection.PeerOptions{Principal: connection.OwnerPrincipal()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Dispose() })
	request := httptest.NewRequest(http.MethodGet, "http://host"+InspectorBootstrapPath, nil)
	response, err := conn.CreateSharedFetchHandler("/api").Fetch(request, peer)
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != http.StatusOK {
		t.Fatalf("bootstrap route = %d", response.Status)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	value, err := sessionformat.ParseJSON(body)
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := ParseClientBootstrap(value)
	if err != nil {
		t.Fatalf("bootstrap body %s: %v", body, err)
	}
	if !strings.HasPrefix(bootstrap.Endpoint, "ws://127.0.0.1:") ||
		!strings.HasPrefix(bootstrap.Protocol, "dsh-inspector-v0-") {
		t.Fatalf("bootstrap = %+v", bootstrap)
	}

	// The DevTools prefix is owner-only.
	recorder := httptest.NewRecorder()
	webServer.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, DevtoolsPath+"/devtools_app.html", nil))
	if recorder.Code == http.StatusOK {
		t.Fatalf("the DevTools route answered %d to an anonymous request", recorder.Code)
	}

	// The injected bootstrap names the global the Client face reads.
	injections := webServer.CollectIndexInjections(nil)
	found := false
	for _, injection := range injections {
		if injection.Kind == webserver.KindGlobal && injection.Name == "__DSH_INSPECTOR__" {
			found = true
			shape, ok := injection.Value.(*sessionformat.Object)
			if !ok {
				t.Fatalf("injected bootstrap = %T", injection.Value)
			}
			endpoint, _ := shape.Get("endpoint")
			if text, _ := endpoint.(string); !strings.HasPrefix(text, "ws://127.0.0.1:") {
				t.Fatalf("injected endpoint = %v", endpoint)
			}
		}
	}
	if !found {
		t.Fatalf("no __DSH_INSPECTOR__ injection: %+v", injections)
	}

	// The service answers the shared Cordis tree query against the live Worker.
	tree := waitForTree(t, service.Cordis(), 5*time.Second)
	if tree.Host == nil || tree.Host.Source.Label != "Host" {
		t.Fatalf("tree = %+v", tree.Host)
	}
}

func TestTheRowRejectsAnInvalidConfigWithoutLeakingTheService(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{connection.Plugin{}, nil},
	} {
		if fiber, err := root.Plugin(step.plugin, step.config); err != nil || fiber.State() != cordis.Active {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	// The schema accepts any string origin; the documented canonical-origin
	// rule rejects this one, and the row must fail instead of half-starting.
	config, err := ResolveConfig(map[string]any{"captureFetch": false, "clientOrigins": []any{"http://localhost:3000/"}})
	if err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, map[string]any{
		"captureFetch":  false,
		"clientOrigins": []any{"http://localhost:3000/"},
	})
	if err == nil && fiber.State() == cordis.Active {
		t.Fatal("the row must not activate with a non-canonical client origin")
	}
	if _, ok := cordis.Get(root, ServiceKey); ok {
		t.Fatal("a rejected activation must not leave the inspector service")
	}
	if applyErr := Apply(root, config); applyErr == nil {
		t.Fatal("Apply must report the canonical-origin failure")
	}
}

func TestTheRowRollsBackWhenARequiredServiceIsMissing(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	config, err := ResolveConfig(map[string]any{"captureFetch": false})
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(root, config); err == nil {
		t.Fatal("Apply must fail without webServer and connection")
	}
	if _, ok := cordis.Get(root, ServiceKey); ok {
		t.Fatal("a failed activation must not leave the inspector service")
	}
}
