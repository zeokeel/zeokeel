// Port of DSH packages/extensions/creation-recommendations/src/skill.ts.
//
// On-demand page planning with an English plugin catalog for duplicate checks.

package creationrecommendations

import (
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/interaction/action-cards"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// SkillName is the page-planning skill's name.
const SkillName = "personalized-pages"

// SkillDescription is DSH's fixed skill description.
const SkillDescription = "Plan an optional page or small tool when the user asks for a page, tab, panel, tool or interface in this app (even for one-off use), wants something to keep, revisit or update later, will keep changing data in your answer, or wants a live view of this app’s own data (Sessions, tasks, logs, workspace). Load this before reading any files or source; it says how to submit the proposal. Not for requested files or code, ordinary answers, existing-feature questions, quoted wishes or declined offers."

// RegisterCreationSkill registers the page planning skill behind the card
// switch, without a system-prompt section.
func RegisterCreationSkill(ctx cordis.Context) error {
	cards, ok := ctx.Get(actioncards.Key)
	if !ok || cards == nil {
		return fmt.Errorf("creation-recommendations: ctx.actionCards is not available")
	}
	skills, ok := ctx.Get(skill.Key)
	if !ok || skills == nil {
		return fmt.Errorf("creation-recommendations: ctx.skills is not available")
	}
	candidate := skill.SkillCandidate{
		SkillSummary: skill.SkillSummary{
			Name:        SkillName,
			Description: SkillDescription,
			Provider:    "dsh-personalized-pages",
			Source:      "bundled",
			Invocation:  skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: false},
		},
		Rank: skill.BUNDLED_SKILL_RANK,
	}
	provider := cards.SkillProvider(candidate, func(listed skill.SkillCandidate, options skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
		if cause := contextCause(options.Signal); cause != nil {
			return nil, cause
		}
		manager, err := managerOf(ctx)
		if err != nil {
			return nil, err
		}
		bundles, err := manager.ListBundles()
		if err != nil {
			return nil, err
		}
		if cause := contextCause(options.Signal); cause != nil {
			return nil, cause
		}
		official := []any{}
		for _, bundle := range bundles {
			if bundle.Official {
				official = append(official, catalogEntry(bundle))
			}
		}
		catalog, err := marshalCatalog(official)
		if err != nil {
			return nil, err
		}
		definition := skill.SkillDefinition{SkillSummary: listed.SkillSummary,
			Content: PolicyContent() + "\n## Existing capabilities to check against this page plan\n\n" + catalog}
		return &definition, nil
	})
	_, err := skills.RegisterProvider(ctx, provider)
	return err
}

// catalogEntry is DSH's `bundleCatalogEntry`: the English display fields shared
// by model-facing bundle catalogs.
func catalogEntry(bundle pluginmanager.BundleInfo) map[string]any {
	title := bundle.Name
	description := bundle.Description
	if bundle.Meta != nil {
		title = englishOf(bundle.Meta.TitleText())
		description = englishOf(bundle.Meta.DescriptionText())
	}
	return map[string]any{"name": bundle.Name, "title": title, "description": description, "enabled": bundle.Enabled}
}

// englishOf reads the English form of one localized text.
func englishOf(text pm.LocalizedText) string {
	if english, ok := text.Get("en"); ok {
		return english
	}
	if values := text.Values(); len(values) > 0 {
		return values[0]
	}
	return ""
}
