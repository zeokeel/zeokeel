// Port of DSH packages/llm/llm-deepseek/tests/listed-catalog.spec.ts.

package llmdeepseek

import (
	"encoding/json"
	"reflect"
	"regexp"
	"testing"
)

func row(base map[string]any, overrides map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overrides {
		out[k] = v
	}
	return out
}

func flashRow() map[string]any {
	return map[string]any{"id": "deepseek-flash", "name": "DeepSeek-V4.1-Flash", "context_window": 1_048_576, "max_output_tokens": 393_216,
		"input_modalities": []any{"text", "image"}, "output_modalities": []any{"text"},
		"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": "in-history"}}}
}

func proRow() map[string]any {
	return map[string]any{"id": "deepseek-v4-pro", "name": "DeepSeek-V4-Pro", "context_window": 1_048_576, "max_output_tokens": 393_216,
		"input_modalities": []any{"text"}, "output_modalities": []any{"text"},
		"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": "leading-only"}}}
}

func requires(version any) map[string]any {
	return map[string]any{"client_requirements": map[string]any{"deepseek-harness": map[string]any{"min_version": version}}}
}

func resolveRows(t *testing.T, rows []map[string]any, overrides map[string]ModelOverride) ListedCatalog {
	t.Helper()
	var listing []ListingEntry
	if rows != nil {
		body, _ := json.Marshal(map[string]any{"data": rows})
		parsed, err := ParseModelListing(body)
		if err != nil {
			t.Fatal(err)
		}
		listing = parsed.Entries
		if listing == nil {
			listing = []ListingEntry{}
		}
	}
	if overrides == nil {
		overrides = map[string]ModelOverride{}
	}
	catalog, err := ResolveListedCatalog(ListedCatalogInput{Listing: listing, Supported: mustConnection(t, Options{}).Models,
		Overrides: overrides, RouteMaxTokens: 256_000, ClientVersion: "0.2.0-rc.1"})
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func ids(models []DeepSeekCatalogModel) []string {
	out := []string{}
	for _, model := range models {
		out = append(out, model.ID)
	}
	return out
}

func TestListedCatalogWithoutListing(t *testing.T) {
	catalog := resolveRows(t, nil, nil)
	if !reflect.DeepEqual(ids(catalog.Offered), []string{"deepseek-flash", "deepseek-v4-pro"}) || !reflect.DeepEqual(catalog.Offered, catalog.Resolution) ||
		len(catalog.Refusals) != 0 || len(catalog.Badges) != 0 {
		t.Fatalf("%+v", catalog)
	}
	catalog = resolveRows(t, nil, map[string]ModelOverride{"deepseek-flash": {ContextWindow: ptr(524_288.0)}, "remote-only": {ContextWindow: ptr(1.0)}})
	if *catalog.Offered[0].ContextWindow != 524_288 || len(catalog.OverrideErrors) != 0 {
		t.Fatalf("%+v", catalog)
	}
}

func TestListedCatalogLayersListedCapabilities(t *testing.T) {
	catalog := resolveRows(t, []map[string]any{proRow(), flashRow()}, nil)
	if !reflect.DeepEqual(ids(catalog.Offered), []string{"deepseek-v4-pro", "deepseek-flash"}) {
		t.Fatal(ids(catalog.Offered))
	}
	encoded, _ := json.Marshal(catalog.Offered[1])
	want := `{"id":"deepseek-flash","name":"DeepSeek-V4.1-Flash","contextWindow":1048576,"maxTokens":256000,"inputModalities":["text","image"],"imageTargetBytes":` +
		jsNumber(DefaultRequestImageTargetBytes) + `,"systemPromptUpdate":"in-history","toolUpdate":"addition-only"}`
	var got, expected any
	_ = json.Unmarshal(encoded, &got)
	_ = json.Unmarshal([]byte(want), &expected)
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("got %s", encoded)
	}
	if catalog.Offered[0].SystemPromptUpdate != "" || catalog.Offered[0].Description == nil {
		t.Fatalf("%+v", catalog.Offered[0])
	}
	pro := resolveRows(t, []map[string]any{{"id": "deepseek-v4-pro", "api_capabilities": map[string]any{"anthropic_messages": map[string]any{}}}}, nil).Offered[0]
	if *pro.Name != "DeepSeek-V4-Pro" || *pro.ContextWindow != 1_048_576 || pro.MaxTokens != nil {
		t.Fatalf("%+v", pro)
	}
	minimal := resolveRows(t, []map[string]any{row(map[string]any{"id": "deepseek-v5", "api_capabilities": map[string]any{"anthropic_messages": map[string]any{}}}, requires("0.1.0"))}, nil).Offered
	if encoded, _ := json.Marshal(minimal); string(encoded) != `[{"id":"deepseek-v5","inputModalities":["text"]}]` {
		t.Fatal(string(encoded))
	}
	if got := *resolveRows(t, []map[string]any{row(proRow(), map[string]any{"max_output_tokens": 100_000})}, nil).Offered[0].MaxTokens; got != 100_000 {
		t.Fatal(got)
	}
	leading := resolveRows(t, []map[string]any{row(flashRow(), map[string]any{"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": "leading-only"}}})}, nil).Offered[0]
	if leading.SystemPromptUpdate != "" {
		t.Fatal(leading.SystemPromptUpdate)
	}
	for _, mode := range []string{"in-history", "addition-only"} {
		flash := resolveRows(t, []map[string]any{row(flashRow(), map[string]any{"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": "in-history", "tool_update": mode}}})}, nil).Offered[0]
		if flash.ToolUpdate != mode {
			t.Fatal(flash.ToolUpdate)
		}
	}
	removed := resolveRows(t, []map[string]any{row(flashRow(), map[string]any{"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": "in-history", "tool_update": "leading-only"}}})}, nil).Offered[0]
	if removed.ToolUpdate != "" || removed.SystemPromptUpdate != "in-history" {
		t.Fatalf("%+v", removed)
	}
	nulls := resolveRows(t, []map[string]any{row(flashRow(), map[string]any{"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": nil, "tool_update": nil}}})}, nil).Offered[0]
	if nulls.SystemPromptUpdate != "in-history" || nulls.ToolUpdate != "addition-only" {
		t.Fatalf("%+v", nulls)
	}
	textOnly := resolveRows(t, []map[string]any{row(flashRow(), map[string]any{"input_modalities": []any{"text"}})}, nil).Offered[0]
	if textOnly.ImageTargetBytes != nil || len(textOnly.InputModalities) != 1 {
		t.Fatalf("%+v", textOnly)
	}
}

func TestListedCatalogGating(t *testing.T) {
	cases := []struct {
		name  string
		row   map[string]any
		gated *CatalogRefusal
	}{
		{"known, undeclared", flashRow(), nil},
		{"known, satisfied prerelease floor", row(flashRow(), requires("0.2.0-alpha.1")), nil},
		{"known, unmet floor", row(flashRow(), requires("0.2.0")), &CatalogRefusal{Kind: "upgrade-required", RequiredVersion: "0.2.0"}},
		{"unknown, undeclared", row(flashRow(), map[string]any{"id": "deepseek-v5"}), &CatalogRefusal{Kind: "unsupported"}},
		{"unknown, satisfied floor", row(row(flashRow(), map[string]any{"id": "deepseek-v5"}), requires("0.1.0")), nil},
		{"unknown, unmet floor", row(row(flashRow(), map[string]any{"id": "deepseek-v5"}), requires("0.3.0-alpha.1")), &CatalogRefusal{Kind: "upgrade-required", RequiredVersion: "0.3.0-alpha.1"}},
		{"unreadable floor", row(flashRow(), requires("soon")), &CatalogRefusal{Kind: "unsupported"}},
		{"malformed requirement", row(flashRow(), map[string]any{"client_requirements": "x"}), &CatalogRefusal{Kind: "unsupported"}},
	}
	for _, c := range cases {
		catalog := resolveRows(t, []map[string]any{c.row}, nil)
		id := c.row["id"].(string)
		if c.gated == nil {
			if !reflect.DeepEqual(ids(catalog.Offered), []string{id}) || len(catalog.Refusals) != 0 {
				t.Fatalf("%s: %+v", c.name, catalog)
			}
		} else if len(catalog.Offered) != 0 || !reflect.DeepEqual(catalog.Refusals[id], *c.gated) {
			t.Fatalf("%s: %+v", c.name, catalog)
		}
	}
	upgrade := RefuseListedModel("deepseek-v5", &CatalogRefusal{Kind: "upgrade-required", RequiredVersion: "9.0.0"})
	wantCode(t, upgrade, "CLIENT_UPGRADE_REQUIRED")
	wantCode(t, RefuseListedModel("deepseek-v5", &CatalogRefusal{Kind: "unsupported"}), "MODEL_UNSUPPORTED")
	if RefuseListedModel("x", nil) != nil {
		t.Fatal("refused without refusal")
	}
}

func TestListedCatalogProblemsBadgesAndOverrides(t *testing.T) {
	catalog := resolveRows(t, []map[string]any{row(flashRow(), requires("soon")), {"id": "deepseek-v4-pro"}, row(flashRow(), map[string]any{"id": "deepseek-v5"})}, nil)
	if !reflect.DeepEqual(catalog.Problems, []string{
		`model "deepseek-flash" declares an unreadable client requirement`,
		`model "deepseek-v4-pro" declares no api_capabilities.anthropic_messages`,
	}) || catalog.Refusals["deepseek-v4-pro"].Kind != "unsupported" {
		t.Fatalf("%+v", catalog.Problems)
	}
	badge := map[string]any{"text": map[string]any{"en": "New", "zh": "新"}, "tone": "info"}
	shows := func(value any) map[string]any {
		return map[string]any{"client_metadata": map[string]any{"deepseek-harness": map[string]any{"badge": value}}}
	}
	catalog = resolveRows(t, []map[string]any{row(flashRow(), shows(badge)), row(proRow(), shows(map[string]any{"text": ""})), row(row(flashRow(), map[string]any{"id": "deepseek-v5"}), shows(badge))}, nil)
	if !reflect.DeepEqual(ids(catalog.Offered), []string{"deepseek-flash", "deepseek-v4-pro"}) || len(catalog.Badges) != 1 || catalog.Badges["deepseek-flash"].Tone != "info" {
		t.Fatalf("%+v", catalog)
	}
	if len(catalog.Problems) != 1 || !regexp.MustCompile(`^model "deepseek-v4-pro" shows no badge: client_metadata\["deepseek-harness"\]\.badge\.text is not a string`).MatchString(catalog.Problems[0]) {
		t.Fatalf("%q", catalog.Problems)
	}
	catalog = resolveRows(t, []map[string]any{proRow()}, map[string]ModelOverride{"deepseek-flash": {ContextWindow: ptr(7.0)}})
	if !reflect.DeepEqual(ids(catalog.Resolution), []string{"deepseek-v4-pro", "deepseek-flash"}) || *catalog.Resolution[1].ContextWindow != 7 || len(catalog.OverrideErrors) != 0 {
		t.Fatalf("%+v", catalog)
	}
	catalog = resolveRows(t, []map[string]any{flashRow(), row(row(proRow(), map[string]any{"id": "deepseek-v5"}), requires("0.1.0"))},
		map[string]ModelOverride{"deepseek-flash": {InputModalities: []string{"text"}}, "deepseek-v5": {ContextWindow: ptr(9.0)}})
	if catalog.Offered[0].ImageTargetBytes != nil || *catalog.Offered[1].ContextWindow != 9 || len(catalog.OverrideErrors) != 0 {
		t.Fatalf("%+v", catalog)
	}
	for _, limits := range []ModelOverride{{ImagePixelBudget: &PixelBudget{Low: true}}, {ImageTargetBytes: ptr(1.0)}} {
		catalog = resolveRows(t, []map[string]any{proRow()}, map[string]ModelOverride{"deepseek-v4-pro": limits, "retired": {ContextWindow: ptr(1.0)}})
		if catalog.Offered[0].ImageTargetBytes != nil || len(catalog.OverrideErrors) != 2 ||
			!regexp.MustCompile(`^modelOverrides\.deepseek-v4-pro does not apply \(.*cannot declare image request limits`).MatchString(catalog.OverrideErrors[0]) ||
			catalog.OverrideErrors[1] != `modelOverrides names "retired", which neither the model listing nor the built-in catalog describes` {
			t.Fatalf("%q", catalog.OverrideErrors)
		}
	}
}

func jsNumber(value float64) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
