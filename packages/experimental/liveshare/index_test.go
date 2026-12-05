// Port of DSH packages/experimental/liveshare/tests/share-host-listeners.spec.ts
// (the mounting half) and the bundle-row assertions of
// tests/host-restore.spec.ts.
//
// The bundle's own cordis.patch.yml is layered over a base config through the
// real Loader: the row must resolve, activate, provide `liveshareShares`, and
// leave nothing behind when the profile unloads. The patch's `!!js` defaults are
// evaluated by the Loader's evaluator, exactly as DSH's profile composer does.

package liveshare

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

const compositionBase = `- name: '@deepseek-ai/dsh-client-connection'
- name: '@deepseek-ai/dsh-typert-registry'
`

func compositionModules() map[string]registry.Factory {
	return map[string]registry.Factory{
		connection.PackageName:     func() cordis.Plugin { return connection.Plugin{} },
		typertregistry.PackageName: func() cordis.Plugin { return typertregistry.Plugin{} },
		PackageName:                func() cordis.Plugin { return &Plugin{} },
	}
}

func TestBundleRowActivatesThroughTheLoader(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "cordis.yml")
	if err := os.WriteFile(configPath, []byte(compositionBase), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle, err := include.ReadPatchFile(filepath.Join("testdata", "cordis.patch.yml"))
	if err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(dir, "liveshare", "owner-shares.json")
	quote := func(value string) string { encoded, _ := json.Marshal(value); return string(encoded) }
	config := strings.Join([]string{
		"- id: liveshare-share-host",
		"  config:",
		"    ownerIdentityProvider: !!js process.env.LIVESHARE_OWNER_PROVIDER_ID",
		"    ownerIdentityTenant: !!js process.env.LIVESHARE_OWNER_TENANT_ID",
		"    ownerIdentitySubject: !!js process.env.LIVESHARE_OWNER_SUBJECT_ID",
		"    allowedSubjectIds: !!js (process.env.LIVESHARE_ALLOWED_SUBJECTS ?? '').split(',').map((value) => value.trim()).filter((value) => value !== '')",
		"    ownerStateFile: " + quote(stateFile),
	}, "\n")
	t.Setenv("LIVESHARE_OWNER_PROVIDER_ID", "example")
	t.Setenv("LIVESHARE_OWNER_TENANT_ID", "tenant-a")
	t.Setenv("LIVESHARE_OWNER_SUBJECT_ID", "example:tenant-a:owner")
	t.Setenv("LIVESHARE_ALLOWED_SUBJECTS", " viewer-one , ,")
	overrides, err := include.ParsePatchList("test.patch.yml", config)
	if err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	modules := compositionModules()
	l, _, err := loader.Start(root, loader.Options{BaseDir: dir, Lookup: func(name string) (registry.Factory, bool) {
		factory, ok := modules[name]
		return factory, ok
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, configPath, append(bundle, overrides...)); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	for _, entry := range l.Entries() {
		if entry.Disabled() || entry.IsGroup() {
			continue
		}
		if !entry.Active() {
			t.Fatalf("entry %s (%s) did not activate: %v", entry.Name(), entry.ID(), entry.ActivationError())
		}
	}
	// The bundle row is the one that mounted, and it provides the service.
	var mounted *loader.Entry
	for _, entry := range l.Entries() {
		if entry.Name() == PackageName {
			mounted = entry
		}
	}
	if mounted == nil || !mounted.Active() {
		t.Fatal("the bundle row is not mounted")
	}
	service, ok := cordis.Get(root, Key)
	if !ok || service == nil {
		t.Fatal("liveshareShares is not provided")
	}
	conn, _ := cordis.Get(root, connection.Key)
	// The four owner sign-in routes are registered.
	handler := conn.CreateSharedFetchHandler(connection.APIPath)
	for _, path := range []string{"/api/liveshare.ownerCredential", "/api/liveshare.ownerLoginStart",
		"/api/liveshare.ownerLoginStatus", "/api/liveshare.ownerLoginCancel"} {
		request, err := http.NewRequest(http.MethodPost, "http://127.0.0.1"+path, strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if mode := handler.RequestBodyMode(http.MethodPost, request.URL); mode != connection.BodyBuffered {
			t.Fatalf("%s body mode = %v", path, mode)
		}
	}
	// The Remote surface is registered, and no Relay address is in force yet.
	typert, _ := cordis.Get(root, typertregistry.Key)
	if descriptor := typert.Local().Get("liveshareShares/list"); descriptor == nil {
		t.Fatal("liveshareShares/list is not registered")
	}
	if state := service.Operations().Relay(); state.Effective != nil || state.Override != nil {
		t.Fatalf("relay state = %+v", state)
	}
	// The mounted host claims its state directory; every host in one process
	// shares that claim, so the record names this process.
	claimPath := OwnerHostClaimPath(filepath.Dir(stateFile))
	if _, err := os.Stat(claimPath); err != nil {
		t.Fatalf("the mounted host did not claim the owner state: %v", err)
	}
	// Unloading withdraws the routes, the Remote surface, and the claim.
	if err := root.DisposeAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(claimPath); !os.IsNotExist(err) {
		t.Fatalf("the claim outlived the host: %v", err)
	}
	if _, ok := cordis.Get(root, Key); ok {
		t.Fatal("liveshareShares outlived the host")
	}
}

// TestPublishedPatchMatchesTheFixture pins the testdata copy against the
// published bundle patch DSH ships.
func TestPublishedPatchMatchesTheFixture(t *testing.T) {
	path := filepath.Join("..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-experimental-liveshare", "cordis.patch.yml")
	published, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("the published liveshare package is not installed: %v", err)
	}
	fixture, err := os.ReadFile(filepath.Join("testdata", "cordis.patch.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(published) != string(fixture) {
		t.Fatal("the testdata patch differs from the published bundle patch")
	}
	// The patch's defaults are the environment names this port reads.
	for _, name := range []string{"LIVESHARE_OWNER_PROVIDER_ID", "LIVESHARE_OWNER_TENANT_ID", "LIVESHARE_OWNER_SUBJECT_ID",
		"LIVESHARE_OWNER_DISPLAY_NAME", "LIVESHARE_ALLOWED_SUBJECTS", "LIVESHARE_OWNER_STATE_FILE", "LIVESHARE_OWNER_CREDENTIAL_FILE"} {
		if !strings.Contains(string(fixture), name) {
			t.Fatalf("the patch no longer names %s", name)
		}
	}
}

var _ = liveshareprotocol.ProtocolVersion
