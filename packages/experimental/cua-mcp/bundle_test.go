// Port of DSH packages/experimental/cua-mcp/tests/bundle.spec.ts: the
// bundle's manifest and patch, a standalone profile composed from one insert
// over the empty root. The patch is parsed by the Go include parser and its
// `!!js` values are evaluated by the production Loader evaluator.

package cuamcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/include"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"
)

type bundleManifest struct {
	Name          string `json:"name"`
	PublishConfig struct {
		Access string `json:"access"`
	} `json:"publishConfig"`
	Icon    string                     `json:"icon"`
	Exports map[string]json.RawMessage `json:"exports"`
	Dsh     struct {
		Bundle map[string]any `json:"bundle"`
	} `json:"dsh"`
	Dependencies         map[string]string `json:"dependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	// optionalOrder keeps the declaration order of optionalDependencies.
	optionalOrder []string
}

func readManifest(t *testing.T) bundleManifest {
	t.Helper()
	raw, err := os.ReadFile("package.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest bundleManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	var ordered struct {
		OptionalDependencies json.RawMessage `json:"optionalDependencies"`
	}
	if err := json.Unmarshal(raw, &ordered); err != nil {
		t.Fatal(err)
	}
	object, ok := parseOrderedObject(ordered.OptionalDependencies)
	if !ok {
		t.Fatal("optionalDependencies is not an object")
	}
	manifest.optionalOrder = object.keys
	return manifest
}

// patchLayers parses the bundle patch.
func patchLayers(t *testing.T) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile("cordis.patch.yml")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := include.ParseEntryYAML(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	list, ok := cordisloader.AsSlice(parsed)
	if !ok {
		t.Fatalf("patch = %#v", parsed)
	}
	layers := []map[string]any{}
	for _, item := range list {
		layer, ok := cordisloader.AsMap(item)
		if !ok {
			t.Fatalf("layer = %#v", item)
		}
		layers = append(layers, layer)
	}
	return layers
}

func insertedRows(t *testing.T) []map[string]any {
	t.Helper()
	rows := []map[string]any{}
	for _, layer := range patchLayers(t) {
		inserts, _ := cordisloader.AsSlice(layer["insert"])
		for _, insert := range inserts {
			row, ok := cordisloader.AsMap(insert)
			if !ok {
				t.Fatalf("row = %#v", insert)
			}
			rows = append(rows, row)
		}
	}
	return rows
}

func patchRow(t *testing.T, id string) map[string]any {
	t.Helper()
	for _, row := range insertedRows(t) {
		if row["id"] == id {
			return row
		}
	}
	t.Fatalf("no row %s", id)
	return nil
}

func rowConfig(t *testing.T, id string) map[string]any {
	t.Helper()
	config, ok := cordisloader.AsMap(patchRow(t, id)["config"])
	if !ok {
		t.Fatalf("row %s has no config", id)
	}
	return config
}

// asJSON compares parsed YAML values independent of their Go number types.
func asJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// evalEnv is a Loader environment with the given process facts.
func evalEnv(env map[string]string, platform string) *cordisloader.Env {
	result := cordisloader.DefaultEnv()
	result.LookupEnv = func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	}
	result.Cwd = func() (string, error) { return "/", nil }
	if platform != "" {
		result.Platform = platform
	}
	result.HomePath = func(segments ...string) (string, error) {
		return strings.Join(append([]string{"/home/me/.dsh"}, segments...), "/"), nil
	}
	return &result
}

func interpolate(t *testing.T, env *cordisloader.Env, value any) any {
	t.Helper()
	result, err := cordisloader.Interpolate(env, value)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestBundlePublishesAnUnprefixedExperimentalBundleWhosePatchIsItsOnlyDeclarationWithBothNativeProvidersOptional(t *testing.T) {
	manifest := readManifest(t)
	if manifest.Name != "@deepseek-ai/dsh-cua-mcp" || manifest.PublishConfig.Access != "public" || manifest.Icon != "./icon.svg" {
		t.Fatalf("manifest %+v", manifest)
	}
	if _, ok := manifest.Exports["./locale/*.json"]; !ok {
		t.Fatal("no locale export")
	}
	if !reflect.DeepEqual(manifest.Dsh.Bundle, map[string]any{"patch": "./cordis.patch.yml"}) {
		t.Fatalf("bundle %v", manifest.Dsh.Bundle)
	}
	if !reflect.DeepEqual(manifest.optionalOrder, []string{"@deepseek-ai/dsh-cua-macos", "@deepseek-ai/dsh-cua-windows"}) {
		t.Fatalf("optional %v", manifest.optionalOrder)
	}
	// DSH also lists the eight locale/*.json files; locale catalogs are not
	// carried by Go packages (see PARITY.md).
}

func TestBundleComposesTheStandaloneProfileFromOneInsertWithoutModelAdaptersPromptToolsOrTelemetry(t *testing.T) {
	layers := patchLayers(t)
	if len(layers) != 1 || len(layers[0]) != 1 || layers[0]["insert"] == nil {
		t.Fatalf("layers %v", layers)
	}
	rows := insertedRows(t)
	ids, names := []string{}, []string{}
	for _, row := range rows {
		ids = append(ids, row["id"].(string))
		names = append(names, row["name"].(string))
	}
	want := []string{
		"session", "session-persistence-jsonl", "session-projection", "attachment-local", "working-directory",
		"storage", "storage-json", "storage-domain",
		"subprocess", "sandbox", "sandbox-policy", "approval", "fs-sandbox",
		"tools", "tool-registry-native", "system-prompt", "user-questions", "llm", "agent", "agent-loop",
		"cua-mcp-presets", "cua-mcp-preset", "cua-mcp-computer-use", "cua-mcp-provider", "cua-mcp-provider-windows", "cua-mcp",
	}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids %v", ids)
	}
	// The llm hub carries no adapter row, so no model request can leave this
	// profile.
	modelFacing := regexp.MustCompile(`llm|telemetry|otel|web|subagent|compaction|skill|plugin-manager`)
	matched := []string{}
	for _, name := range names {
		if modelFacing.MatchString(name) {
			matched = append(matched, name)
		}
	}
	if !reflect.DeepEqual(matched, []string{"@deepseek-ai/dsh-llm"}) {
		t.Fatalf("model-facing rows %v", matched)
	}
	for id, config := range map[string]string{
		"agent-loop": `{"agents":[]}`, "cua-mcp-presets": `{"default":"cua-mcp"}`, "cua-mcp-preset": `{"id":"cua-mcp","plugins":[]}`,
	} {
		if got := asJSON(t, rowConfig(t, id)); got != config {
			t.Fatalf("%s config %s", id, got)
		}
	}
	manifest := readManifest(t)
	for _, name := range names {
		if name == manifest.Name {
			continue
		}
		_, dependency := manifest.Dependencies[name]
		_, optional := manifest.OptionalDependencies[name]
		if !dependency && !optional {
			t.Fatalf("%s is not a dependency", name)
		}
	}
}

func TestBundlePinsTheFileEffectBoundaryOfEveryShippedCLIModeForProgramProcesses(t *testing.T) {
	policy, approval := rowConfig(t, "sandbox-policy"), rowConfig(t, "approval")
	none := evalEnv(map[string]string{}, "")
	danger := evalEnv(map[string]string{"DSH_PERMISSION_MODE": "danger-full-access"}, "")
	for _, c := range []struct {
		env   *cordisloader.Env
		value any
		want  string
	}{
		{none, policy["mode"], "workspace-write"}, {danger, policy["mode"], "danger-full-access"},
		{none, approval["policy"], "ask"}, {danger, approval["policy"], "never"},
	} {
		if got := interpolate(t, c.env, c.value); got != c.want {
			t.Fatalf("got %v want %s", got, c.want)
		}
	}
}

func TestBundleKeepsProgramsInAWorkspaceInsideTheHarnessHomeUnlessDSHCUAWORKSPACENamesAnotherDirectory(t *testing.T) {
	// The directory the client launched the server from is never the
	// workspace.
	launched := evalEnv(map[string]string{}, "")
	pinned := evalEnv(map[string]string{"DSH_CUA_WORKSPACE": "/projects/desk"}, "")
	// The frontend row sets the Agent's working directory, which is a
	// program's workspace-write root; the policy row's root is the fallback
	// for calls without a Session, so both rows resolve the same directory.
	for _, value := range []any{rowConfig(t, "cua-mcp")["workspace"], rowConfig(t, "sandbox-policy")["workspaceRoot"]} {
		if got := interpolate(t, launched, value); got != "/home/me/.dsh/cua-mcp/workspace" {
			t.Fatalf("launched %v", got)
		}
		if got := interpolate(t, pinned, value); got != "/projects/desk" {
			t.Fatalf("pinned %v", got)
		}
	}
}

func TestBundleMountsOneNativeProviderPerHostEachWithAFixedScreenshotTargetAndThePTCRawToolPreset(t *testing.T) {
	providers := map[string]map[string]any{"darwin": patchRow(t, "cua-mcp-provider"), "win32": patchRow(t, "cua-mcp-provider-windows")}
	if providers["darwin"]["name"] != "@deepseek-ai/dsh-cua-macos" || providers["win32"]["name"] != "@deepseek-ai/dsh-cua-windows" {
		t.Fatalf("providers %v", providers)
	}
	for host, provider := range providers {
		if got := asJSON(t, provider["config"]); got != `{"agentPreset":"ptc","screenshotTarget":{"longEdge":2048,"maxBytes":2097152}}` {
			t.Fatalf("%s config %s", host, got)
		}
		// Each row loads on its own Host only: elsewhere its optional
		// provider package can be absent.
		for _, platform := range []string{"darwin", "linux", "win32"} {
			disabled := interpolate(t, evalEnv(nil, platform), provider["disabled"]) == true
			if disabled != (platform != host) {
				t.Fatalf("%s disabled=%v on %s", host, disabled, platform)
			}
		}
	}
}

func TestBundleMapsDSHCUACONSENTOntoTheFrontendConsentAndDefaultsToElicitation(t *testing.T) {
	consent := rowConfig(t, "cua-mcp")["consent"]
	if got := interpolate(t, evalEnv(map[string]string{}, ""), consent); got != "elicit" {
		t.Fatalf("default %v", got)
	}
	if got := interpolate(t, evalEnv(map[string]string{"DSH_CUA_CONSENT": "allow"}, ""), consent); got != "allow" {
		t.Fatalf("allow %v", got)
	}
}

// TestBundleFilesMatchThePublishedPackage pins the copied manifest and patch
// to the npm package when the published DSH packages are installed.
func TestBundleFilesMatchThePublishedPackage(t *testing.T) {
	dir := publishedPackageDir()
	if dir == "" {
		t.Skip("published DSH packages are not installed")
	}
	for _, name := range []string{"package.json", "cordis.patch.yml"} {
		published, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		local, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if string(published) != string(local) {
			t.Fatalf("%s differs from the published package", name)
		}
	}
}

// publishedPackageDir finds the installed npm package in the nearest
// `frontend/node_modules` of the repository or an enclosing checkout (a
// worktree lives inside its main checkout).
func publishedPackageDir() string {
	_, file, _, _ := runtime.Caller(0)
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		candidate := filepath.Join(dir, "frontend", "node_modules", "@deepseek-ai", "dsh-cua-mcp")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
		if filepath.Dir(dir) == dir {
			return ""
		}
	}
}
