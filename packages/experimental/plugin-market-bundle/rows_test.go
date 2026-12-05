// Go-only tests for the bundle's patch (DSH ships no test file for this
// package).
//
// The bundle's patch is data here, so the tests pin it against the published
// package patch (when the npm packages are installed), and mount the rows
// through the real Loader the way the profile composer inserts them: both
// rows resolve and activate, the market answers its Remote namespace over the
// composed Host transport, and without a profile the market row stays
// disabled exactly as the patch's `!!js` expression says.

package pluginmarketbundle

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	_ "github.com/zeokeel/zeokeel/internal/browseronly"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	pluginmarket "github.com/zeokeel/zeokeel/packages/boot/plugin-market"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// published locates a file of the installed npm package.
func published(t *testing.T, rel string) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-experimental-plugin-market-bundle", filepath.FromSlash(rel))
	if _, err := os.Stat(path); err != nil {
		t.Skipf("published DSH packages are not installed at %s", path)
	}
	return path
}

// DSH: inserts the market Host service, disabled outside a profile, then the
// Discover tab.
func TestRowsMatchThePublishedPatch(t *testing.T) {
	want := []Row{
		{ID: "plugin-market", Name: "@deepseek-ai/dsh-plugin-market", Disabled: "!ctx.get('profileContext')"},
		{ID: "ui-plugin-market", Name: "@deepseek-ai/dsh-client-ui-plugin-market"},
	}
	if !reflect.DeepEqual(Rows, want) {
		t.Fatalf("%+v", Rows)
	}
	file := published(t, "cordis.patch.yml")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// The composer's own reader: the published patch, composed over an empty
	// root, must yield exactly the entries this table describes (the `!!js`
	// node included).
	patches, err := include.ParsePatchList(file, string(text))
	if err != nil {
		t.Fatal(err)
	}
	composed := include.ComposeEntries([][]include.PatchOptions{patches}, nil)
	if !reflect.DeepEqual(composed, Options()) {
		t.Fatalf("composed %+v, Go table %+v", composed, Options())
	}
}

func TestRowsHaveUniqueIDsAndNames(t *testing.T) {
	seen := map[string]bool{}
	for _, row := range Rows {
		if row.ID == "" || row.Name == "" || seen[row.ID] || seen[row.Name] {
			t.Fatalf("incomplete or duplicate row: %+v", row)
		}
		seen[row.ID], seen[row.Name] = true, true
	}
}

// marketManager is the `pluginManager` surface the market annotates with; the
// composition test reads no index, so it reports an empty profile.
type marketManager struct{}

func (marketManager) ListBundles() ([]pluginmanager.BundleInfo, error) {
	return []pluginmanager.BundleInfo{}, nil
}

func (marketManager) ListVersionExemptions() (pluginmanager.VersionExemptions, error) {
	return pluginmanager.VersionExemptions{Exemptions: map[string][]string{}, Warnings: []string{}}, nil
}

// hostServices provides what the bundle's rows inject beyond the gateway
// transport: the `pluginManager` the market annotates with, and, when
// `profile` is set, the launcher's `profileContext` service (DSH's profile
// boot).
type hostServices struct {
	profile *appboot.ProfileContext
}

func (hostServices) Name() string { return "plugin-market-bundle-host" }

func (h hostServices) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := cordis.Provide(ctx, cordis.NewServiceKey[pluginmarket.MarketPluginManager](pluginmanager.ServiceName),
		pluginmarket.MarketPluginManager(marketManager{})); err != nil {
		return err
	}
	if h.profile == nil {
		return nil
	}
	_, err := cordis.Provide(ctx, appboot.ProfileContextKey, h.profile)
	return err
}

// mountRows starts the real Loader on the composed Host and inserts every row
// in patch order, as the profile composer does.
func mountRows(t *testing.T, h *gatewaytest.Host) *loader.Loader {
	t.Helper()
	l, _, err := loader.Start(h.Root, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, options := range Options() {
		if _, err := l.Create(options, "", -1); err != nil {
			t.Fatalf("%s: %v", options["id"], err)
		}
	}
	h.Root.WhenIdle()
	return l
}

// DSH: in a profile both rows mount, and the market service answers
// `pluginMarket/listIndexes` with the configured sources (none by default).
func TestTheBundleRowsMountAndListIndexesInAProfile(t *testing.T) {
	directory := t.TempDir()
	h := gatewaytest.Compose(t, gatewaytest.Step{Plugin: hostServices{profile: &appboot.ProfileContext{
		Name: "test", Dir: directory, PatchPath: filepath.Join(directory, "cordis.patch.yml"), Home: directory,
	}}})
	l := mountRows(t, h)
	for _, row := range Rows {
		entry, ok := l.Store(row.ID)
		if !ok || !entry.Active() || entry.Disabled() {
			t.Fatalf("row %s did not activate: %+v", row.ID, entry)
		}
	}
	if _, ok := cordis.Get(h.Root, pluginmarket.Key); !ok {
		t.Fatal("the pluginMarket service is not mounted")
	}
	status, body := h.Call(t, "pluginMarket/listIndexes", `{}`)
	if want := gatewaytest.Value(`[]`); status != 200 || body != want {
		t.Fatalf("listIndexes %d %s", status, body)
	}
}

// DSH: outside a profile the patch disables the market row (`!!js
// !ctx.get('profileContext')`), so the service never mounts while the Discover
// tab row still activates.
func TestTheMarketRowStaysDisabledWithoutAProfile(t *testing.T) {
	h := gatewaytest.Compose(t, gatewaytest.Step{Plugin: hostServices{}})
	l := mountRows(t, h)
	entry, ok := l.Store("plugin-market")
	if !ok || entry.Active() || !entry.Disabled() || entry.ActivationError() != nil {
		t.Fatalf("plugin-market row: %+v", entry)
	}
	if _, ok := cordis.Get(h.Root, pluginmarket.Key); ok {
		t.Fatal("the disabled row mounted pluginMarket")
	}
	ui, ok := l.Store("ui-plugin-market")
	if !ok || !ui.Active() {
		t.Fatalf("ui-plugin-market row: %+v", ui)
	}
}
