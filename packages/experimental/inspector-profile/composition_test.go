// Acceptance: the bundle's patch inserts its three rows over a host that
// provides the base services; every row resolves to a Go implementation through
// the real Loader, activates, and the `experimental-inspector` row really
// provides the `inspector` service and its authenticated routes.

package inspectorprofile_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	_ "github.com/zeokeel/zeokeel/packages/experimental/client-ui-stats"
	inspector "github.com/zeokeel/zeokeel/packages/experimental/inspector"
	inspectorprofile "github.com/zeokeel/zeokeel/packages/experimental/inspector-profile"
	_ "github.com/zeokeel/zeokeel/packages/experimental/session-inspector"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func TestThePatchInsertsAndActivatesAllThreeRows(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0}},
		{connection.Plugin{}, nil},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}

	instance, _, err := loader.Start(root, loader.Options{
		Lookup:   registry.Lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries := make([]loader.EntryOptions, 0, len(inspectorprofile.Rows))
	for _, row := range inspectorprofile.Entries() {
		entries = append(entries, loader.EntryOptions(row))
	}
	if err := instance.Mount(entries); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if unresolved := instance.Unresolved(); len(unresolved) != 0 {
		t.Fatalf("unresolved rows: %v", unresolved)
	}
	for _, row := range inspectorprofile.Rows {
		entry, err := instance.Resolve(row.ID)
		if err != nil || !entry.Active() {
			t.Fatalf("row %s is not active: %v", row.ID, err)
		}
	}

	// The inspector row must really publish the Cordis service.
	webServer, ok := cordis.Get(root, webserver.Key)
	if !ok || webServer == nil {
		t.Fatal("webServer service is missing")
	}
	conn, ok := cordis.Get(root, connection.Key)
	if !ok || conn == nil {
		t.Fatal("connection service is missing")
	}
	service, ok := cordis.Get(root, inspector.ServiceKey)
	if !ok || service == nil {
		t.Fatal("the inspector row did not provide the inspector service")
	}
	peer, err := connection.NewPeer(root, connection.PeerOptions{Principal: connection.OwnerPrincipal()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Dispose() })
	response, err := conn.CreateSharedFetchHandler("/api").Fetch(
		httptest.NewRequest(http.MethodGet, "http://host"+inspector.InspectorBootstrapPath, nil), peer)
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != http.StatusOK {
		t.Fatalf("bootstrap route = %d", response.Status)
	}

	// And its authenticated DevTools route, which anonymous callers cannot use.
	recorder := httptest.NewRecorder()
	webServer.Handler().ServeHTTP(recorder,
		httptest.NewRequest(http.MethodGet, inspector.DevtoolsPath+"/devtools_app.html", nil))
	if recorder.Code == http.StatusOK {
		t.Fatalf("the DevTools route answered %d anonymously", recorder.Code)
	}

	// The Client stats row is a browser-only contribution: its Host face is the
	// inert row DSH ships, and the bundle still composes because of it.
	if _, err := instance.Resolve("client-ui-stats"); err != nil {
		t.Fatalf("client-ui-stats row: %v", err)
	}
}
