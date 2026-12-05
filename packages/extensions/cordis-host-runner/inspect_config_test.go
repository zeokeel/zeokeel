// Port of DSH packages/extensions/cordis-host-runner/tests/inspect-providers.spec.ts's
// Config section: the live Loader directory, one entry's projected JSON
// Schema, and the query refusals.

package cordishostrunner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// configProbeSchema is the native Schemastery Config the `configured` probe
// declares.
var configProbeSchema = schemastery.Object(
	schemastery.Field("verbose", schemastery.Boolean().Default(false)),
	schemastery.Field("label", schemastery.String()),
)

// configuredPlugin is a plugin row with a native Config schema.
type configuredPlugin struct{}

func (configuredPlugin) Name() string                                { return "configured" }
func (configuredPlugin) ConfigSchema() cordis.ConfigSchema           { return configProbeSchema }
func (configuredPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// plainPlugin is a plugin row with no Config schema.
type plainPlugin struct{}

func (plainPlugin) Name() string                                { return "plain" }
func (plainPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// configFixture is one root with a real Loader and the inspect providers.
type configFixture struct {
	root     cordis.Context
	loader   *loader.Loader
	registry *CordisInspectRegistry
}

// composeConfig mounts a Loader with four rows — a native Config schema, no
// Config, a group carrier, and a disabled row — then the runner row beside it.
func composeConfig(t *testing.T) *configFixture {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	// The runner row injects `tools`; the Config provider itself needs only the
	// Loader.
	hostTools(t, root)
	lookup := func(name string) (registry.Factory, bool) {
		switch name {
		case "configured":
			return func() cordis.Plugin { return configuredPlugin{} }, true
		case "plain":
			return func() cordis.Plugin { return plainPlugin{} }, true
		}
		return nil, false
	}
	service, _, err := loader.Start(root, loader.Options{
		Lookup:   lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Mount([]loader.EntryOptions{
		{"id": "cfg", "name": "configured", "config": map[string]any{"verbose": true}},
		{"id": "plain", "name": "plain"},
		{"id": "group", "name": "cordis:group", "group": true, "config": []any{}},
		{"id": "off", "name": "configured", "disabled": true},
	}); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(&Plugin{}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	registry, err := cordis.Require(root, InspectKey)
	if err != nil {
		t.Fatal(err)
	}
	return &configFixture{root: root, loader: service, registry: registry}
}

// listConfigs runs one Config query and returns the plain JSON answer.
func (f *configFixture) listConfigs(t *testing.T, input string) (any, error) {
	t.Helper()
	value, err := f.registry.Query(InspectPlatformHost, "Config", "listConfigs",
		json.RawMessage(input), nil, context.Background())
	return value, err
}

// configDirectory decodes a directory page.
type configDirectory struct {
	Entries []struct {
		ID      string `json:"id"`
		PatchID string `json:"patchId"`
		Name    string `json:"name"`
		Status  string `json:"status"`
	} `json:"entries"`
	Total      int  `json:"total"`
	NextOffset *int `json:"nextOffset"`
}

// project decodes one answer into a generic JSON object.
func decodeConfigPage(t *testing.T, value any) configDirectory {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var page configDirectory
	if err := json.Unmarshal(encoded, &page); err != nil {
		t.Fatal(err)
	}
	return page
}

// TestConfigListsEveryLiveEntry covers DSH's directory page: Loader ids, patch
// ids, and the five Config statuses.
func TestConfigListsEveryLiveEntry(t *testing.T) {
	f := composeConfig(t)
	value, err := f.listConfigs(t, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	page := decodeConfigPage(t, value)
	if page.Total != 4 || page.NextOffset != nil || len(page.Entries) != 4 {
		t.Fatalf("page = %+v", page)
	}
	want := []struct{ id, name, status string }{
		{"cfg", "configured", configStatusSchema},
		{"plain", "plain", configStatusAbsent},
		{"group", "cordis:group", configStatusTree},
		{"off", "configured", configStatusInactive},
	}
	for index, expected := range want {
		got := page.Entries[index]
		if got.ID != expected.id || got.PatchID != expected.id || got.Name != expected.name || got.Status != expected.status {
			t.Fatalf("entry %d = %+v, want %+v", index, got, expected)
		}
	}
	// A directory row carries no Config document.
	encoded, _ := json.Marshal(value)
	if strings.Contains(string(encoded), `"$defs"`) || strings.Contains(string(encoded), `"native"`) {
		t.Fatalf("directory leaked a Config document: %s", encoded)
	}
	// The exact plugin name limits the directory to its own rows.
	value, err = f.listConfigs(t, `{"name":"configured"}`)
	if err != nil {
		t.Fatal(err)
	}
	filtered := decodeConfigPage(t, value)
	if filtered.Total != 2 || len(filtered.Entries) != 2 {
		t.Fatalf("filtered = %+v", filtered)
	}
	// Paging reports the next offset and stops at the last page.
	value, err = f.listConfigs(t, `{"offset":1,"limit":2}`)
	if err != nil {
		t.Fatal(err)
	}
	paged := decodeConfigPage(t, value)
	if len(paged.Entries) != 2 || paged.Entries[0].ID != "plain" || paged.NextOffset == nil || *paged.NextOffset != 3 {
		t.Fatalf("paged = %+v", paged)
	}
	value, err = f.listConfigs(t, `{"offset":3,"limit":2}`)
	if err != nil {
		t.Fatal(err)
	}
	last := decodeConfigPage(t, value)
	if len(last.Entries) != 1 || last.NextOffset != nil {
		t.Fatalf("last page = %+v", last)
	}
}

// TestConfigProjectsOneEntrySchema covers DSH's entry query: the entry's own
// row plus its projected JSON Schema 2020-12 document.
func TestConfigProjectsOneEntrySchema(t *testing.T) {
	f := composeConfig(t)
	value, err := f.listConfigs(t, `{"entry":"cfg"}`)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(value)
	var entry struct {
		ID             string   `json:"id"`
		PatchID        string   `json:"patchId"`
		Name           string   `json:"name"`
		Status         string   `json:"status"`
		AcceptsMissing any      `json:"acceptsMissing"`
		Limitations    []string `json:"limitations"`
		Schema         struct {
			Schema string `json:"$schema"`
			Defs   map[string]struct {
				Type string `json:"type"`
			} `json:"$defs"`
			// The Config root is itself a value position, so the projector
			// wraps it in `anyOf` with the loader-expression reference.
			AnyOf []struct {
				Type       []string                   `json:"type"`
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"anyOf"`
		} `json:"schema"`
	}
	if err := json.Unmarshal(encoded, &entry); err != nil {
		t.Fatalf("%v: %s", err, encoded)
	}
	if entry.ID != "cfg" || entry.Status != configStatusSchema {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.AcceptsMissing == nil {
		t.Fatalf("no acceptsMissing: %s", encoded)
	}
	if entry.Limitations == nil {
		t.Fatalf("no limitations: %s", encoded)
	}
	if entry.Schema.Schema != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatalf("schema head = %+v", entry.Schema)
	}
	if _, ok := entry.Schema.Defs["loaderExpression"]; !ok {
		t.Fatalf("no loaderExpression definition: %s", encoded)
	}
	if len(entry.Schema.AnyOf) != 2 || strings.Join(entry.Schema.AnyOf[0].Type, ",") != "object,null" {
		t.Fatalf("root anyOf = %+v", entry.Schema.AnyOf)
	}
	if _, ok := entry.Schema.AnyOf[0].Properties["verbose"]; !ok {
		t.Fatalf("verbose not projected: %s", encoded)
	}
	if _, ok := entry.Schema.AnyOf[0].Properties["label"]; !ok {
		t.Fatalf("label not projected: %s", encoded)
	}
	// A row without a Config schema answers its own row only.
	value, err = f.listConfigs(t, `{"entry":"plain"}`)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ = json.Marshal(value)
	if strings.Contains(string(encoded), `"$defs"`) {
		t.Fatalf("absent row carried a schema: %s", encoded)
	}
}

// TestConfigInactiveWhenTheFiberIsGone covers DSH's `fiber.uid === null` half
// of the inactive condition: a disposed fiber keeps its pointer but has no
// registry identity, so its row can no longer describe a Config.
func TestConfigInactiveWhenTheFiberIsGone(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	fiber, err := root.Plugin(configuredPlugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !liveFiber(fiber) {
		t.Fatal("a live fiber must report an identity")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if liveFiber(fiber) {
		t.Fatal("a disposed fiber must report no identity")
	}
	if liveFiber(nil) {
		t.Fatal("a missing fiber must not report an identity")
	}
}

// TestConfigRefusals covers DSH's query refusals.
func TestConfigRefusals(t *testing.T) {
	f := composeConfig(t)
	_, err := f.listConfigs(t, `{"entry":"missing"}`)
	if code := inspectCode(err); code != InspectTargetNotFound {
		t.Fatalf("unknown entry = %q (%v)", code, err)
	}
	if message := err.Error(); message != `unknown entry id "missing"` {
		t.Fatalf("unknown entry message = %q", message)
	}
	for _, testCase := range []struct{ input, want string }{
		{`{"offset":-1}`, "invalid arguments: offset must be a non-negative integer"},
		{`{"offset":1.5}`, "invalid arguments: offset must be a non-negative integer"},
		{`{"limit":0}`, "invalid arguments: limit must be an integer from 1 to 100"},
		{`{"limit":101}`, "invalid arguments: limit must be an integer from 1 to 100"},
		{`{"entry":""}`, "invalid arguments: entry must be a non-empty string"},
		{`{"name":"configured","entry":""}`, "invalid arguments: entry must be a non-empty string"},
	} {
		_, err := f.listConfigs(t, testCase.input)
		if code := inspectCode(err); code != InspectFailed {
			t.Fatalf("%s: code = %q (%v)", testCase.input, code, err)
		}
		if !strings.HasSuffix(err.Error(), testCase.want) {
			t.Fatalf("%s: message = %q", testCase.input, err.Error())
		}
	}
	// Without a Loader the provider states the composition it needs.
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	hostTools(t, root)
	fiber, err := root.Plugin(&Plugin{}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	registry, err := cordis.Require(root, InspectKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = registry.Query(InspectPlatformHost, "Config", "listConfigs", json.RawMessage(`{}`), nil, context.Background())
	if code := inspectCode(err); code != InspectFailed {
		t.Fatalf("no loader: code = %q (%v)", code, err)
	}
	if !strings.HasSuffix(err.Error(), "Config inspection requires the Loader that mounted this profile; this Host was composed without one") {
		t.Fatalf("no loader: message = %q", err.Error())
	}
}
