// Port of DSH packages/sandbox/sandbox-windows-acl/src/acl-skill.ts.
//
// Registers the bundled Windows sandbox ACL diagnosis skill. The provider
// owns a private filesystem copy of its resources so external PowerShell can
// execute them (DSH: even when the package lives inside ASAR or SEA; here the
// assets are embedded in the binary). Disposing the registration removes both
// the provider and its resource copy.

package sandboxwindowsacl

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/packages/skill/skill"
)

// ACL_DIAGNOSIS_SKILL is the bundled skill that diagnoses Windows sandbox ACL failures.
const ACL_DIAGNOSIS_SKILL = "diagnose-windows-sandbox-acl"

// aclSkillProvider is the provider name this module registers the skill under.
const aclSkillProvider = "dsh-windows-acl"

//go:embed assets/diagnose-windows-sandbox-acl
var packagedAssets embed.FS

var frontmatterPattern = regexp.MustCompile(`^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)`)

func parseSkill(raw, path string) (description, content string, err error) {
	match := frontmatterPattern.FindStringSubmatch(raw)
	if match == nil {
		return "", "", fmt.Errorf("dsh-sandbox-windows-acl: %s has no YAML frontmatter", path)
	}
	var metadata any
	if err := yaml.Unmarshal([]byte(match[1]), &metadata); err != nil {
		return "", "", err
	}
	if object, ok := metadata.(map[string]any); ok {
		description, _ = object["description"].(string)
	}
	if description == "" {
		return "", "", fmt.Errorf("dsh-sandbox-windows-acl: %s has no description", path)
	}
	return description, strings.TrimSpace(raw[len(match[0]):]), nil
}

// aclDiagnosisProvider lists the one bundled candidate and loads its body
// from the private resource copy.
type aclDiagnosisProvider struct{ candidate skill.SkillCandidate }

func (p aclDiagnosisProvider) Name() string { return aclSkillProvider }

func (p aclDiagnosisProvider) List(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	return skill.CompleteObservation(p.candidate), nil
}

func (p aclDiagnosisProvider) Get(entry skill.SkillCandidate, options skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	if options.Signal != nil && options.Signal.Err() != nil {
		return nil, options.Signal.Err()
	}
	entryPath, _ := entry.Locator.(string)
	raw, err := os.ReadFile(entryPath)
	if err != nil {
		return nil, err
	}
	_, content, err := parseSkill(string(raw), entryPath)
	if err != nil {
		return nil, err
	}
	return &skill.SkillDefinition{SkillSummary: entry.SkillSummary, Content: content, Metadata: entry.Metadata}, nil
}

// RegisterAclDiagnosisSkill registers the bundled diagnosis skill with a
// private resource directory owned by ctx's fiber. Missing or invalid
// packaged assets fail registration; disposal removes the directory.
func RegisterAclDiagnosisSkill(ctx cordis.Context) error {
	skills, ok := ctx.Get(skill.Key)
	if !ok {
		return fmt.Errorf("dsh-sandbox-windows-acl: service %q is not available", skill.ServiceName)
	}
	directory, err := os.MkdirTemp("", "dsh-acl-skill-")
	if err != nil {
		return err
	}
	resources, err := ctx.EffectLabeled("Windows ACL diagnosis skill resources", func() cordis.Effect {
		return cordis.Effect{func() { _ = os.RemoveAll(directory) }}
	})
	if err != nil {
		_ = os.RemoveAll(directory)
		return err
	}
	fail := func(cause error) error {
		resources.Dispose()
		return cause
	}
	if err := os.Mkdir(filepath.Join(directory, "scripts"), 0o777); err != nil {
		return fail(err)
	}
	for _, path := range []string{"SKILL.md", "scripts/diagnose-windows-sandbox-acl.ps1"} {
		data, err := packagedAssets.ReadFile("assets/" + ACL_DIAGNOSIS_SKILL + "/" + path)
		if err != nil {
			return fail(err)
		}
		file, err := os.OpenFile(filepath.Join(directory, filepath.FromSlash(path)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fail(err)
		}
		_, writeErr := file.Write(data)
		closeErr := file.Close()
		if writeErr != nil {
			return fail(writeErr)
		}
		if closeErr != nil {
			return fail(closeErr)
		}
	}
	locator := filepath.Join(directory, "SKILL.md")
	raw, err := os.ReadFile(locator)
	if err != nil {
		return fail(err)
	}
	description, _, err := parseSkill(string(raw), locator)
	if err != nil {
		return fail(err)
	}
	candidate := skill.SkillCandidate{
		SkillSummary: skill.SkillSummary{
			Name:         ACL_DIAGNOSIS_SKILL,
			Description:  description,
			Invocation:   skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
			Provider:     aclSkillProvider,
			Source:       "bundled",
			ResourceBase: &skill.SkillResourceBase{Kind: "directory", Path: directory},
		},
		Rank:    skill.BUNDLED_SKILL_RANK,
		Locator: locator,
	}
	if _, err := skills.RegisterProvider(ctx, func(skill.SkillProviderControl) (skill.SkillProvider, error) {
		return aclDiagnosisProvider{candidate: candidate}, nil
	}); err != nil {
		return fail(err)
	}
	return nil
}
