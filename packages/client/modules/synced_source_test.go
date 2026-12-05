// Go-only test: every reference row that publishes a `config` projects to
// exactly the reference values.
//
// testdata/dsh/boot-graph.json is the DSH `pluginEvents/follow` baseline of an
// empty home. DSH fills each row's config from its schema defaults
// (`fiber.effectiveConfig` → top-level volatile fields). This test resolves the
// same schemas from the compile-time registry and projects them through
// SyncedValues, so the 14 rows the reference publishes with config — and only
// those — are pinned without booting a profile.

package modules

import (
	"os"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"

	// The rows the reference publishes with a config, linked so the registry
	// resolves them exactly as the web profile does.
	_ "github.com/zeokeel/zeokeel/packages/client/connection"
	_ "github.com/zeokeel/zeokeel/packages/client/locale"
	_ "github.com/zeokeel/zeokeel/packages/client/shortcuts"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-account-notifications"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-chat"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-context-menu"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-conversation"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-settings"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-settings-account"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-settings-general"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-settings-models"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-sidebar-documentpreview"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-theme"
	_ "github.com/zeokeel/zeokeel/packages/client/ui-workspace"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

func TestReferenceRowConfigsProjectFromTheirSchemas(t *testing.T) {
	data, err := os.ReadFile("../../../testdata/dsh/boot-graph.json")
	if err != nil {
		t.Fatal(err)
	}
	// Parse in wire order: DSH builds each row's config object by iterating the
	// synced fields in schema order, so the member order is part of the frame.
	decoded, err := parseOrderedJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	graph, ok := decoded.(jsObject)
	if !ok {
		t.Fatalf("frame is %T", decoded)
	}
	graphValue, _ := graph.get("graph")
	graphObject, _ := graphValue.(jsObject)
	entriesValue, _ := graphObject.get("entries")
	entries, _ := entriesValue.([]any)
	published := 0
	for _, item := range entries {
		row, ok := item.(jsObject)
		if !ok {
			t.Fatalf("row is %T", item)
		}
		idValue, _ := row.get("id")
		id, _ := idValue.(string)
		wantConfig, hasConfig := row.get("config")
		if !hasConfig {
			continue
		}
		published++
		factory, ok := registry.Lookup(id)
		if !ok {
			t.Fatalf("%s publishes a config but has no Go implementation here", id)
		}
		declarer, declares := factory().(cordis.PluginConfigSchema)
		if !declares {
			t.Fatalf("%s publishes a config but declares no schema", id)
		}
		schema, ok := declarer.ConfigSchema().(*schemastery.Schema)
		if !ok || schema == nil {
			t.Fatalf("%s declares a non-Schemastery schema", id)
		}
		resolved, err := schema.Validate(map[string]any{})
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		values, err := SyncedValues(schema, resolved, id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if got, want := jsonStringify(values), jsonStringify(wantConfig); got != want {
			t.Fatalf("%s config\n got %s\nwant %s", id, got, want)
		}
	}
	if published != 14 {
		t.Fatalf("compared %d rows with config in the reference", published)
	}
}
