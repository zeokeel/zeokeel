// Port of DSH packages/skill/skill-office/tests/skill-office.spec.ts.

package skilloffice

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/skill/skill"
)

const (
	userPython      = "Follow an explicit user or applicable AGENTS.md requirement for a Python environment. Otherwise use the project's or user's existing Python, such as `python3` or `python` on PATH. Before the first script, check that this Python can import the libraries the workflow needs. If Python or a library is missing, tell the user which packages to install; do not install packages into a global environment without the user's agreement."
	workspacePython = "Follow an explicit user or applicable AGENTS.md requirement for a Python environment. Otherwise call `load_workspace_dependencies` and run scripts with its Python executable and bundled libraries. Do not install packages or search for a system Python for the default workflow. If the tool is unavailable, use an already configured environment and report a missing dependency only when it prevents the requested operation."
)

func mount(t *testing.T, config map[string]any) (*skill.SkillRegistry, *cordis.Fiber, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(skill.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(root, skill.Key)
	var value cordis.Value
	if config != nil {
		value = config
	}
	fiber, err := root.Plugin(Plugin{}, value)
	if err == nil {
		err = fiber.Error()
	}
	return registry, fiber, err
}

func get(t *testing.T, r *skill.SkillRegistry, name string) *skill.SkillDefinition {
	t.Helper()
	definition, err := r.Get(name, skill.SkillViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return definition
}

func catalog(t *testing.T, r *skill.SkillRegistry) (bool, []string) {
	t.Helper()
	snapshot, err := r.Snapshot(skill.SkillViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range snapshot.Skills {
		names = append(names, s.Name)
	}
	return snapshot.Complete, names
}

func copyAssets(t *testing.T) string {
	root := t.TempDir()
	data, _ := assets.ReadFile("assets/office/SKILL.md")
	_ = os.MkdirAll(filepath.Join(root, "office"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "office", "SKILL.md"), data, 0o644)
	return root
}

func TestLoadsThePackagedBodyAndRemovesCandidatesOnDisposal(t *testing.T) {
	r, fiber, err := mount(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, names := catalog(t, r); len(names) != 1 || names[0] != "office" {
		t.Fatal(names)
	}
	loaded := get(t, r, "office")
	if loaded.Description != "Create, read, edit, and validate Word, PowerPoint, and Excel files; render Office files and PDFs; convert or recalculate. Load first to enable document_render, document_convert, document_recalculate." {
		t.Fatal(loaded.Description)
	}
	if loaded.Source != "bundled" || loaded.Provider != "dsh-office" || !loaded.Invocation.ModelInvocable || !loaded.Invocation.UserInvocable || loaded.ResourceBase.Kind != "directory" {
		t.Fatal(loaded.SkillSummary)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(loaded.ResourceBase.Path), "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	body := strings.TrimSpace(frontmatterPattern.ReplaceAllString(string(raw), ""))
	if loaded.Content != body+"\n\n## Python environment\n\n"+workspacePython {
		t.Fatal(loaded.Content)
	}
	if !strings.Contains(loaded.Content, "`document_render`, `document_convert`, and `document_recalculate` become available on the next step; if one is missing later, load `office` again.") {
		t.Fatal("route")
	}
	if len(loaded.Content)/4 > 350 {
		t.Fatal("budget")
	}
	directory := filepath.FromSlash(loaded.ResourceBase.Path)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, names := catalog(t, r); len(names) != 0 {
		t.Fatal(names)
	}
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatal("packaged assets kept after unload")
	}
}

func TestSelectsThePythonEnvironment(t *testing.T) {
	for _, c := range []struct {
		config  map[string]any
		section string
	}{{nil, workspacePython}, {map[string]any{"pythonEnvironment": "user"}, userPython}, {map[string]any{"pythonEnvironment": "workspace-dependencies"}, workspacePython}} {
		r, _, err := mount(t, c.config)
		if err != nil {
			t.Fatal(err)
		}
		if content := get(t, r, "office").Content; !strings.HasSuffix(content, "\n\n## Python environment\n\n"+c.section) {
			t.Fatal(content)
		}
	}
	if _, err := ConfigSchema.Validate(map[string]any{"pythonEnvironment": "system"}); err == nil || !strings.Contains(err.Error(), "pythonEnvironment") {
		t.Fatal(err)
	}
}

func TestParsesFrontmatterAndLeavesBodyMetadataLinesIntact(t *testing.T) {
	for _, c := range []struct{ header, newline, description string }{
		{`description: "Quoted: description"`, "\r\n", "Quoted: description"},
		{"description: >-\n  Folded\n  description", "\n", "Folded description"},
	} {
		root := copyAssets(t)
		body := "# Office instructions\n\ndescription: instruction text"
		_ = os.WriteFile(filepath.Join(root, "office", "SKILL.md"), []byte(strings.ReplaceAll("---\n"+c.header+"\n---\n\n"+body+"\n", "\n", c.newline)), 0o644)
		r, _, err := mount(t, map[string]any{"assetRoot": root})
		if err != nil {
			t.Fatal(err)
		}
		loaded := get(t, r, "office")
		if loaded.Description != c.description || loaded.Content != strings.ReplaceAll(body, "\n", c.newline)+"\n\n## Python environment\n\n"+workspacePython {
			t.Fatalf("%q %q", loaded.Description, loaded.Content)
		}
	}
}

func TestRejectsARelativeAssetRoot(t *testing.T) {
	r, _, err := mount(t, map[string]any{"assetRoot": "assets"})
	if err == nil || !strings.Contains(err.Error(), "absolute directory") {
		t.Fatal(err)
	}
	if _, names := catalog(t, r); len(names) != 0 {
		t.Fatal(names)
	}
}

func TestOmitsMissingOrInvalidSkillsFromACompleteCatalog(t *testing.T) {
	root := copyAssets(t)
	file := filepath.Join(root, "office", "SKILL.md")
	original, _ := os.ReadFile(file)
	for _, content := range []string{
		"# Missing frontmatter\ndescription: body text\n",
		"---\n\n---\n# Instructions\n", "---\nname: office\n---\n# Instructions\n", "---\ndescription: 3\n---\n# I\n",
		"---\ndescription: [unclosed\n---\n# Instructions\n",
	} {
		_ = os.WriteFile(file, []byte(content), 0o644)
		r, _, err := mount(t, map[string]any{"assetRoot": root})
		if err != nil {
			t.Fatal(err)
		}
		if complete, names := catalog(t, r); !complete || len(names) != 0 {
			t.Fatal(content, complete, names)
		}
	}
	_ = os.Remove(file)
	r, _, _ := mount(t, map[string]any{"assetRoot": root})
	if complete, names := catalog(t, r); !complete || len(names) != 0 {
		t.Fatal(complete, names)
	}
	_ = os.WriteFile(file, original, 0o644)
	r, _, _ = mount(t, map[string]any{"assetRoot": root})
	if complete, names := catalog(t, r); !complete || len(names) != 1 {
		t.Fatal(complete, names)
	}
	_ = os.Remove(file)
	if get(t, r, "office") != nil {
		t.Fatal("removed skill loaded")
	}
	if complete, names := catalog(t, r); !complete || len(names) != 0 {
		t.Fatal("invalidated catalog", complete, names)
	}
}

func TestRetriesReadErrorsOtherThanAMissingPath(t *testing.T) {
	root := copyAssets(t)
	file := filepath.Join(root, "office", "SKILL.md")
	original, _ := os.ReadFile(file)
	_ = os.Remove(file)
	_ = os.Mkdir(file, 0o755) // EISDIR stands in for a lock or permission error.
	r, _, err := mount(t, map[string]any{"assetRoot": root})
	if err != nil {
		t.Fatal(err)
	}
	if complete, names := catalog(t, r); complete || len(names) != 0 {
		t.Fatal(complete, names)
	}
	_ = os.Remove(file)
	_ = os.WriteFile(file, original, 0o644)
	if complete, names := catalog(t, r); !complete || len(names) != 1 {
		t.Fatal(complete, names)
	}
	_ = os.Remove(file)
	_ = os.Mkdir(file, 0o755)
	if _, err := r.Get("office", skill.SkillViewOptions{}); err == nil {
		t.Fatal("expected EISDIR")
	}
}
