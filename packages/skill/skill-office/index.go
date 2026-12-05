// Port of DSH packages/skill/skill-office/src/index.ts.
//
// Bundled Office workflows and filesystem resources for document authoring
// and operations.

package skilloffice

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/packages/skill/skill"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin identity.
const Name = "skill-office"

// providerName is the skill provider's name in `ctx.skills`.
const providerName = "dsh-office"

var skillNames = []string{"office"}

// assets is the packaged asset tree (DSH `assets/`).
//
//go:embed assets
var assets embed.FS

// PythonEnvironment is the Python source for Office scripts:
// `workspace-dependencies` directs the model to the bundled interpreter and
// libraries returned by `load_workspace_dependencies`; `user` directs it to
// an existing project or user Python.
type PythonEnvironment string

// Python environments.
const (
	WorkspaceDependencies PythonEnvironment = "workspace-dependencies"
	User                  PythonEnvironment = "user"
)

var pythonEnvironmentSections = map[PythonEnvironment]string{
	WorkspaceDependencies: "Follow an explicit user or applicable AGENTS.md requirement for a Python environment. Otherwise call `load_workspace_dependencies` and run scripts with its Python executable and bundled libraries. Do not install packages or search for a system Python for the default workflow. If the tool is unavailable, use an already configured environment and report a missing dependency only when it prevents the requested operation.",
	User:                  "Follow an explicit user or applicable AGENTS.md requirement for a Python environment. Otherwise use the project's or user's existing Python, such as `python3` or `python` on PATH. Before the first script, check that this Python can import the libraries the workflow needs. If Python or a library is missing, tell the user which packages to install; do not install packages into a global environment without the user's agreement.",
}

// Config is the resolved Office skill resources and Python environment.
type Config struct {
	// AssetRoot is the absolute assets directory containing the `office`
	// skill folder; empty uses the packaged assets.
	AssetRoot string `json:"assetRoot,omitempty"`
	// PythonEnvironment is named at the end of the `office` skill.
	PythonEnvironment PythonEnvironment `json:"pythonEnvironment"`
}

// ConfigSchema is the DSH `Config` schema.
var ConfigSchema = schemastery.Object(
	schemastery.Field("assetRoot", schemastery.String().Min(1)),
	schemastery.Field("pythonEnvironment", schemastery.Union(schemastery.Const("workspace-dependencies"), schemastery.Const("user")).Default("workspace-dependencies")),
)

var frontmatterPattern = regexp.MustCompile(`^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)`)

func parseSkill(raw, path string) (description, content string, err error) {
	match := frontmatterPattern.FindStringSubmatch(raw)
	if match == nil {
		return "", "", fmt.Errorf("skill-office: %s has no YAML frontmatter", path)
	}
	var metadata any
	if err := yaml.Unmarshal([]byte(match[1]), &metadata); err != nil {
		return "", "", fmt.Errorf("YAMLParseError: %w", err)
	}
	if object, ok := metadata.(map[string]any); ok {
		description, _ = object["description"].(string)
	}
	if description == "" {
		return "", "", fmt.Errorf("skill-office: %s has no description", path)
	}
	return description, strings.TrimSpace(raw[len(match[0]):]), nil
}

// skillRead is the outcome of reading one skill file.
type skillRead struct {
	loaded      bool
	description string
	content     string
	err         error
	persistent  bool
}

// persistentReadFailure: missing paths persist until the file appears; other
// read errors, such as locks, may clear.
func persistentReadFailure(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

type provider struct {
	ctx       cordis.Context
	assetRoot string
	python    PythonEnvironment
	control   skill.SkillProviderControl

	mu       sync.Mutex
	reported map[string]string
}

func (p *provider) Name() string { return providerName }

func (p *provider) readSkill(skillName string, options skill.SkillLookupOptions) (skillRead, error) {
	path := filepath.Join(p.assetRoot, skillName, "SKILL.md")
	raw, err := os.ReadFile(path)
	if options.Signal != nil && options.Signal.Err() != nil {
		return skillRead{}, options.Signal.Err()
	}
	if err != nil {
		return p.failed(skillName, err, persistentReadFailure(err)), nil
	}
	description, content, err := parseSkill(string(raw), path)
	if err != nil {
		// Invalid metadata, including YAML errors, persists until the file changes.
		return p.failed(skillName, err, true), nil
	}
	p.mu.Lock()
	delete(p.reported, skillName)
	p.mu.Unlock()
	return skillRead{loaded: true, description: description, content: content}, nil
}

func (p *provider) failed(skillName string, err error, persistent bool) skillRead {
	failure := "Error: " + err.Error()
	p.mu.Lock()
	report := p.reported[skillName] != failure
	p.reported[skillName] = failure
	p.mu.Unlock()
	if report {
		p.ctx.Logger().Warn(fmt.Sprintf(`skill-office: skill "%s" is unavailable: %s`, skillName, failure), nil)
	}
	return skillRead{err: err, persistent: persistent}
}

func (p *provider) List(options skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	var candidates []skill.SkillCandidate
	complete := true
	for _, skillName := range skillNames {
		read, err := p.readSkill(skillName, options)
		if err != nil {
			return skill.SkillProviderObservation{}, err
		}
		if !read.loaded {
			complete = complete && read.persistent
			continue
		}
		directory := filepath.Join(p.assetRoot, skillName)
		candidates = append(candidates, skill.SkillCandidate{
			SkillSummary: skill.SkillSummary{
				Name: skillName, Description: read.description,
				Invocation: skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
				Provider:   providerName, Source: "bundled",
				ResourceBase: &skill.SkillResourceBase{Kind: "directory", Path: filepath.ToSlash(directory)},
			},
			Rank: skill.BUNDLED_SKILL_RANK, Locator: filepath.Join(directory, "SKILL.md"),
		})
	}
	return skill.SkillProviderObservation{Candidates: candidates, Complete: complete}, nil
}

func (p *provider) Get(candidate skill.SkillCandidate, options skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	read, err := p.readSkill(candidate.Name, options)
	if err != nil {
		return nil, err
	}
	if !read.loaded {
		if !read.persistent {
			return nil, read.err
		}
		p.control.Invalidate()
		return nil, nil
	}
	content := read.content + "\n\n## Python environment\n\n" + pythonEnvironmentSections[p.python]
	return &skill.SkillDefinition{SkillSummary: candidate.SkillSummary, Content: content}, nil
}

// materializeAssets writes the packaged assets to a private directory the
// model can read resources from (DSH: the package's own `assets/`
// directory on disk). The directory is removed when the plugin unloads.
func materializeAssets() (string, error) {
	root, err := os.MkdirTemp("", "dsh-skill-office-")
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

// Plugin is the Loader row `@deepseek-ai/dsh-skill-office` (inject `skills`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return []string{skill.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the `office` skill whose `office/SKILL.md` the provider
// reads from the asset root during catalog discovery and loading; each
// distinct failure is reported once as a warning. A missing or invalid skill
// file omits the skill from a complete catalog, and its failed load returns
// nil and invalidates the catalog. Any other read error leaves discovery
// incomplete, so the registry retries it, and rejects a load.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Apply is the DSH `apply(ctx, config)` over a resolved config.
func Apply(ctx cordis.Context, config Config) error {
	assetRoot := config.AssetRoot
	if assetRoot != "" && !filepath.IsAbs(assetRoot) {
		return errors.New("skill-office: assetRoot must be an absolute directory")
	}
	if config.PythonEnvironment == "" {
		config.PythonEnvironment = WorkspaceDependencies
	}
	registry, err := cordis.Require(ctx, skill.Key)
	if err != nil {
		return err
	}
	if assetRoot == "" {
		root, err := materializeAssets()
		if err != nil {
			return err
		}
		if _, err := ctx.EffectLabeled("skill-office: packaged assets", func() cordis.Effect {
			return cordis.Effect{func() { _ = os.RemoveAll(root) }}
		}); err != nil {
			_ = os.RemoveAll(root)
			return err
		}
		assetRoot = root
	}
	_, err = registry.RegisterProvider(ctx, func(control skill.SkillProviderControl) (skill.SkillProvider, error) {
		return &provider{ctx: ctx, assetRoot: assetRoot, python: config.PythonEnvironment, control: control, reported: map[string]string{}}, nil
	})
	return err
}
