// Port of DSH packages/llm/llm-deepseek/src/listed-catalog.ts.
//
// A listed catalog: version gating, this build's model knowledge, and
// deployment overrides.

package llmdeepseek

import (
	"fmt"
	"slices"
	"sort"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// ModelOverride holds field overrides for one model; unset fields and empty
// lists inherit the underlying entry (ID is ignored).
type ModelOverride = DeepSeekCatalogModel

// CatalogRefusal is why this build refuses one listed model before network
// I/O: Kind "upgrade-required" (with RequiredVersion) or "unsupported".
type CatalogRefusal struct {
	Kind            string
	RequiredVersion string
}

// ListedCatalogInput are the inputs of one catalog resolution.
type ListedCatalogInput struct {
	// Listing holds the entries of the last successful listing, nil before one succeeds.
	Listing []ListingEntry
	// Supported are the validated models this build supports.
	Supported []DeepSeekCatalogModel
	// Overrides by model id, holding only the fields each one declares.
	Overrides map[string]ModelOverride
	// RouteMaxTokens is the route output cap that a listed output capability bounds.
	RouteMaxTokens float64
	// ClientVersion is this build's semantic version.
	ClientVersion string
}

// ListedCatalog is one resolved listed catalog.
type ListedCatalog struct {
	// Offered are the selectable models in listing order, or this build's models when no listing succeeded.
	Offered []DeepSeekCatalogModel
	// Resolution are the entries request resolution consults.
	Resolution []DeepSeekCatalogModel
	// Refusals are the listed models refused before network I/O, by id.
	Refusals map[string]CatalogRefusal
	// Badges are the listed badges of offered models, by id.
	Badges map[string]llm.LlmModelBadge
	// Problems are hidden entries and dropped badges.
	Problems []string
	// OverrideErrors are configuration diagnostics for `modelOverrides`.
	OverrideErrors []string
}

// layered replaces fields of an entry; a text-only result drops the image
// limits it inherited.
func layered(model DeepSeekCatalogModel, layer ModelOverride) DeepSeekCatalogModel {
	merged := model.Clone()
	if layer.Name != nil {
		merged.Name = ptr(*layer.Name)
	}
	if layer.Description != nil {
		merged.Description = ptr(*layer.Description)
	}
	if layer.ContextWindow != nil {
		merged.ContextWindow = ptr(*layer.ContextWindow)
	}
	if layer.MaxTokens != nil {
		merged.MaxTokens = ptr(*layer.MaxTokens)
	}
	if len(layer.InputModalities) > 0 {
		merged.InputModalities = append([]llm.ModelModality{}, layer.InputModalities...)
	}
	if layer.ImagePixelBudget != nil {
		merged.ImagePixelBudget = ptr(*layer.ImagePixelBudget)
	}
	if layer.ImageTargetBytes != nil {
		merged.ImageTargetBytes = ptr(*layer.ImageTargetBytes)
	}
	if layer.SystemPromptUpdate != "" {
		merged.SystemPromptUpdate = layer.SystemPromptUpdate
	}
	if layer.ToolUpdate != "" {
		merged.ToolUpdate = layer.ToolUpdate
	}
	if !slices.Contains(merged.InputModalities, llm.ModalityImage) {
		if layer.ImagePixelBudget == nil {
			merged.ImagePixelBudget = nil
		}
		if layer.ImageTargetBytes == nil {
			merged.ImageTargetBytes = nil
		}
	}
	return merged
}

// listed layers one usable listing entry over this build's entry for the
// same id; a declared `leading-only` mode removes the inherited one.
func listed(base DeepSeekCatalogModel, entry ListingEntry, facts ListedFacts, routeMaxTokens float64) DeepSeekCatalogModel {
	inherited := base.Clone()
	if facts.SystemPromptUpdate == "leading-only" {
		inherited.SystemPromptUpdate = ""
	}
	if facts.ToolUpdate == "leading-only" {
		inherited.ToolUpdate = ""
	}
	layer := ModelOverride{InputModalities: append([]llm.ModelModality{}, facts.InputModalities...)}
	if entry.Name != nil {
		layer.Name = ptr(*entry.Name)
	}
	if facts.ContextWindow != nil {
		layer.ContextWindow = ptr(*facts.ContextWindow)
	}
	if facts.MaxOutputTokens != nil {
		layer.MaxTokens = ptr(min(routeMaxTokens, *facts.MaxOutputTokens))
	}
	if facts.SystemPromptUpdate == llm.SystemPromptUpdateInHistory {
		layer.SystemPromptUpdate = llm.SystemPromptUpdateInHistory
	}
	if facts.ToolUpdate != "" && facts.ToolUpdate != "leading-only" {
		layer.ToolUpdate = facts.ToolUpdate
	}
	return layered(inherited, layer)
}

func gateOf(entry ListingEntry, known bool, clientVersion string, problems *[]string) *CatalogRefusal {
	requirement := entry.Requirement
	switch requirement.Kind {
	case "none":
		if known {
			return nil
		}
		return &CatalogRefusal{Kind: "unsupported"}
	case "min-version":
		if semverValid(requirement.Version) {
			if semverGte(clientVersion, requirement.Version) {
				return nil
			}
			return &CatalogRefusal{Kind: "upgrade-required", RequiredVersion: requirement.Version}
		}
	}
	*problems = append(*problems, fmt.Sprintf("model %q declares an unreadable client requirement", entry.ID))
	return &CatalogRefusal{Kind: "unsupported"}
}

// ResolveListedCatalog resolves a route's catalog from its listing. A
// declared minimum client version decides a listed model's availability;
// without one, only models this build supports are offered and the other
// listed models stay hidden.
func ResolveListedCatalog(input ListedCatalogInput) (ListedCatalog, error) {
	supported := map[string]DeepSeekCatalogModel{}
	for _, model := range input.Supported {
		supported[model.ID] = model
	}
	catalog := ListedCatalog{Refusals: map[string]CatalogRefusal{}, Badges: map[string]llm.LlmModelBadge{}, Problems: []string{}, OverrideErrors: []string{}}
	withOverride := func(model DeepSeekCatalogModel) DeepSeekCatalogModel {
		override, ok := input.Overrides[model.ID]
		if !ok {
			return model
		}
		candidate := layered(model, override)
		if _, err := ResolveAdapterOptions(Options{"models": []DeepSeekCatalogModel{candidate}}, nil); err != nil {
			catalog.OverrideErrors = append(catalog.OverrideErrors, fmt.Sprintf("modelOverrides.%s does not apply (Error: %s)", model.ID, err.Error()))
			return model
		}
		return candidate
	}
	resolve := func(models []DeepSeekCatalogModel) ([]DeepSeekCatalogModel, error) {
		resolved, err := ResolveAdapterOptions(Options{"models": models}, nil)
		if err != nil {
			return nil, err
		}
		return resolved.Models, nil
	}
	if input.Listing == nil {
		models := make([]DeepSeekCatalogModel, 0, len(input.Supported))
		for _, model := range input.Supported {
			models = append(models, withOverride(model))
		}
		resolution, err := resolve(models)
		if err != nil {
			return ListedCatalog{}, err
		}
		catalog.Offered, catalog.Resolution = resolution, resolution
		return catalog, nil
	}
	offered := []DeepSeekCatalogModel{}
	for _, entry := range input.Listing {
		_, known := supported[entry.ID]
		if refusal := gateOf(entry, known, input.ClientVersion, &catalog.Problems); refusal != nil {
			catalog.Refusals[entry.ID] = *refusal
			continue
		}
		if !entry.Capabilities.Usable {
			catalog.Problems = append(catalog.Problems, fmt.Sprintf("model %q %s", entry.ID, entry.Capabilities.Reason))
			catalog.Refusals[entry.ID] = CatalogRefusal{Kind: "unsupported"}
			continue
		}
		base, ok := supported[entry.ID]
		if !ok {
			base = DeepSeekCatalogModel{ID: entry.ID}
		}
		offered = append(offered, withOverride(listed(base, entry, entry.Capabilities.Facts, input.RouteMaxTokens)))
		if entry.Badge != nil {
			switch entry.Badge.Kind {
			case "badge":
				catalog.Badges[entry.ID] = entry.Badge.Badge
			case "invalid":
				catalog.Problems = append(catalog.Problems, fmt.Sprintf("model %q shows no badge: %s", entry.ID, entry.Badge.Reason))
			}
		}
	}
	offeredIDs := map[string]bool{}
	for _, model := range offered {
		offeredIDs[model.ID] = true
	}
	listedIDs := map[string]bool{}
	for _, entry := range input.Listing {
		listedIDs[entry.ID] = true
	}
	ids := make([]string, 0, len(input.Overrides))
	for id := range input.Overrides {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, known := supported[id]; !listedIDs[id] && !known {
			catalog.OverrideErrors = append(catalog.OverrideErrors,
				fmt.Sprintf("modelOverrides names %q, which neither the model listing nor the built-in catalog describes", id))
		}
	}
	models := append([]DeepSeekCatalogModel{}, offered...)
	for _, model := range input.Supported {
		if !offeredIDs[model.ID] {
			models = append(models, withOverride(model))
		}
	}
	resolution, err := resolve(models)
	if err != nil {
		return ListedCatalog{}, err
	}
	catalog.Offered, catalog.Resolution = resolution[:len(offered)], resolution
	return catalog, nil
}

// RefuseListedModel refuses a listed model this build cannot serve, before
// any network I/O: CLIENT_UPGRADE_REQUIRED naming the required and current
// versions, or MODEL_UNSUPPORTED. A nil refusal admits the model.
func RefuseListedModel(model string, refusal *CatalogRefusal) error {
	if refusal == nil {
		return nil
	}
	switch refusal.Kind {
	case "upgrade-required":
		return llm.NewLlmError(fmt.Sprintf("DeepSeek model %q requires DeepSeek Harness %s or later; current version is %s", model, refusal.RequiredVersion, llm.AppIdentityDefault.Version),
			"CLIENT_UPGRADE_REQUIRED", nil)
	}
	return llm.NewLlmError(fmt.Sprintf("DeepSeek model %q is not supported by DeepSeek Harness; current version is %s", model, llm.AppIdentityDefault.Version), "MODEL_UNSUPPORTED", nil)
}
