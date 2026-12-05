// Port of DSH packages/preset/agent-preset/tests/skills.spec.ts, plus the
// Go-only pin of the embedded files against the published npm package.

package agentpreset_test

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/preset/agent-preset"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	skillfilesystem "github.com/zeokeel/zeokeel/packages/skill/skill-filesystem"
	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// prunerThresholdChars is `thresholdChars` of the web-app standard preset's
// tool-result pruner: a skill result below it reaches the model intact.
const prunerThresholdChars = 8192

// testDocumentMaxBytes is the fixture read budget.
const testDocumentMaxBytes = 1 << 20

func skillsDir(t *testing.T) string {
	t.Helper()
	dir, err := agentpreset.SkillsDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// body is what the `skill` tool returns: the file without its frontmatter.
func body(t *testing.T) string {
	text := readText(t, filepath.Join(skillsDir(t), "dsh-doc", "SKILL.md"))
	end := strings.Index(text[4:], "\n---\n") + 4
	return text[end+len("\n---\n"):]
}

func walkFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func markdownFiles(t *testing.T, dir string) []string {
	var out []string
	for _, file := range walkFiles(t, dir) {
		if strings.HasSuffix(file, ".md") {
			out = append(out, filepath.Join(dir, filepath.FromSlash(file)))
		}
	}
	return out
}

func templateNames(t *testing.T) []string {
	entries, err := os.ReadDir(filepath.Join(skillsDir(t), "dsh-doc", "templates"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

var referencePattern = regexp.MustCompile("`((?:references|templates)/[^`]+)`")

func TestEmbeddedFilesMatchPublishedPackage(t *testing.T) {
	published := filepath.Join("..", "..", "..", "frontend", "node_modules", "@deepseek-ai", "dsh-agent-preset")
	if _, err := os.Stat(filepath.Join(published, "package.json")); err != nil {
		t.Skipf("frontend/node_modules not installed: %v", err)
	}
	want := map[string]bool{"package.json": true, "LICENSE": true}
	for _, file := range walkFiles(t, filepath.Join(published, "skills")) {
		want["skills/"+file] = true
	}
	got := map[string]bool{}
	err := fs.WalkDir(agentpreset.PackageFiles(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			got[name] = true
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range want {
		if !got[name] {
			t.Errorf("%s is published but not embedded", name)
			continue
		}
		embedded, _ := fs.ReadFile(agentpreset.PackageFiles(), name)
		if !bytes.Equal(embedded, []byte(readText(t, filepath.Join(published, filepath.FromSlash(name))))) {
			t.Errorf("%s differs from the published @deepseek-ai/dsh-agent-preset artifact", name)
		}
	}
	for name := range got {
		if !want[name] {
			t.Errorf("%s is embedded but not published", name)
		}
	}
}

func TestLoaderResolvesThePackageToItsMaterializedFiles(t *testing.T) {
	root, err := agentpreset.PackageRoot()
	if err != nil {
		t.Fatal(err)
	}
	env := loader.DefaultEnv()
	env.BaseURL = "file:///nowhere/"
	value, err := loader.Evaluate(&env, "process.getBuiltinModule('node:path').join(process.getBuiltinModule('node:path').dirname(process.getBuiltinModule('node:module').createRequire(baseUrl).resolve('@deepseek-ai/dsh-agent-preset/package.json')), 'skills')")
	if err != nil {
		t.Fatal(err)
	}
	if value != filepath.Join(root, "skills") {
		t.Fatalf("resolved %v, want %s", value, filepath.Join(root, "skills"))
	}
	var manifest struct{ Name, Version string }
	if err := json.Unmarshal([]byte(readText(t, filepath.Join(root, "package.json"))), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != agentpreset.PackageName || manifest.Version != agentpreset.PackageVersion {
		t.Fatalf("materialized package.json = %+v", manifest)
	}
	if _, err := loader.ResolveRegisteredPackage("@deepseek-ai/dsh-agent-preset/missing.json", ""); err == nil || err.Error() != "Cannot find module '@deepseek-ai/dsh-agent-preset/missing.json'" {
		t.Fatalf("missing file: %v", err)
	}
	if _, err := loader.ResolveRegisteredPackage("@deepseek-ai/dsh-not-shipped/package.json", ""); err == nil {
		t.Fatal("an unregistered package resolved")
	}
}

func loadRoot(t *testing.T, root string) *skill.SkillRegistry {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	if _, err := ctx.Plugin(skill.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := ctx.Plugin(skillfilesystem.Plugin{}, map[string]any{"includeDefaultRoots": false, "watch": false, "customSkillDirs": []any{root}})
	if err == nil {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(ctx, skill.Key)
	return registry
}

func TestIsTheOnlySkillThePackageSkillRootExposes(t *testing.T) {
	registry := loadRoot(t, skillsDir(t))
	list, err := registry.List(skill.SkillViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "dsh-doc" {
		t.Fatalf("skills = %+v", list)
	}
	definition, err := registry.Get("dsh-doc", skill.SkillViewOptions{})
	if err != nil || definition == nil {
		t.Fatalf("get: %v %v", definition, err)
	}
	if definition.Content != strings.TrimSpace(body(t)) {
		t.Fatal("dsh-doc content is not the SKILL.md body")
	}
}

func TestRendersBelowThePrunerThresholdAndListsExactlyTheFilesItShips(t *testing.T) {
	dir := filepath.Join(skillsDir(t), "dsh-doc")
	rendered := skill.RenderSkillContent("dsh-doc", "filesystem", &skill.SkillResourceBase{Kind: "directory", Path: dir}, body(t))
	if n := utf8.RuneCountInString(rendered); n >= prunerThresholdChars {
		t.Fatalf("rendered skill has %d code points", n)
	}
	referenced := map[string]bool{}
	for _, match := range referencePattern.FindAllStringSubmatch(body(t), -1) {
		referenced[match[1]] = true
	}
	localeFile := regexp.MustCompile(`(templates/[^/]+/locale)/[^/]+$`)
	shipped := map[string]bool{}
	for _, file := range walkFiles(t, dir) {
		if file != "SKILL.md" {
			shipped[localeFile.ReplaceAllString(file, "$1")] = true
		}
	}
	if got, want := sortedKeys(referenced), sortedKeys(shipped); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("referenced %v\nshipped %v", got, want)
	}
}

func sortedKeys(set map[string]bool) []string {
	var out []string
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

type templateManifest struct {
	Icon    *string           `json:"icon"`
	Exports map[string]string `json:"exports"`
	Files   []string          `json:"files"`
	Dsh     struct {
		Bundle struct {
			Patch string `json:"patch"`
		} `json:"bundle"`
	} `json:"dsh"`
}

func readManifest(t *testing.T, dir string) (templateManifest, map[string]any) {
	t.Helper()
	text := readText(t, filepath.Join(dir, "package.json"))
	var manifest templateManifest
	var raw map[string]any
	if err := json.Unmarshal([]byte(text), &manifest); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		t.Fatal(err)
	}
	return manifest, raw
}

func TestShipsTemplatesWhoseManifestPatchAndJavaScriptParse(t *testing.T) {
	node, nodeErr := exec.LookPath("node")
	for _, name := range templateNames(t) {
		dir := filepath.Join(skillsDir(t), "dsh-doc", "templates", name)
		manifest, _ := readManifest(t, dir)
		patch, err := include.ParseEntryYAML(readText(t, filepath.Join(dir, manifest.Dsh.Bundle.Patch)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, ok := patch.([]any); !ok {
			t.Fatalf("%s: patch is %T", name, patch)
		}
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".js") {
				continue
			}
			if nodeErr != nil {
				t.Logf("node not on PATH; %s/%s not syntax-checked", name, entry.Name())
				continue
			}
			if out, err := exec.Command(node, "--check", filepath.Join(dir, entry.Name())).CombinedOutput(); err != nil {
				t.Fatalf("%s/%s: %v\n%s", name, entry.Name(), err, out)
			}
		}
	}
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func TestShipsDiscoverableExportedPackagedDisplayResourcesWithEveryTemplate(t *testing.T) {
	text := body(t)
	nonBlank := regexp.MustCompile(`\S`)
	detailPath := regexp.MustCompile(`^[^/]+/.+\.md$`)
	for _, name := range templateNames(t) {
		dir := filepath.Join(skillsDir(t), "dsh-doc", "templates", name)
		manifest, raw := readManifest(t, dir)
		if _, ok := raw["icon"]; ok {
			t.Errorf("%s: manifest has an icon field", name)
		}
		if !contains(manifest.Files, "docs") {
			t.Errorf("%s: files lack docs", name)
		}
		runtimeFiles := []string{manifest.Dsh.Bundle.Patch}
		for _, key := range []string{".", "./client"} {
			if file, ok := manifest.Exports[key]; ok {
				runtimeFiles = append(runtimeFiles, file)
			}
		}
		for _, file := range runtimeFiles {
			if file = strings.TrimPrefix(file, "./"); !contains(manifest.Files, file) {
				t.Errorf("%s: files lack %s", name, file)
			}
		}
		if manifest.Exports["./locale/*.json"] != "./locale/*.json" || manifest.Exports["./icon"] != "./icon.svg" {
			t.Errorf("%s: exports = %v", name, manifest.Exports)
		}
		localeEntries, _ := os.ReadDir(filepath.Join(dir, "locale"))
		var locales []string
		for _, entry := range localeEntries {
			locales = append(locales, "locale/"+entry.Name())
		}
		if !contains(locales, "locale/en.json") {
			t.Fatalf("%s: no English locale", name)
		}
		readMeta := func(file string) map[string]string {
			var locale struct{ Meta map[string]string }
			if err := json.Unmarshal([]byte(readText(t, filepath.Join(dir, file))), &locale); err != nil {
				t.Fatal(err)
			}
			return locale.Meta
		}
		english := readMeta("locale/en.json")
		var details []string
		for _, file := range locales {
			meta := readMeta(file)
			if strings.Join(sortedKeys(boolSet(meta)), ",") != strings.Join(sortedKeys(boolSet(english)), ",") {
				t.Errorf("%s %s: meta keys differ from English", name, file)
			}
			if !nonBlank.MatchString(meta["title"]) || !nonBlank.MatchString(meta["description"]) || !detailPath.MatchString(meta["detail"]) {
				t.Errorf("%s %s: meta = %v", name, file, meta)
			}
			details = append(details, meta["detail"])
		}
		resources := map[string]bool{manifest.Dsh.Bundle.Patch: true}
		for _, file := range manifest.Exports {
			if !strings.Contains(file, "*") {
				resources[file] = true
			}
		}
		for _, file := range append(locales, details...) {
			resources[file] = true
		}
		for resource := range resources {
			file := strings.TrimPrefix(resource, "./")
			named := file
			if strings.HasPrefix(file, "locale/") {
				named = "locale"
			}
			if !strings.Contains(text, "`templates/"+name+"/"+named+"`") {
				t.Errorf("SKILL.md does not name templates/%s/%s", name, named)
			}
			if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(file))); err != nil || !info.Mode().IsRegular() {
				t.Errorf("%s: %s is not a file", name, file)
			}
		}
	}
}

func boolSet(m map[string]string) map[string]bool {
	out := map[string]bool{}
	for key := range m {
		out[key] = true
	}
	return out
}

// svgElement is a parsed SVG document element tree.
type svgElement struct {
	XMLName  xml.Name
	Attrs    []xml.Attr   `xml:",any,attr"`
	Children []svgElement `xml:",any"`
}

func parseSVG(t *testing.T, data []byte, label string) svgElement {
	t.Helper()
	var root svgElement
	decoder := xml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&root); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		switch token := token.(type) {
		case xml.Comment, xml.ProcInst:
		case xml.CharData:
			if len(bytes.TrimSpace(token)) != 0 {
				t.Fatalf("%s: text after the root element", label)
			}
		default:
			t.Fatalf("%s: content after the root element", label)
		}
	}
	if root.XMLName.Local != "svg" {
		t.Fatalf("%s: root is %s", label, root.XMLName.Local)
	}
	return root
}

func (e svgElement) attr(name string) string {
	for _, attr := range e.Attrs {
		if attr.Name.Space == "" && attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func (e svgElement) walk(visit func(svgElement)) {
	visit(e)
	for _, child := range e.Children {
		child.walk(visit)
	}
}

func TestUsesA36UnitCanvasForEachTemplateIcon(t *testing.T) {
	for _, name := range templateNames(t) {
		data, err := os.ReadFile(filepath.Join(skillsDir(t), "dsh-doc", "templates", name, "icon.svg"))
		if err != nil {
			t.Fatal(err)
		}
		svg := parseSVG(t, data, name)
		if svg.attr("width") != "36" || svg.attr("height") != "36" || svg.attr("viewBox") != "0 0 36 36" {
			t.Errorf("%s: icon canvas %q×%q %q", name, svg.attr("width"), svg.attr("height"), svg.attr("viewBox"))
		}
	}
}

func TestShowsOnePackagedSVGInEachTemplateDetailDocument(t *testing.T) {
	markdown := regexp.MustCompile(`^!\[[^\]\r\n]+\]\(preview\.svg\)\n$`)
	forbidden := map[string]bool{"script": true, "style": true, "text": true, "foreignObject": true, "image": true, "animate": true, "animateTransform": true}
	unsafeAttr := regexp.MustCompile(`(?i)^on|href$`)
	for _, name := range templateNames(t) {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(skillsDir(t), "dsh-doc", "templates", name)
			files := plugindetail.LocalFiles(dir, "1.0.0")
			var english struct{ Meta struct{ Detail string } }
			if err := json.Unmarshal([]byte(readText(t, filepath.Join(dir, "locale", "en.json"))), &english); err != nil {
				t.Fatal(err)
			}
			entries, _ := os.ReadDir(filepath.Join(dir, "locale"))
			for _, entry := range entries {
				chain, err := plugindetail.LanguageChain(strings.TrimSuffix(entry.Name(), ".json"))
				if err != nil {
					t.Fatal(err)
				}
				document, err := plugindetail.ReadPackageDocument(context.Background(), files, "", chain, testDocumentMaxBytes)
				if err != nil || document == nil {
					t.Fatalf("%s: %v %v", entry.Name(), document, err)
				}
				if document.Origin != "locale" || document.Path != english.Meta.Detail || !markdown.MatchString(document.Markdown) {
					t.Fatalf("%s: document = %+v", entry.Name(), document)
				}
			}
			image := plugindetail.ResolveDetailImage(english.Meta.Detail, "preview.svg")
			if image == nil || image.Path != "docs/preview.svg" || image.MediaType != "image/svg+xml" {
				t.Fatalf("image = %+v", image)
			}
			data, ok, err := files.Read(context.Background(), image.Path, testDocumentMaxBytes)
			if err != nil || !ok {
				t.Fatalf("read preview: %v %v", ok, err)
			}
			svg := parseSVG(t, data, "preview.svg")
			if svg.attr("width") != "640" || svg.attr("height") != "300" || svg.attr("viewBox") != "0 0 640 300" {
				t.Fatalf("preview canvas %q×%q %q", svg.attr("width"), svg.attr("height"), svg.attr("viewBox"))
			}
			first := true
			svg.walk(func(node svgElement) {
				if !first && forbidden[node.XMLName.Local] {
					t.Errorf("preview has a <%s>", node.XMLName.Local)
				}
				first = false
				for _, attr := range node.Attrs {
					if unsafeAttr.MatchString(attr.Name.Local) {
						t.Errorf("<%s> has %s", node.XMLName.Local, attr.Name.Local)
					}
				}
			})
		})
	}
}

func TestNamesOnlyShippedFilesAndNoRetiredSkill(t *testing.T) {
	dir := filepath.Join(skillsDir(t), "dsh-doc")
	retired := regexp.MustCompile(`cordis-plugin-development|editing-cordis-compositions|cordis-composition-reference|agent-experience`)
	for _, file := range markdownFiles(t, dir) {
		text := readText(t, file)
		for _, match := range referencePattern.FindAllStringSubmatch(text, -1) {
			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(match[1]))); err != nil {
				t.Errorf("%s: %s", file, match[1])
			}
		}
		if retired.MatchString(text) {
			t.Errorf("%s names a retired skill", file)
		}
	}
}

func TestDocumentsShellCommandsThatLocateAPackageAndListUpgradeIndexSections(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the POSIX example runs through bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH")
	}
	install, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pkg := filepath.Join(install, "node_modules", "@deepseek-ai", "dsh-tool-bash")
	write(filepath.Join(pkg, "package.json"), "{\"name\":\"@deepseek-ai/dsh-tool-bash\"}\n")
	write(filepath.Join(install, "docs", "upgrade-guide", "README.md"), "# Upgrade guides\r\n\r\n## v2.0.0\r\n\r\n| row |\n## v1.0.0\n")
	cwd := filepath.Join(install, "unrelated-workspace")
	write(filepath.Join(cwd, "node_modules", "@deepseek-ai", "dsh-tool-bash", "package.json"), "{\"name\":\"@deepseek-ai/dsh-tool-bash\"}\n")
	write(filepath.Join(pkg, "README.md"), "# Installed package\n")
	write(filepath.Join(pkg, "src", "index.ts"), "export const installed = true\n")
	command := regexp.MustCompile("```sh\\n\\s*(.+)\\n\\s*```")
	run := func(file string) string {
		match := command.FindStringSubmatch(readText(t, filepath.Join(skillsDir(t), "dsh-doc", "references", file)))
		if match == nil {
			t.Fatalf("%s has no sh block", file)
		}
		cmd := exec.Command(bash, "-c", match[1])
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), "DSH_PROFILE=web", "DSH_INSTALL_DIR="+install, "DSH_NODE_EXECUTABLE="+node)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		return string(out)
	}
	located := strings.TrimSpace(run("locate-docs.md"))
	if located != pkg {
		t.Fatalf("located %s, want %s", located, pkg)
	}
	if readText(t, filepath.Join(located, "README.md")) != "# Installed package\n" || readText(t, filepath.Join(located, "src", "index.ts")) != "export const installed = true\n" {
		t.Fatal("located the wrong package")
	}
	if got := run("upgrading.md"); got != "3 ## v2.0.0\n6 ## v1.0.0\n" {
		t.Fatalf("upgrade index = %q", got)
	}
}

func TestNeverForbidsReadingSourcesOrRoutesSkillFilesThroughTheShell(t *testing.T) {
	forbid := regexp.MustCompile(`(?i)do not read (DSH |package |DSH package )?sources`)
	shell := regexp.MustCompile("`(cat|cp|ls) ")
	for _, file := range markdownFiles(t, filepath.Join(skillsDir(t), "dsh-doc")) {
		text := readText(t, file)
		if forbid.MatchString(text) || shell.MatchString(text) {
			t.Errorf("%s forbids reading sources or routes files through the shell", file)
		}
	}
}
