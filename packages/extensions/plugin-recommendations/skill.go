// Port of DSH packages/extensions/plugin-recommendations/src/skill.ts.
//
// On-demand catalog of the shipped optional plugins and the official
// connectors, for explicit product-use needs.

package pluginrecommendations

import (
	"fmt"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/interaction/action-cards"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	officialbundles "github.com/zeokeel/zeokeel/packages/util/official-bundles"
	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// DescriptionOpening is the fixed opening of the skill's catalog entry: the
// product questions the shipped optional plugins answer.
const DescriptionOpening = "Check DSH’s plugins when the user asks how to do something in this app, whether it can, or says a capability is missing or should change: input, thinking or title display, session search, terminals, worktrees, desktop control, automation, access, approvals, badges or signatures, plugin sources"

// DescriptionClosing is the fixed closing of the skill's catalog entry.
const DescriptionClosing = ". Not a request to develop DSH, even in its repo: load before reading files. Not for other tasks or quoted wishes."

// SkillName is the recommendation skill's name.
const SkillName = "official-plugins"

// Usable reports whether a card may change a listed bundle: its files are
// readable, its selection is writable, and it reports no error.
func Usable(bundle pluginmanager.BundleInfo) bool {
	return bundle.Availability != "missing" && bundle.ReadOnlyReason == nil && bundle.Error == nil
}

// Eligible reports whether a card may offer and enable a shipped optional
// plugin.
func Eligible(bundle pluginmanager.BundleInfo) bool {
	return bundle.Official && bundle.Optional && Usable(bundle)
}

// Target is what a card's plugin is in the profile now.
type Target struct {
	// Kind is `enable` or `install`.
	Kind string
	// Bundle is the profile bundle a card can enable.
	Bundle *pluginmanager.BundleInfo
	// Connector is the official connector's catalog entry.
	Connector *officialbundles.OfficialBundleCatalogEntry
}

// Target kinds.
const (
	TargetEnable  = "enable"
	TargetInstall = "install"
)

// connectorOf finds one package in the official connector catalog.
func connectorOf(name string) *officialbundles.OfficialBundleCatalogEntry {
	for index := range officialbundles.OfficialConnectorCatalog {
		if officialbundles.OfficialConnectorCatalog[index].PackageName == name {
			return &officialbundles.OfficialConnectorCatalog[index]
		}
	}
	return nil
}

// TargetOf classifies a card's plugin against one plugin manager listing.
func TargetOf(bundles []pluginmanager.BundleInfo, name string) *Target {
	var bundle *pluginmanager.BundleInfo
	for index := range bundles {
		if bundles[index].Name == name {
			bundle = &bundles[index]
		}
	}
	connector := connectorOf(name)
	if connector == nil {
		if bundle == nil || !Eligible(*bundle) {
			return nil
		}
		return &Target{Kind: TargetEnable, Bundle: bundle}
	}
	if bundle == nil || !bundle.Installed {
		return &Target{Kind: TargetInstall, Connector: connector}
	}
	if !Usable(*bundle) {
		return nil
	}
	return &Target{Kind: TargetEnable, Bundle: bundle, Connector: connector}
}

// offerable reports whether a card could offer a connector now.
func offerable(target *Target) bool {
	if target == nil {
		return false
	}
	if target.Kind == TargetInstall {
		return true
	}
	return target.Bundle != nil && !target.Bundle.Enabled
}

// skillDescription is the skill's catalog entry for one plugin manager
// listing: it names, by English title in the connector catalog's order, only
// the apps whose connector a card could offer now.
func skillDescription(bundles []pluginmanager.BundleInfo) string {
	apps := []string{}
	for index := range officialbundles.OfficialConnectorCatalog {
		connector := officialbundles.OfficialConnectorCatalog[index]
		if !offerable(TargetOf(bundles, connector.PackageName)) {
			continue
		}
		apps = append(apps, englishOf(connector.Meta.Title))
	}
	needs := ""
	if len(apps) > 0 {
		last := apps[len(apps)-1]
		apps = apps[:len(apps)-1]
		if len(apps) == 0 {
			needs = "; or a task needs " + last
		} else {
			needs = "; or a task needs " + strings.Join(apps, ", ") + " or " + last
		}
	}
	return DescriptionOpening + needs + DescriptionClosing
}

// catalogEntry is DSH's `bundleCatalogEntry`: the English display fields shared
// by model-facing bundle catalogs.
func catalogEntry(bundle pluginmanager.BundleInfo) map[string]any {
	title := bundle.Name
	if bundle.Meta != nil {
		title = englishOf(bundle.Meta.TitleText())
	} else if bundle.Description != "" {
		title = bundle.Name
	}
	description := bundle.Description
	if bundle.Meta != nil {
		description = englishOf(bundle.Meta.DescriptionText())
	}
	return map[string]any{"name": bundle.Name, "title": title, "description": description, "enabled": bundle.Enabled}
}

// RegisterOfficialPluginsSkill registers the official-plugins skill behind the
// card switch, without adding a model tool or a system-prompt section.
func RegisterOfficialPluginsSkill(ctx cordis.Context) error {
	cards, ok := ctx.Get(actioncards.Key)
	if !ok || cards == nil {
		return fmt.Errorf("plugin-recommendations: ctx.actionCards is not available")
	}
	skills, ok := ctx.Get(skill.Key)
	if !ok || skills == nil {
		return fmt.Errorf("plugin-recommendations: ctx.skills is not available")
	}
	candidate := skill.SkillCandidate{
		SkillSummary: skill.SkillSummary{
			Name: SkillName,
			// Every lookup lists the entry its own listing composes; this one is
			// that of a profile without any connector.
			Description: skillDescription(nil),
			Invocation:  skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: false},
			Provider:    "dsh-official-plugins",
			Source:      "bundled",
		},
		Rank: skill.BUNDLED_SKILL_RANK,
	}
	provider := cards.SkillProvider(candidate, func(listed skill.SkillCandidate, options skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
		if cause := contextCause(options.Signal); cause != nil {
			return nil, cause
		}
		policy, err := PolicyContent()
		if err != nil {
			return nil, err
		}
		manager, err := managerOf(ctx)
		if err != nil {
			return nil, err
		}
		bundles, err := manager.ListBundles()
		if err != nil {
			return nil, err
		}
		// The connectors follow the eligible plugins in English; one a card
		// cannot enable is left out, as an ineligible plugin is.
		catalog := []any{}
		for _, bundle := range bundles {
			if Eligible(bundle) {
				catalog = append(catalog, catalogEntry(bundle))
			}
		}
		for index := range officialbundles.OfficialConnectorCatalog {
			connector := officialbundles.OfficialConnectorCatalog[index]
			target := TargetOf(bundles, connector.PackageName)
			if target == nil {
				continue
			}
			installed := target.Kind == TargetEnable
			enabled := installed && target.Bundle != nil && target.Bundle.Enabled
			catalog = append(catalog, map[string]any{
				"name": connector.PackageName, "title": englishOf(connector.Meta.Title),
				"description": englishOf(connector.Meta.Description), "enabled": enabled, "installed": installed,
			})
		}
		if cause := contextCause(options.Signal); cause != nil {
			return nil, cause
		}
		content, err := marshalCatalog(catalog)
		if err != nil {
			return nil, err
		}
		entry := candidate
		entry.Name = listed.Name
		entry.Description = listed.Description
		entry.Provider = listed.Provider
		entry.Source = listed.Source
		entry.Invocation = listed.Invocation
		entry.Metadata = listed.Metadata
		definition := skill.SkillDefinition{SkillSummary: entry.SkillSummary,
			Content: policy + "\n## Official plugins\n\n" + content}
		return &definition, nil
	})
	if _, err := skills.RegisterProvider(ctx, func(control skill.SkillProviderControl) (skill.SkillProvider, error) {
		inner, err := provider(control)
		if err != nil {
			return nil, err
		}
		return &composedProvider{ctx: ctx, inner: inner, candidate: candidate}, nil
	}); err != nil {
		return err
	}
	// The manager announces every operation that can change which connectors a
	// card could offer.
	_, err := ctx.On("plugin-manager/changed", func([]cordis.Value) cordis.EventResult {
		cards.InvalidateSkills()
		return cordis.Continue()
	})
	return err
}

// englishOf reads the English form of one localized text, falling back to the
// literal text (DSH reads `.en`, which every translated form carries).
func englishOf(text pm.LocalizedText) string {
	if english, ok := text.Get("en"); ok {
		return english
	}
	if text.IsPlain() {
		return text.Text
	}
	if values := text.Values(); len(values) > 0 {
		return values[0]
	}
	return ""
}

// composedProvider composes the catalog entry once per Plugin Manager change.
type composedProvider struct {
	ctx       cordis.Context
	inner     skill.SkillProvider
	candidate skill.SkillCandidate
}

// Name implements skill.SkillProvider.
func (p *composedProvider) Name() string { return p.candidate.Provider }

// List lists one composed entry, or nothing while recommendations are off.
func (p *composedProvider) List(options skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	listed, err := p.inner.List(options)
	if err != nil {
		return skill.SkillProviderObservation{}, err
	}
	if len(listed.Candidates) == 0 {
		return listed, nil
	}
	if cause := contextCause(options.Signal); cause != nil {
		return skill.SkillProviderObservation{}, cause
	}
	manager, err := managerOf(p.ctx)
	if err != nil {
		return skill.SkillProviderObservation{}, err
	}
	bundles, err := manager.ListBundles()
	if err != nil {
		// A rejected listing propagates: the registry leaves this skill out of an
		// incomplete catalog and retries on the next lookup.
		return skill.SkillProviderObservation{}, err
	}
	entry := p.candidate
	entry.Description = skillDescription(bundles)
	return skill.CompleteObservation(entry), nil
}

// Get loads the composed skill body.
func (p *composedProvider) Get(candidate skill.SkillCandidate, options skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	return p.inner.Get(candidate, options)
}
