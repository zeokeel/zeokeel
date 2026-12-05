// Tests for BuildModelCatalog, ported from
// packages/api/session-controller/tests/session-models.host.spec.ts
// ("groups successful providers and leaves an unlisted current selection out
// of the catalog", "preserves optional catalog metadata and string provider
// failures").

package sessioncontroller

import (
	"context"
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// catalogAdapter is the fixture adapter: a provider name, a model list that
// may fail, optional reasoning metadata, and an exact-resolution failure.
type catalogAdapter struct {
	name       string
	models     []llm.LlmModelInfo
	listErr    error
	reasoning  *llm.LlmModelReasoningInfo
	resolveErr error
	// modalities is the exact route's input modality set (nil = unreported).
	modalities []llm.ModelModality
}

// ProviderInfo implements llm.ProviderInfoAdapter.
func (a *catalogAdapter) ProviderInfo(provider string) llm.LlmProviderInfo {
	return llm.LlmProviderInfo{ID: provider, Name: a.name}
}

// ListModels implements llm.ModelCatalogAdapter.
func (a *catalogAdapter) ListModels(string) ([]llm.LlmModelInfo, error) {
	if a.listErr != nil {
		return nil, a.listErr
	}
	return a.models, nil
}

// ResolveModel implements llm.ModelResolverAdapter.
func (a *catalogAdapter) ResolveModel(_ context.Context, provider, model string) (llm.LlmResolvedModelInfo, error) {
	if a.resolveErr != nil {
		return llm.LlmResolvedModelInfo{}, a.resolveErr
	}
	info := llm.LlmResolvedModelInfo{LlmModelInfo: llm.LlmModelInfo{Provider: provider, ID: model, Name: model}}
	if a.reasoning != nil {
		info.Reasoning = a.reasoning
	}
	if a.modalities != nil {
		info.InputModalities = a.modalities
	}
	return info, nil
}

// Stream implements llm.LlmAdapter; catalog tests never stream.
func (a *catalogAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(func(llm.StreamChunk, error) bool) {}
}

// testReasoning is DSH's `REASONING` fixture.
var testReasoning = &llm.LlmModelReasoningInfo{
	Efforts: []llm.LlmReasoningEffortInfo{
		{ID: "off", Name: "Off"},
		{ID: "high", Name: "High"},
		{ID: "max", Name: "Max"},
	},
	DefaultEffort: "high",
}

// registerFixtureProviders mounts the DSH session-models harness fixtures.
func (h *testHost) registerFixtureProviders(t *testing.T) {
	t.Helper()
	register := func(providers []string, adapter llm.LlmAdapter) {
		t.Helper()
		if _, err := h.llm.RegisterAdapter(h.root, providers, adapter); err != nil {
			t.Fatal(err)
		}
	}
	register([]string{"deepseek-official"}, &catalogAdapter{
		name: "DeepSeek",
		models: []llm.LlmModelInfo{
			{Provider: "deepseek-official", ID: "deepseek-chat", Name: "DeepSeek Chat"},
			{Provider: "deepseek-official", ID: "deepseek-reasoner", Name: "DeepSeek Reasoner", Description: "Reasoning model"},
		},
		reasoning: testReasoning,
	})
	register([]string{"broken"}, &catalogAdapter{name: "Broken Provider", listErr: errors.New("catalog offline")})
	register([]string{"metadata-broken"}, &catalogAdapter{
		name:       "Metadata Broken",
		models:     []llm.LlmModelInfo{{Provider: "metadata-broken", ID: "listed", Name: "Listed"}},
		resolveErr: errors.New("reasoning metadata offline"),
	})
	register([]string{"empty"}, &catalogAdapter{name: "Empty Provider"})
	register([]string{"duplicate"}, &catalogAdapter{
		name: "Duplicate Provider",
		models: []llm.LlmModelInfo{
			{Provider: "duplicate", ID: "same", Name: "Same"},
			{Provider: "duplicate", ID: "same", Name: "Same Again"},
		},
	})
}

// TestModelCatalogGroupsProviders ports "groups successful providers and
// leaves an unlisted current selection out of the catalog": successful
// non-empty groups, isolated provider failures in registration order, and the
// deployment default untouched.
func TestModelCatalogGroupsProviders(t *testing.T) {
	h := newTestHost(t, Options{})
	h.registerFixtureProviders(t)
	catalog, err := h.controller.ModelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Default != defaultSelection {
		t.Fatalf("default = %+v, want %+v", catalog.Default, defaultSelection)
	}
	if len(catalog.RoutableProviders) != 1 || catalog.RoutableProviders[0] != "deepseek-official" {
		t.Fatalf("routableProviders = %v, want [deepseek-official]", catalog.RoutableProviders)
	}
	if len(catalog.Groups) != 1 {
		t.Fatalf("groups = %+v, want one group", catalog.Groups)
	}
	group := catalog.Groups[0]
	if group.ID != "deepseek-official" || group.Name != "DeepSeek" || len(group.Models) != 2 {
		t.Fatalf("group = %+v", group)
	}
	chat := group.Models[0]
	if chat.ID != "deepseek-chat" || chat.Name != "DeepSeek Chat" || chat.Description != "" || chat.Reasoning == nil {
		t.Fatalf("chat model = %+v", chat)
	}
	if len(chat.Reasoning.Efforts) != 3 || chat.Reasoning.Efforts[0].ID != "off" ||
		chat.Reasoning.Efforts[2].ID != "max" || chat.Reasoning.DefaultEffort != "high" {
		t.Fatalf("chat reasoning = %+v", chat.Reasoning)
	}
	reasoner := group.Models[1]
	if reasoner.ID != "deepseek-reasoner" || reasoner.Description != "Reasoning model" {
		t.Fatalf("reasoner model = %+v", reasoner)
	}
	wantFailures := []ModelCatalogFailure{
		{ID: "broken", Name: "Broken Provider", Message: "catalog offline"},
		{ID: "metadata-broken", Name: "Metadata Broken", Message: "reasoning metadata offline"},
		{ID: "duplicate", Name: "Duplicate Provider",
			Message: `adapter returned invalid or duplicate model metadata for provider "duplicate"`},
	}
	if len(catalog.Failures) != len(wantFailures) {
		t.Fatalf("failures = %+v, want %+v", catalog.Failures, wantFailures)
	}
	for i, want := range wantFailures {
		if catalog.Failures[i] != want {
			t.Fatalf("failure %d = %+v, want %+v", i, catalog.Failures[i], want)
		}
	}
}

// TestModelCatalogOptionalMetadata ports "preserves optional catalog metadata
// and string provider failures".
func TestModelCatalogOptionalMetadata(t *testing.T) {
	h := newTestHost(t, Options{})
	badge := &llm.LlmModelBadge{Text: packagemanifest.Translations("en", "New", "zh", "新"), Tone: "info"}
	if _, err := h.llm.RegisterAdapter(h.root, []string{"plain"}, &catalogAdapter{
		name: "Plain",
		models: []llm.LlmModelInfo{
			{Provider: "plain", ID: "plain-model", Name: "Plain Model"},
			{Provider: "plain", ID: "badged-model", Name: "Badged Model", Badge: badge},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.llm.RegisterAdapter(h.root, []string{"described-reasoning"}, &catalogAdapter{
		name:   "Described Reasoning",
		models: []llm.LlmModelInfo{{Provider: "described-reasoning", ID: "reasoning-model", Name: "Reasoning Model"}},
		reasoning: &llm.LlmModelReasoningInfo{Efforts: []llm.LlmReasoningEffortInfo{
			{ID: "high", Name: "High", Description: "More thinking"},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.llm.RegisterAdapter(h.root, []string{"string-failure"}, &catalogAdapter{
		name:    "String Failure",
		listErr: errors.New("string catalog failure"),
	}); err != nil {
		t.Fatal(err)
	}

	catalog, err := BuildModelCatalog(h.root, defaultSelection)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ModelProviderGroup{}
	for _, group := range catalog.Groups {
		byID[group.ID] = group
	}
	plain, ok := byID["plain"]
	if !ok || len(plain.Models) != 2 {
		t.Fatalf("plain group = %+v", plain)
	}
	if plain.Models[0].Badge != nil {
		t.Fatalf("plain-model carries a badge")
	}
	if plain.Models[1].Badge == nil || plain.Models[1].Badge.Tone != "info" {
		t.Fatalf("badged-model badge = %+v", plain.Models[1].Badge)
	}
	described, ok := byID["described-reasoning"]
	if !ok || len(described.Models) != 1 {
		t.Fatalf("described-reasoning group = %+v", described)
	}
	reasoning := described.Models[0].Reasoning
	if reasoning == nil || len(reasoning.Efforts) != 1 || reasoning.Efforts[0].Description != "More thinking" {
		t.Fatalf("described reasoning = %+v", reasoning)
	}
	// An adapter that declares no default effort leaves the field absent.
	if reasoning.DefaultEffort != "" {
		t.Fatalf("defaultEffort = %q, want absent", reasoning.DefaultEffort)
	}
	found := false
	for _, failure := range catalog.Failures {
		if failure.ID == "string-failure" && failure.Name == "String Failure" && failure.Message == "string catalog failure" {
			found = true
		}
	}
	if !found {
		t.Fatalf("failures = %+v, want the string-failure entry", catalog.Failures)
	}
}

// TestModelCatalogRefusesInitializationWithoutInspection covers
// session-models.host.spec.ts "refuses account initialization without
// <settings|credentials> inspection": either missing service is the same
// refusal, and no provider is consulted.
func TestModelCatalogRefusesInitializationWithoutInspection(t *testing.T) {
	h := newTestHost(t, Options{})
	_, err := hasProviderAPIKey(h.root)
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "session/provider-credentials-unavailable" {
		t.Fatalf("error = %v, want session/provider-credentials-unavailable", err)
	}
}
