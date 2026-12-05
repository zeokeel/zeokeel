// Port of DSH packages/connector/feishu/src/skills.ts.
//
// The packaged `feishu` entry skill: the DSH guidance, the index of the
// guides embedded in lark-cli, and how to open them.

package feishu

import (
	"embed"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/packages/skill/skill"
)

// packagedSkills is the package's `skills/` directory (DSH ENTRY
// `skills/feishu/SKILL.md`; written to disk at load).
//
//go:embed skills
var packagedSkills embed.FS

var frontmatter = regexp.MustCompile(`^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)`)

// resources describes the guides, which are not files: the loaded entry
// tells the model to open them through lark-cli.
const resources = "Embedded lark-cli guides; open them with the skills read command given in the loaded skill."

// FeishuSkillProvider lists the packaged entry while lark-cli is installed,
// without running it; the entry is read once, when the plugin loads. The
// catalog caches a listing, so one made while lark-cli was missing lacks the
// entry until Relist invalidates it.
type FeishuSkillProvider struct {
	candidate  skill.SkillCandidate
	content    string
	installed  func() bool
	invalidate func()

	mu sync.Mutex
	// unlisted is whether the catalog may hold a listing made while lark-cli was missing.
	unlisted bool
}

// NewFeishuSkillProvider reads entry, the absolute path of the packaged
// `SKILL.md` whose frontmatter gives the skill's name and description;
// installed tells whether lark-cli, which serves the guides the entry
// indexes, is in place, and invalidate makes the catalog list this provider
// again. It fails when the entry has no YAML frontmatter, or its frontmatter
// has no skill name or no description.
func NewFeishuSkillProvider(entry string, installed func() bool, invalidate func()) (*FeishuSkillProvider, error) {
	raw, err := os.ReadFile(entry)
	if err != nil {
		return nil, err
	}
	text := string(raw)
	match := frontmatter.FindStringSubmatchIndex(text)
	if match == nil {
		return nil, fmt.Errorf("feishu: %s has no YAML frontmatter", entry)
	}
	var parsed struct {
		Name        any `yaml:"name"`
		Description any `yaml:"description"`
	}
	yamlErr := yaml.Unmarshal([]byte(text[match[2]:match[3]]), &parsed)
	name, _ := parsed.Name.(string)
	description, _ := parsed.Description.(string)
	if yamlErr != nil || !skill.IsSkillName(name) || description == "" {
		return nil, fmt.Errorf("feishu: %s needs a skill name and a description in its frontmatter", entry)
	}
	return &FeishuSkillProvider{
		content: strings.TrimSpace(text[match[1]:]),
		candidate: skill.SkillCandidate{
			SkillSummary: skill.SkillSummary{
				Name: name, Description: description,
				Invocation:   skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
				Provider:     "feishu",
				Source:       "bundled",
				ResourceBase: &skill.SkillResourceBase{Kind: "opaque", Description: resources},
			},
			Rank:    skill.BUNDLED_SKILL_RANK,
			Locator: entry,
		},
		installed:  installed,
		invalidate: invalidate,
	}, nil
}

// Name implements skill.SkillProvider.
func (p *FeishuSkillProvider) Name() string { return "feishu" }

// List implements skill.SkillProvider.
func (p *FeishuSkillProvider) List(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	if p.installed() {
		return skill.CompleteObservation(p.candidate), nil
	}
	p.mu.Lock()
	p.unlisted = true
	p.mu.Unlock()
	return skill.CompleteObservation(), nil
}

// Relist invalidates the catalog once when lark-cli is in place and a
// listing was made without it. lark-cli can appear without a download that
// this plugin finished; the plugin calls this after each download attempt and
// before each account operation.
func (p *FeishuSkillProvider) Relist() {
	p.mu.Lock()
	if !p.unlisted || !p.installed() {
		p.mu.Unlock()
		return
	}
	p.unlisted = false
	p.mu.Unlock()
	p.invalidate()
}

// Get implements skill.SkillProvider.
func (p *FeishuSkillProvider) Get(skill.SkillCandidate, skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	return &skill.SkillDefinition{SkillSummary: p.candidate.SkillSummary, Content: p.content}, nil
}
