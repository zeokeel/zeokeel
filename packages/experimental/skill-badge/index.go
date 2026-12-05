// Port of DSH packages/experimental/skill-badge/src/index.ts.
//
// Bundled `dsh-badge` skill provider.

package skillbadge

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/skill/skill"
)

// Name is the Cordis plugin name.
const Name = "skill-badge"

const providerName = "dsh-badge"

// Description is the skill description (verbatim from DSH).
const Description = "Add the official “powered by dsh” badge to documents, pull requests, merge requests, and other content produced with DeepSeek Harness. Use whenever creating a pull request or merge request. Also use when the user asks for a dsh badge, powered-by-dsh attribution, or a reusable dsh badge asset or snippet."

// assets is the packaged asset tree (DSH `assets/`).
//
//go:embed assets
var assets embed.FS

type provider struct {
	assetRoot string
}

func (p *provider) Name() string { return providerName }

func (p *provider) candidate() skill.SkillCandidate {
	return skill.SkillCandidate{
		SkillSummary: skill.SkillSummary{
			Name: "dsh-badge", Description: Description,
			Invocation: skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
			Provider:   providerName, Source: "bundled",
			ResourceBase: &skill.SkillResourceBase{Kind: "directory", Path: p.assetRoot + string(filepath.Separator)},
		},
		Rank: skill.BUNDLED_SKILL_RANK, Locator: filepath.Join(p.assetRoot, "dsh-badge.md"),
	}
}

// List implements skill.SkillProvider: always the one bundled candidate.
func (p *provider) List(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	return skill.SkillProviderObservation{Candidates: []skill.SkillCandidate{p.candidate()}, Complete: true}, nil
}

// Get implements skill.SkillProvider: reads the skill body from the asset
// directory (DSH `readFile(SKILL_BODY_URL, 'utf8')`, which rejects on failure).
func (p *provider) Get(skill.SkillCandidate, skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	content, err := os.ReadFile(filepath.Join(p.assetRoot, "dsh-badge.md"))
	if err != nil {
		return nil, err
	}
	return &skill.SkillDefinition{SkillSummary: p.candidate().SkillSummary, Content: string(content)}, nil
}

// materializeAssets writes the packaged assets to a private directory (DSH:
// the package's own `assets/` directory on disk).
func materializeAssets() (string, error) {
	root, err := os.MkdirTemp("", "dsh-skill-badge-")
	if err != nil {
		return "", err
	}
	err = fs.WalkDir(assets, "assets", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(path, "assets"), "/")))
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := assets.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		_ = os.RemoveAll(root)
		return "", err
	}
	return root, nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-skill-badge` (inject `skills`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return []string{skill.ServiceName} }

// Activate registers the bundled `dsh-badge` provider on `ctx.skills`.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, err := cordis.Require(ctx, skill.Key)
	if err != nil {
		return err
	}
	root, err := materializeAssets()
	if err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("skill-badge: packaged assets", func() cordis.Effect {
		return cordis.Effect{func() { _ = os.RemoveAll(root) }}
	}); err != nil {
		_ = os.RemoveAll(root)
		return err
	}
	_, err = registry.RegisterProvider(ctx, func(skill.SkillProviderControl) (skill.SkillProvider, error) {
		return &provider{assetRoot: root}, nil
	})
	return err
}
