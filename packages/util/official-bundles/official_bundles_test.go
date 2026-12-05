// Port of DSH packages/util/official-bundles/tests/official-bundles.spec.ts.

package officialbundles

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestOffersExactlyTheTwoNativeSubagentIntegrationsOnDemand(t *testing.T) {
	want := []string{"@deepseek-ai/dsh-subagent-claude-code", "@deepseek-ai/dsh-subagent-codex"}
	if !reflect.DeepEqual(OnDemandBundles, want) {
		t.Fatalf("on demand = %v", OnDemandBundles)
	}
}

func TestEmbedsOfflineLocalizedMetadataInListOrder(t *testing.T) {
	icon := regexp.MustCompile(`^data:image/svg\+xml;base64,`)
	nonSpace := regexp.MustCompile(`\S`)
	for _, c := range []struct {
		name    string
		names   []string
		catalog []OfficialBundleCatalogEntry
	}{
		{"on-demand", OnDemandBundles, OfficialOnDemandCatalog},
		{"connector", ConnectorBundles, OfficialConnectorCatalog},
	} {
		var got []string
		for _, entry := range c.catalog {
			got = append(got, entry.PackageName)
			if !icon.MatchString(entry.Meta.Icon) {
				t.Errorf("%s %s icon", c.name, entry.PackageName)
			}
			for _, text := range []struct{ field string }{{"title"}, {"description"}} {
				value := entry.Meta.Title
				if text.field == "description" {
					value = entry.Meta.Description
				}
				for _, language := range []string{"en", "zh"} {
					if s, ok := value.Get(language); !ok || !nonSpace.MatchString(s) {
						t.Errorf("%s %s %s.%s missing", c.name, entry.PackageName, text.field, language)
					}
				}
			}
			raw, _ := json.Marshal(entry)
			if strings.Contains(string(raw), `"version"`) {
				t.Errorf("%s carries a version", entry.PackageName)
			}
		}
		if !reflect.DeepEqual(got, c.names) {
			t.Errorf("%s catalog order = %v", c.name, got)
		}
	}
}

func TestOptionalOfficeBundleShipsDisabledInMoreWithExperimentalBadge(t *testing.T) {
	office := "@deepseek-ai/dsh-office-frame-forwarding-bundle"
	if !slices.Contains(OptionalBundles, office) || !slices.Contains(MoreBundles, office) || !ExperimentalBundles[office] || HiddenBundles[office] {
		t.Fatal("office bundle presentation")
	}
	for _, template := range ProfileTemplates {
		if slices.Contains(template.Bundles, office) {
			t.Fatal("office bundle selected by a template")
		}
	}
}

func TestShippedProfileTemplatesStackOnBaseExceptMinimalSDK(t *testing.T) {
	want := map[string]ProfileTemplate{
		"acp":         {Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-acp-app"}},
		"web":         {Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app"}},
		"headless":    {Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-headless"}},
		"sdk":         {Bundles: []string{"@deepseek-ai/dsh-base", "@deepseek-ai/dsh-sdk-app"}},
		"sdk-minimal": {Bundles: []string{"@deepseek-ai/dsh-sdk-minimal"}},
	}
	if !reflect.DeepEqual(ProfileTemplates, want) {
		t.Fatalf("templates = %v", ProfileTemplates)
	}
	if len(ProfileTemplateNames) != len(ProfileTemplates) {
		t.Fatal("template names out of sync")
	}
	for _, name := range ProfileTemplateNames {
		if _, ok := ProfileTemplates[name]; !ok {
			t.Fatalf("template name %s", name)
		}
	}
}
