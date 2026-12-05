// Port of DSH packages/skill/skill-filesystem/tests/{skill-filesystem,skill-filesystem-watcher}.spec.ts.

package skillfilesystem

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeSkill(t *testing.T, root, name, description string) {
	mustWrite(t, filepath.Join(root, name, "SKILL.md"), "---\nname: "+name+"\ndescription: "+description+"\n---\n\nUse the skill.\n")
}

func writeFlatSkill(t *testing.T, root, name, description, body string) {
	mustWrite(t, filepath.Join(root, name+".md"), "---\nname: "+name+"\ndescription: "+description+"\n---\n\n"+body+"\n")
}

type harness struct {
	root     cordis.Context
	registry *skill.SkillRegistry
	fiber    *cordis.Fiber
}

func setup(t *testing.T, withFs bool, config map[string]any) (*harness, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(skill.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if withFs {
		if _, err := root.Plugin(fslocal.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	registry, _ := cordis.Get(root, skill.Key)
	fiber, err := root.Plugin(Plugin{}, config)
	if err == nil {
		err = fiber.Error()
	}
	return &harness{root: root, registry: registry, fiber: fiber}, err
}

func setupLocal(t *testing.T, home string, extra map[string]any) *harness {
	t.Helper()
	config := map[string]any{"dshHome": filepath.Join(home, ".dsh"), "agentsHome": filepath.Join(home, ".agents"), "watch": false}
	for key, value := range extra {
		config[key] = value
	}
	h, err := setup(t, false, config)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *harness) list(t *testing.T, cwd string) []skill.SkillSummary {
	t.Helper()
	skills, err := h.registry.List(skill.SkillViewOptions{SkillLookupOptions: skill.SkillLookupOptions{Cwd: cwd}})
	if err != nil {
		t.Fatal(err)
	}
	return skills
}

func names(skills []skill.SkillSummary) []string {
	out := []string{}
	for _, item := range skills {
		out = append(out, item.Name)
	}
	return out
}

func find(skills []skill.SkillSummary, name string) *skill.SkillSummary {
	for i := range skills {
		if skills[i].Name == name {
			return &skills[i]
		}
	}
	return nil
}

func (h *harness) get(t *testing.T, name, cwd string) *skill.SkillDefinition {
	t.Helper()
	definition, err := h.registry.Get(name, skill.SkillViewOptions{SkillLookupOptions: skill.SkillLookupOptions{Cwd: cwd}})
	if err != nil {
		t.Fatal(err)
	}
	return definition
}

func TestPluginMetadata(t *testing.T) {
	if (Plugin{}).Name() != "skill-filesystem" || !reflect.DeepEqual((Plugin{}).Inject(), []string{"skills"}) {
		t.Fatal("metadata")
	}
}

func TestDiscoversRootsInPriorityOrder(t *testing.T) {
	for _, withFs := range []bool{false, true} {
		home, project, custom, bundled := tempDir(t), tempDir(t), tempDir(t), tempDir(t)
		_ = os.MkdirAll(filepath.Join(project, ".git"), 0o755)
		_ = os.MkdirAll(filepath.Join(project, "src"), 0o755)
		writeSkill(t, filepath.Join(home, ".agents/skills"), "same", "user agents skill")
		writeSkill(t, filepath.Join(home, ".dsh/skills"), "same", "user dsh skill")
		writeSkill(t, custom, "same", "custom skill")
		writeSkill(t, filepath.Join(project, ".agents/skills"), "same", "project agents skill")
		writeSkill(t, filepath.Join(project, ".dsh/skills"), "same", "project dsh skill")
		writeSkill(t, custom, "custom-only", "custom only")
		writeSkill(t, filepath.Join(home, ".dsh/skills/.system"), "hidden-system", "hidden system")
		writeSkill(t, bundled, "bundled-only", "bundled skill")
		writeSkill(t, bundled, "same", "bundled skill")
		h, err := setup(t, withFs, map[string]any{
			"dshHome": filepath.Join(home, ".dsh"), "agentsHome": filepath.Join(home, ".agents"), "watch": false,
			"customSkillDirs": []any{custom}, "bundledSkillDir": bundled,
		})
		if err != nil {
			t.Fatal(err)
		}
		skills := h.list(t, filepath.Join(project, "src"))
		if !reflect.DeepEqual(names(skills), []string{"bundled-only", "custom-only", "same"}) {
			t.Fatal(withFs, names(skills))
		}
		if same := find(skills, "same"); same.Description != "project dsh skill" || same.Source != "project-dsh" {
			t.Fatal(same)
		}
		if find(skills, "bundled-only").Source != "bundled" || h.get(t, "bundled-only", "").Content != "Use the skill." {
			t.Fatal("bundled")
		}
		noGit := tempDir(t)
		writeSkill(t, filepath.Join(noGit, ".dsh/skills"), "fallback-root", "Fallback root")
		if find(h.list(t, noGit), "fallback-root") == nil {
			t.Fatal("fallback root")
		}
	}
}

func TestUnreadableTrustedHostSkill(t *testing.T) {
	home, bundled := tempDir(t), tempDir(t)
	writeSkill(t, bundled, "bundled-only", "bundled skill")
	h := setupLocal(t, home, map[string]any{"bundledSkillDir": bundled})
	if !reflect.DeepEqual(names(h.list(t, "")), []string{"bundled-only"}) {
		t.Fatal("list")
	}
	file := filepath.Join(bundled, "bundled-only/SKILL.md")
	_ = os.Remove(file)
	_ = os.Mkdir(file, 0o755)
	_, err := h.registry.Get("bundled-only", skill.SkillViewOptions{})
	var skillErr *skill.SkillError
	if !errors.As(err, &skillErr) || skillErr.Code != skill.SKILL_READ_FAILED {
		t.Fatal(err)
	}
}

func TestProjectOverridesRuntime(t *testing.T) {
	home, project, custom := tempDir(t), tempDir(t), tempDir(t)
	_ = os.MkdirAll(filepath.Join(project, ".git"), 0o755)
	writeSkill(t, filepath.Join(project, ".dsh/skills"), "project-name", "Project wins")
	writeSkill(t, custom, "runtime-name", "Custom loses")
	writeSkill(t, filepath.Join(home, ".dsh/skills"), "runtime-name", "User loses")
	h := setupLocal(t, home, map[string]any{"customSkillDirs": []any{custom}})
	for _, item := range [][2]string{{"project-name", "Runtime loses to project"}, {"runtime-name", "Runtime wins"}} {
		if _, err := h.registry.Register(h.root, skill.SkillRegistration{Name: item[0], Description: item[1], Content: "Runtime body.", Source: "runtime"}); err != nil {
			t.Fatal(err)
		}
	}
	if h.get(t, "project-name", project).Description != "Project wins" || h.get(t, "runtime-name", project).Description != "Runtime wins" {
		t.Fatal("priority")
	}
}

func TestParsesFlatSkillsAndFiltersInvalid(t *testing.T) {
	home := tempDir(t)
	root := filepath.Join(home, ".dsh/skills")
	writeFlatSkill(t, root, "flat-skill", "flat description", "Flat instructions.")
	mustWrite(t, filepath.Join(root, "rich-skill.md"), strings.Join([]string{
		"---", "name: rich-skill", "description: rich description", "whenToUse: For richer local parsing",
		"disable-model-invocation: off", "user-invocable: YES", "metadata:", "  owner: tests", "---", "", "Rich body.",
	}, "\n"))
	mustWrite(t, filepath.Join(root, "bad.md"), "---\nname: Bad_Name\ndescription: bad\n---\n\nbad")
	mustWrite(t, filepath.Join(root, "missing-description.md"), "---\nname: missing-description\n---\n\nbad")
	mustWrite(t, filepath.Join(root, "no-frontmatter.md"), "No frontmatter.")
	mustWrite(t, filepath.Join(root, "plain-markdown.md"), "# Notes\nNot a skill.")
	mustWrite(t, filepath.Join(root, "open-frontmatter.md"), "---\nname: open-frontmatter")
	mustWrite(t, filepath.Join(root, "non-object.md"), "---\n[]\n---\n\nbad")
	mustWrite(t, filepath.Join(root, "no-trailing-body.md"), "---\nname: no-trailing-body\ndescription: No trailing body\n---")
	mustWrite(t, filepath.Join(root, "notes.txt"), "ignored")
	_ = os.MkdirAll(filepath.Join(root, "not-a-skill"), 0o755)
	mustWrite(t, filepath.Join(root, "user-only-skill/SKILL.md"), "---\nname: user-only-skill\ndescription: user-only description\ndisable-model-invocation: true\n---\n\nUser-only.\n")
	mustWrite(t, filepath.Join(root, "model-only-skill/SKILL.md"), "---\nname: model-only-skill\ndescription: model-only description\nuser-invocable: false\n---\n\nModel-only.\n")
	h := setupLocal(t, home, nil)
	listed := h.list(t, "")
	flat := find(listed, "flat-skill")
	_ = os.Remove(filepath.Join(root, "flat-skill.md"))
	if !reflect.DeepEqual(names(listed), []string{"flat-skill", "model-only-skill", "no-trailing-body", "rich-skill", "user-only-skill"}) {
		t.Fatal(names(listed))
	}
	if flat.Invocation != (skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true}) || h.get(t, "flat-skill", "") != nil {
		t.Fatal("flat")
	}
	if user := h.get(t, "user-only-skill", ""); user.Invocation != (skill.SkillInvocationPolicy{UserInvocable: true}) || user.Content != "User-only." {
		t.Fatal(user)
	}
	if model := h.get(t, "model-only-skill", ""); model.Invocation != (skill.SkillInvocationPolicy{ModelInvocable: true}) || model.Content != "Model-only." {
		t.Fatal(model)
	}
	rich := h.get(t, "rich-skill", "")
	if rich.WhenToUse != "For richer local parsing" || rich.Invocation != (skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true}) || !reflect.DeepEqual(rich.Metadata, map[string]any{"owner": "tests"}) {
		t.Fatal(rich)
	}
	if h.get(t, "no-trailing-body", "") == nil {
		t.Fatal("no-trailing-body")
	}
}

func TestInvocationBooleanSpellings(t *testing.T) {
	home := tempDir(t)
	root := filepath.Join(home, ".dsh/skills")
	truthy := []string{"true", "TRUE", `"true"`, "yes", "ON", "1", `"1"`}
	falsy := []string{"false", "FALSE", `"false"`, "no", "OFF", "0", `"0"`}
	for i, value := range truthy {
		name := "truthy-" + string(rune('a'+i))
		mustWrite(t, filepath.Join(root, name+".md"), "---\nname: "+name+"\ndescription: T\ndisable-model-invocation: "+value+"\n---\n\nTruthy.")
	}
	for i, value := range falsy {
		name := "falsy-" + string(rune('a'+i))
		mustWrite(t, filepath.Join(root, name+".md"), "---\nname: "+name+"\ndescription: F\nuser-invocable: "+value+"\n---\n\nFalsy.")
	}
	h := setupLocal(t, home, nil)
	for i := range truthy {
		if got := h.get(t, "truthy-"+string(rune('a'+i)), ""); got == nil || got.Invocation != (skill.SkillInvocationPolicy{UserInvocable: true}) {
			t.Fatal(truthy[i], got)
		}
	}
	for i := range falsy {
		if got := h.get(t, "falsy-"+string(rune('a'+i)), ""); got == nil || got.Invocation != (skill.SkillInvocationPolicy{ModelInvocable: true}) {
			t.Fatal(falsy[i], got)
		}
	}
}

func TestRejectsLegacyAndInvalidInvocation(t *testing.T) {
	home := tempDir(t)
	root := filepath.Join(home, ".dsh/skills")
	writeSkill(t, root, "good-skill", "Good skill")
	for _, item := range [][2]string{
		{"legacy-model", "disableModelInvocation: true"}, {"legacy-positive-model", "modelInvocable: false"},
		{"legacy-user", "userInvocable: false"}, {"bad-string", "disable-model-invocation: maybe"}, {"bad-value", "user-invocable: null"},
	} {
		mustWrite(t, filepath.Join(root, item[0]+".md"), "---\nname: "+item[0]+"\ndescription: "+item[0]+"\n"+item[1]+"\n---\n\nBad.\n")
	}
	mustWrite(t, filepath.Join(root, "bad-yaml.md"), "---\nname: bad-yaml\ndescription: [unclosed\n---\n\nBad body.\n")
	h := setupLocal(t, home, nil)
	if !reflect.DeepEqual(names(h.list(t, "")), []string{"good-skill"}) {
		t.Fatal(names(h.list(t, "")))
	}
}

func TestCRLFFrontmatter(t *testing.T) {
	home := tempDir(t)
	root := filepath.Join(home, ".dsh/skills")
	mustWrite(t, filepath.Join(root, "crlf-skill.md"), strings.Join([]string{"---", "name: crlf-skill", "description: CRLF skill", "metadata:", `  marker: "----"`, "---", "", "CRLF body."}, "\r\n"))
	mustWrite(t, filepath.Join(root, "block-skill.md"), strings.Join([]string{"---", "name: block-skill", "description: |", "  Includes a ---- marker that is not a delimiter.", "---", "", "Block body."}, "\n"))
	h := setupLocal(t, home, nil)
	crlf := h.get(t, "crlf-skill", "")
	if crlf.Content != "CRLF body." || !reflect.DeepEqual(crlf.Metadata, map[string]any{"marker": "----"}) {
		t.Fatal(crlf)
	}
	block := h.get(t, "block-skill", "")
	if block.Description != "Includes a ---- marker that is not a delimiter.\n" || block.Content != "Block body." {
		t.Fatal(block)
	}
}

func TestLinkedSkills(t *testing.T) {
	for _, withFs := range []bool{false, true} {
		home, external := tempDir(t), tempDir(t)
		writeSkill(t, external, "linked-dir", "Linked directory")
		writeFlatSkill(t, external, "linked-flat", "Linked flat", "Flat body.")
		root := filepath.Join(home, ".dsh/skills")
		_ = os.MkdirAll(root, 0o755)
		_ = os.Symlink(filepath.Join(external, "linked-dir"), filepath.Join(root, "linked-dir"))
		_ = os.Symlink(filepath.Join(external, "linked-flat.md"), filepath.Join(root, "linked-flat.md"))
		_ = os.Symlink(filepath.Join(external, "missing"), filepath.Join(root, "broken-link"))
		_ = os.Symlink("/dev/null", filepath.Join(root, "device-link"))
		h, err := setup(t, withFs, map[string]any{"dshHome": filepath.Join(home, ".dsh"), "agentsHome": filepath.Join(home, ".agents"), "watch": false})
		if err != nil {
			t.Fatal(err)
		}
		catalog := h.list(t, "")
		if !reflect.DeepEqual(names(catalog), []string{"linked-dir", "linked-flat"}) {
			t.Fatal(withFs, names(catalog))
		}
		for _, name := range []string{"linked-dir", "linked-flat"} {
			path, base := filepath.Join(external, name+".md"), root
			if name == "linked-dir" {
				path, base = filepath.Join(external, name, "SKILL.md"), filepath.Join(root, name)
			}
			loaded := h.get(t, name, "")
			if find(catalog, name).Path != path || loaded.Path != path || loaded.ResourceBase.Path != base {
				t.Fatal(withFs, name, find(catalog, name).Path, loaded.Path, loaded.ResourceBase)
			}
		}
		mustWrite(t, filepath.Join(external, "replacement.md"), "---\nname: linked-flat\ndescription: Replacement\n---\n\nReplacement body.\n")
		_ = os.Remove(filepath.Join(root, "linked-flat.md"))
		_ = os.Symlink(filepath.Join(external, "replacement.md"), filepath.Join(root, "linked-flat.md"))
		if h.get(t, "linked-flat", "").Content != "Replacement body." {
			t.Fatal("replacement")
		}
	}
}

func TestNotTextSkillIgnoredThroughFileSystem(t *testing.T) {
	home := tempDir(t)
	root := filepath.Join(home, ".dsh/skills")
	writeSkill(t, root, "good-skill", "Good")
	mustWrite(t, filepath.Join(root, "binary.md"), "---\nname: binary\ndescription: \xff\xfe\n---\n")
	h, err := setup(t, true, map[string]any{"dshHome": filepath.Join(home, ".dsh"), "agentsHome": filepath.Join(home, ".agents"), "watch": false})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names(h.list(t, "")), []string{"good-skill"}) {
		t.Fatal(names(h.list(t, "")))
	}
}

type toolActor string

func (a toolActor) ToolName() string { return string(a) }

func TestObservedInvalidation(t *testing.T) {
	home := tempDir(t)
	root := filepath.Join(home, ".agents/skills")
	h := setupLocal(t, home, nil)
	if len(h.list(t, "")) != 0 {
		t.Fatal("empty")
	}
	var invalidations atomic.Int32
	_, _ = h.root.On(skill.EventChange, func([]cordis.Value) cordis.EventResult { invalidations.Add(1); return cordis.Continue() })
	writeSkill(t, root, "observed-skill", "Observed skill")
	path := filepath.Join(root, "observed-skill/SKILL.md")
	emit := func(displayPath string, actor any) {
		dshfs.EmitObserved(h.root, dshfs.FsTarget{TargetKey: dshfs.FsTargetKey(displayPath), DisplayPath: displayPath}, dshfs.FsObservation{Kind: "present"}, actor)
	}
	emit(path, nil)
	emit(path, struct{}{})
	emit(path, toolActor("read"))
	emit(filepath.Join(home, "outside.md"), toolActor("write"))
	emit(root, toolActor("write"))
	emit(filepath.Join(root, "observed-skill/references/notes.md"), toolActor("write"))
	emit(filepath.Join(home, ".dsh/skills/.system/SKILL.md"), toolActor("write"))
	emit(filepath.Join(root, "flat-skill.md"), toolActor("write"))
	emit(path, toolActor("edit"))
	if invalidations.Load() != 2 {
		t.Fatal(invalidations.Load())
	}
	if !reflect.DeepEqual(names(h.list(t, "")), []string{"observed-skill"}) {
		t.Fatal("list")
	}
}

func waitFor(t *testing.T, accept func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !accept() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for watcher state")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWatchRefreshesAdditionsChangesDeletionsAndMissingRoot(t *testing.T) {
	home := tempDir(t)
	root := filepath.Join(home, ".dsh/skills")
	h := setupLocal(t, home, map[string]any{"watch": true, "watchStabilityThresholdMs": 20, "watchPollIntervalMs": 10})
	if len(h.list(t, "")) != 0 {
		t.Fatal("empty")
	}
	// The root is missing: an ancestor watcher observes its creation.
	writeSkill(t, root, "added", "Added")
	waitFor(t, func() bool { return find(h.list(t, ""), "added") != nil })
	writeSkill(t, root, "added", "Changed")
	waitFor(t, func() bool { s := find(h.list(t, ""), "added"); return s != nil && s.Description == "Changed" })
	_ = os.RemoveAll(filepath.Join(root, "added"))
	waitFor(t, func() bool { return len(h.list(t, "")) == 0 })
	_ = os.RemoveAll(root)
	waitFor(t, func() bool { return len(h.list(t, "")) == 0 })
	writeFlatSkill(t, root, "recreated", "Recreated", "Body.")
	waitFor(t, func() bool { return find(h.list(t, ""), "recreated") != nil })
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestBoundsProjectWatchers(t *testing.T) {
	home, first, second := tempDir(t), tempDir(t), tempDir(t)
	_ = os.MkdirAll(filepath.Join(first, ".git"), 0o755)
	_ = os.MkdirAll(filepath.Join(second, ".git"), 0o755)
	writeSkill(t, filepath.Join(first, ".agents/skills"), "first-project", "First project")
	writeSkill(t, filepath.Join(second, ".agents/skills"), "second-project", "Second project")
	h := setupLocal(t, home, map[string]any{
		"customSkillDirs": []any{filepath.Join(first, ".agents/skills")}, "watch": true,
		"watchMaxProjects": 1, "watchStabilityThresholdMs": 20, "watchPollIntervalMs": 10,
	})
	if find(h.list(t, first), "first-project") == nil || find(h.list(t, second), "second-project") == nil {
		t.Fatal("lists")
	}
	writeSkill(t, filepath.Join(first, ".agents/skills"), "first-project", "First project refreshed")
	waitFor(t, func() bool { return find(h.list(t, first), "first-project").Description == "First project refreshed" })
	_ = h.fiber.Dispose()
}

func TestRepeatedDisposalAndLateObservation(t *testing.T) {
	home := tempDir(t)
	nonDirectory := filepath.Join(home, "not-a-directory")
	mustWrite(t, nonDirectory, "not a skill root")
	writeSkill(t, filepath.Join(home, ".agents/skills"), "disposed-skill", "Disposed skill")
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	_, _ = root.Plugin(skill.Plugin{}, nil)
	registry, _ := cordis.Get(root, skill.Key)
	var provider *FileSystemSkillProvider
	disposer, err := registry.RegisterProvider(root, func(control skill.SkillProviderControl) (skill.SkillProvider, error) {
		var err error
		provider, err = NewFileSystemSkillProvider(root, control, Config{
			ProviderName: "filesystem", IncludeDefaultRoots: true, DshHome: filepath.Join(home, ".dsh"), AgentsHome: filepath.Join(home, ".agents"),
			CustomSkillDirs: []string{nonDirectory}, Watch: true, WatchStabilityThresholdMs: 20, WatchPollIntervalMs: 10, WatchMaxProjects: 128, WatchFollowSymlinks: true,
		})
		return provider, err
	})
	if err != nil {
		t.Fatal(err)
	}
	before, err := provider.List(skill.SkillLookupOptions{})
	if err != nil || len(before.Candidates) != 1 || before.Candidates[0].Name != "disposed-skill" {
		t.Fatal(before, err)
	}
	provider.Dispose()
	provider.Dispose()
	provider.ObserveHostMutation(filepath.Join(home, ".agents/skills/disposed-skill/SKILL.md"))
	after, err := provider.List(skill.SkillLookupOptions{})
	if err != nil || len(after.Candidates) != 1 {
		t.Fatal(after, err)
	}
	disposer.Dispose()
}

func TestRefreshesThroughFollowedSymlink(t *testing.T) {
	home, external := tempDir(t), tempDir(t)
	root := filepath.Join(home, ".dsh/skills")
	writeSkill(t, external, "linked-skill", "First linked description")
	_ = os.MkdirAll(root, 0o755)
	_ = os.Symlink(filepath.Join(external, "linked-skill"), filepath.Join(root, "linked-skill"))
	h := setupLocal(t, home, map[string]any{"watch": true, "watchFollowSymlinks": true, "watchStabilityThresholdMs": 20, "watchPollIntervalMs": 10})
	if h.list(t, "")[0].Description != "First linked description" {
		t.Fatal("first")
	}
	writeSkill(t, external, "linked-skill", "Second linked description")
	waitFor(t, func() bool { return h.list(t, "")[0].Description == "Second linked description" })
	_ = h.fiber.Dispose()
}

func TestValidatesWatcherTunables(t *testing.T) {
	for field, value := range map[string]any{"watchMaxProjects": 0, "watchPollIntervalMs": 1.5, "watchStabilityThresholdMs": 0} {
		_, err := setup(t, false, map[string]any{field: value, "watch": false})
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Fatal(field, err)
		}
	}
}

func TestDefaultHomeRoots(t *testing.T) {
	envHome := tempDir(t)
	t.Setenv("ZEOKEEL_HOME", filepath.Join(envHome, ".dsh"))
	t.Setenv("DSH_AGENTS_HOME", filepath.Join(envHome, ".agents"))
	bundled := filepath.Join(envHome, "bundled-skills")
	t.Setenv(BundledSkillDirEnv, bundled)
	writeSkill(t, filepath.Join(envHome, ".dsh/skills"), "env-skill", "Env skill")
	writeSkill(t, bundled, "env-bundled-skill", "Env bundled skill")
	h, err := setup(t, false, map[string]any{"watch": false})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names(h.list(t, "")), []string{"env-bundled-skill", "env-skill"}) {
		t.Fatal(names(h.list(t, "")))
	}
	customOnly := filepath.Join(envHome, "custom-only")
	writeSkill(t, customOnly, "custom-isolated-skill", "Custom isolated skill")
	isolated, err := setup(t, false, map[string]any{"providerName": "isolated", "includeDefaultRoots": false, "customSkillDirs": []any{customOnly}, "watch": false})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names(isolated.list(t, "")), []string{"custom-isolated-skill"}) {
		t.Fatal(names(isolated.list(t, "")))
	}
	provider, err := NewFileSystemSkillProvider(h.root, skill.SkillProviderControl{Signal: context.Background(), Invalidate: func() {}}, Config{WatchStabilityThresholdMs: 1, WatchPollIntervalMs: 1, WatchMaxProjects: 1})
	if err != nil || provider.Name() != "filesystem" {
		t.Fatal(err)
	}
}

func TestErrorMessage(t *testing.T) {
	if got := errorMessage(dsherror.Named("FsError", "boom", "FS_IO_ERROR", nil)); got != "FsError: boom" {
		t.Fatal(got)
	}
}
