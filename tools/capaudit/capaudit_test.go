// Tests for the capability audit: one minimal pair of packages (DSH TypeScript
// and Go) that exercises every face, plus the shapes that must NOT be counted
// (HTTP header `.set`, stream `.on('close')`, a loop-built tool table) so the
// extractors cannot silently drift into over-reporting.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const dshIndexTS = `
import z from '@deepseek-ai/schemastery'

declare module '@deepseek-ai/cordis' {
  interface Context { demo: DemoService }
}

export const name = 'demo'
export const inject = ['tools']
export interface Config { alpha: string }
export const Config: z<Config> = z.object({
  alpha: z.string(),
  nested: z.object({ beta: z.string() }),
})
export class DemoService {}
export type OnlyAType = string
export * from './extra.js'

export function apply(ctx: Context): void {
  ctx.emit('demo/changed')
  ctx.on('demo/pre-step', () => {})
  ctx.waterfall('demo/resolve', () => {})
  ctx.tools.register(defineTool({ name: 'demo_tool', description: 'd', parameters: {} }))
  ctx.commands.register({ name: 'demo', description: 'demo command' })
  // Not capabilities: HTTP headers and stream events.
  header.set('content-type', 'text/plain')
  socket.on('close', () => {})
  ctx.tools.register(buildTool(1))
}
`

const dshExtraTS = `
export const extraValue = 1
`

const dshPackageJSON = `{
  "name": "@deepseek-ai/dsh-demo",
  "exports": {
    ".": "./lib/index.js",
    "./package.json": "./package.json",
    "./client": "./lib/client.js",
    "./extra": "./lib/extra.js"
  }
}`

const dshPatchYML = `- insert:
    - id: demo
      name: '@deepseek-ai/dsh-demo'
`

const goPackageGo = `package demo

import (
	cordis "github.com/zeokeel/zeokeel-kernel"
	registry "github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package name.
const PackageName = "@deepseek-ai/dsh-demo"

// ServiceName is the Cordis service name.
const ServiceName = "demo"

var Key = cordis.NewServiceKey[DemoService](ServiceName)

// EventChanged is the demo/changed event.
const EventChanged = "demo/changed"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}
`

const goIndexGo = `package demo

import (
	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

type DemoService struct{}

type Config struct {
	// Alpha is a field.
	Alpha string ` + "`json:\"alpha\"`" + `
}

var ConfigSchema = schemastery.Object(
	schemastery.Field("alpha", schemastery.String()),
	schemastery.Field("nested", schemastery.Object(
		schemastery.Field("beta", schemastery.String()),
	)),
)

func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if _, err := ctx.Provide(Key, &DemoService{}); err != nil {
		return err
	}
	ctx.Emit(EventChanged)
	if _, err := ctx.On("demo/pre-step", func([]cordis.Value) cordis.EventResult { return cordis.Unchanged() }); err != nil {
		return err
	}
	if _, err := ctx.Waterfall("demo/resolve", nil, func([]cordis.Value) cordis.Value { return nil }); err != nil {
		return err
	}
	gateway.Unary("demo", "run", nil)
	commands.Register(ctx, commands.CommandDefinition{Name: "demo"})
	tools.DefineTool[Args, Value](tools.DefineToolOptions[Args, Value]{Name: demoToolName})
	return nil
}

const demoToolName = "demo_tool"
`

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture builds a minimal DSH tree and a minimal Go tree, then returns the
// scan results for the one package they share.
func fixture(t *testing.T) *pkgResult {
	return fixtureWith(t, "", "")
}

// fixtureWith appends extra source to each side before scanning.
func fixtureWith(t *testing.T, extraTS, extraGo string) *pkgResult {
	t.Helper()
	base := t.TempDir()
	dsh := filepath.Join(base, "dsh")
	repo := filepath.Join(base, "repo")
	pkgDir := filepath.Join(dsh, "packages", "demo", "demo")
	writeFile(t, filepath.Join(pkgDir, "package.json"), dshPackageJSON)
	writeFile(t, filepath.Join(pkgDir, "src", "index.ts"), dshIndexTS+extraTS)
	writeFile(t, filepath.Join(pkgDir, "src", "extra.ts"), dshExtraTS)
	writeFile(t, filepath.Join(dsh, "packages", "bundle", "base", "cordis.patch.yml"), dshPatchYML)
	writeFile(t, filepath.Join(repo, "packages", "demo", "demo", "package.go"), goPackageGo)
	writeFile(t, filepath.Join(repo, "packages", "demo", "demo", "index.go"), goIndexGo+extraGo)

	prevRepo, prevDSH := repoRoot, dshRoot
	t.Cleanup(func() { repoRoot, dshRoot = prevRepo, prevDSH })
	repoRoot, dshRoot = repo, dsh

	inventory, err := readDSHInventory(dsh)
	if err != nil {
		t.Fatal(err)
	}
	goPkgs, _ := scanGoTree(repo)
	results, _ := auditPackages(inventory, goPkgs, parityStatus(repo), filepath.Join("frontend", "node_modules", "@deepseek-ai"))
	var found *pkgResult
	for _, r := range results {
		if r.DSHName == "@deepseek-ai/dsh-demo" {
			found = r
		}
	}
	if found == nil {
		t.Fatalf("package not audited: %d results", len(results))
	}
	return found
}

func TestTSFaces(t *testing.T) {
	r := fixture(t)
	// Every face the fixture declares on the DSH side.
	wantDSH := map[string][]string{
		"entry":   {"@deepseek-ai/dsh-demo"},
		"subpath": {"@deepseek-ai/dsh-demo", "@deepseek-ai/dsh-demo/extra"},
		"service": {"demo"},
		"event":   {"demo/changed", "demo/pre-step", "demo/resolve"},
		"tool":    {"demo_tool"},
		"config":  {"alpha", "nested"},
		"command": {"demo"},
	}
	for face, want := range wantDSH {
		got := r.DSH.Faces[face]
		for _, name := range want {
			if _, ok := got[name]; !ok {
				t.Errorf("DSH %s missing %q (got %v)", face, name, keys(got))
			}
		}
	}
	// Symbols: runtime exports and type-only exports are separated.
	for _, name := range []string{"name", "inject", "Config", "DemoService", "apply", "extraValue"} {
		if _, ok := r.DSH.Faces["export"][name]; !ok {
			t.Errorf("DSH export missing runtime symbol %q (got %v)", name, keys(r.DSH.Faces["export"]))
		}
	}
	if _, ok := r.DSH.Faces["export-type"]["OnlyAType"]; !ok {
		t.Errorf("type-only export not reported on the export-type face (got %v)", keys(r.DSH.Faces["export-type"]))
	}
	if _, ok := r.DSH.Faces["export"]["OnlyAType"]; ok {
		t.Errorf("type-only export counted as a runtime symbol")
	}
	// Not capabilities: header.set / socket.on('close') must not appear.
	if _, ok := r.DSH.Faces["service"]["content-type"]; ok {
		t.Errorf("HTTP header set counted as a service")
	}
	if _, ok := r.DSH.Faces["event"]["close"]; ok {
		t.Errorf("stream .on('close') counted as an event")
	}
	// A registration the scanner cannot read is reported, never guessed.
	var unresolvedTool bool
	for _, u := range r.DSH.Unresolved {
		if u.Face == "tool" {
			unresolvedTool = true
		}
	}
	if !unresolvedTool {
		t.Errorf("loop-built tool registration was not reported as unresolved")
	}
}

func TestGoFaces(t *testing.T) {
	r := fixture(t)
	wantGo := map[string][]string{
		"entry":   {"@deepseek-ai/dsh-demo"},
		"service": {"demo"},
		"event":   {"demo/changed", "demo/pre-step"},
		"remote":  {"demo/run"},
		"tool":    {"demo_tool"},
		"config":  {"alpha"},
	}
	for face, want := range wantGo {
		got := r.Go.Faces[face]
		for _, name := range want {
			if _, ok := got[name]; !ok {
				t.Errorf("Go %s missing %q (got %v)", face, name, keys(got))
			}
		}
	}
	// Config must list only top-level fields, never nested ones.
	if _, ok := r.Go.Faces["config"]["beta"]; ok {
		t.Errorf("nested schema field leaked into the top-level config face")
	}
}

func TestGateAndUncertainty(t *testing.T) {
	r := fixture(t)
	// The fixture is deliberately mismatched: subpath `extra` has no Go row,
	// so the non-gated subpath face reports it while the gate stays green.
	if len(r.Missing) != 0 {
		t.Errorf("unexpected gated gap: %v", r.Missing)
	}
	if len(r.Diffs["subpath"].DSHOnly) == 0 {
		t.Errorf("expected the non-gated subpath face to report the missing entry")
	}
}

// TestUncertaintyNotAGap: a DSH tool that the Go side builds in a loop cannot
// be matched statically, so it must be reported as undecided — not as a gap.
func TestUncertaintyNotAGap(t *testing.T) {
	r := fixtureWith(t,
		`
export function applyMore(ctx: Context): void {
  ctx.tools.register(defineTool({ name: 'loop_tool', description: 'd', parameters: {} }))
}
`,
		`
func registerLoopTools(ctx cordis.Context, names []string) {
	for _, name := range names {
		_, _ = ctx.Require(tools.Key)
		_ = tools.ToolDefinition{ToolSchema: llm.ToolSchema{Name: name}}
	}
}
`)
	if _, ok := r.DSH.Faces["tool"]["loop_tool"]; !ok {
		t.Fatalf("fixture did not declare the DSH tool")
	}
	if len(r.Missing) != 0 {
		t.Errorf("loop-built Go tool registry should not be called a gap, got %v", r.Missing)
	}
	if len(r.Uncertain["tool"]) == 0 {
		t.Errorf("expected the tool face to be reported as undecided")
	}
}

func keys(m map[string]cite) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestNonServiceDeclarationsLeaveTheServiceFace: DSH's own catalog exemption
// table marks a `Context` member as "not a service" when it is a launcher value
// or a per-call accessor. Such a key must leave the `service` face on both sides
// and be reported with DSH's reason — not counted as a gap, and not silently
// dropped.
func TestNonServiceDeclarationsLeaveTheServiceFace(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "scripts", "gen-cordis-catalog.ts"), `
export const SERVICE_WALK_EXEMPTIONS: Record<string, string> = {
  invocation: 'not a service: per-call accessor (RemoteInvocation | undefined) — packages/api/gateway/README.md owns the contract',
  launcherSessionQueryPath: 'not a service: launcher-provided boot-context value — packages/session-query/session-query-sqlite/README.md owns this launcher contract',
  clientThing: 'client-side interface-typed browser service — packages/client/ui-x/README.md owns the API',
}
`)
	decls := readNonServiceDeclarations(root)
	if len(decls) != 2 {
		t.Fatalf("declarations %v", decls)
	}
	if decls["invocation"] == "" || decls["launcherSessionQueryPath"] == "" {
		t.Fatalf("declarations %v", decls)
	}
	res := &pkgResult{Dir: "packages/demo/demo", DSH: newCapSets(), Go: newCapSets()}
	res.DSH.add("service", "invocation", cite{File: "packages/demo/demo/src/index.ts", Line: 3})
	res.DSH.add("service", "launcherSessionQueryPath", cite{File: "packages/demo/demo/src/index.ts", Line: 4})
	res.DSH.add("service", "clientThing", cite{File: "packages/demo/demo/src/index.ts", Line: 5})
	res.Go.add("service", "invocation", cite{File: "packages/demo/demo/index.go", Line: 9})
	exemptNonServices(res, decls)
	if _, ok := res.DSH.Faces["service"]["invocation"]; ok {
		t.Error("the DSH accessor stayed in the service face")
	}
	if _, ok := res.Go.Faces["service"]["invocation"]; ok {
		t.Error("the Go counterpart stayed in the service face")
	}
	// A client-face key DSH does not call "not a service" stays comparable.
	if _, ok := res.DSH.Faces["service"]["clientThing"]; !ok {
		t.Error("clientThing left the service face")
	}
	if len(res.DSH.Unresolved) != 2 {
		t.Fatalf("unresolved %+v", res.DSH.Unresolved)
	}
	for _, entry := range res.DSH.Unresolved {
		if !strings.Contains(entry.Reason, "DSH 自述不是服务") {
			t.Errorf("reason %q", entry.Reason)
		}
	}
}

// TestExemptNonServicesIsOrdered: the exemption walk used to iterate the
// service map directly, so the 「无法判定」 evidence lines came out in a
// different order on every run (and the capped example lists in the report
// picked different items). Twenty fresh runs must agree.
func TestExemptNonServicesIsOrdered(t *testing.T) {
	decls := map[string]string{}
	names := []string{"launcherOne", "launcherTwo", "appReady", "cmdlineArgs", "invocation", "dshPath", "dshHomePath", "bootValue"}
	for _, n := range names {
		decls[n] = "not a service: fixture"
	}
	want := ""
	for i := 0; i < 20; i++ {
		res := &pkgResult{Dir: "packages/demo/demo", DSH: newCapSets(), Go: newCapSets()}
		for j, n := range names {
			res.DSH.add("service", n, cite{File: "packages/demo/demo/src/index.ts", Line: 10 + j})
		}
		exemptNonServices(res, decls)
		if len(res.DSH.Unresolved) != len(names) {
			t.Fatalf("run %d: unresolved %d, want %d", i, len(res.DSH.Unresolved), len(names))
		}
		got := describeUnresolved(res.DSH.Unresolved, 0)
		if want == "" {
			want = got
			continue
		}
		if got != want {
			t.Fatalf("run %d: evidence order changed\n got: %s\nwant: %s", i, got, want)
		}
	}
}

// TestSortUnresolvedIsStableByLocation: sortUnresolved orders by evidence
// location, then reason, then face — the tie-breakers only matter when the same
// file is cited twice.
func TestSortUnresolvedIsStableByLocation(t *testing.T) {
	items := []unresolved{
		{Face: "service", Where: "packages/b/src/index.ts:49", Reason: "b"},
		{Face: "tool", Where: "packages/a/src/index.ts:12", Reason: "a"},
		{Face: "service", Where: "packages/b/src/index.ts:47", Reason: "c"},
	}
	sortUnresolved(items)
	want := []string{"packages/a/src/index.ts:12", "packages/b/src/index.ts:47", "packages/b/src/index.ts:49"}
	for i, w := range want {
		if items[i].Where != w {
			t.Fatalf("position %d: %q, want %q", i, items[i].Where, w)
		}
	}
}

// fakeDSHSource writes a minimal but recognisable DSH source root: the monorepo
// package.json plus enough `packages/*/*/package.json` files to clear
// minDSHPackages.
func fakeDSHSource(t *testing.T, root string) string {
	t.Helper()
	writeFile(t, filepath.Join(root, "package.json"), `{"name":"@deepseek-ai/dsh-root","version":"0.2.3-alpha.3"}`)
	for i := 0; i < minDSHPackages; i++ {
		dir := filepath.Join(root, "packages", "demo", "pkg"+itoa(i))
		writeFile(t, filepath.Join(dir, "package.json"), `{"name":"@deepseek-ai/dsh-pkg`+itoa(i)+`"}`)
	}
	return root
}

// sandboxDiscovery keeps discovery inside the test's temp tree: no $DSH_SRC,
// no $HOME hits, no absolute clone paths from this machine.
func sandboxDiscovery(t *testing.T, home string) {
	t.Helper()
	t.Setenv("DSH_SRC", "")
	t.Setenv("HOME", home)
	prevPaths, prevGlobs := dshKnownPaths, dshKnownGlobs
	t.Cleanup(func() { dshKnownPaths, dshKnownGlobs = prevPaths, prevGlobs })
	dshKnownPaths, dshKnownGlobs = nil, nil
}

// TestDiscoverDSHSibling: a checkout next to the repo is found without $DSH.
func TestDiscoverDSHSibling(t *testing.T) {
	base := t.TempDir()
	sandboxDiscovery(t, filepath.Join(base, "home"))
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	src := fakeDSHSource(t, filepath.Join(base, "dsh"))
	got, tried := discoverDSH(repo)
	if got != src {
		t.Fatalf("discoverDSH = %q (tried %v), want %q", got, tried, src)
	}
	if dshVersion(got) != "v0.2.3-alpha.3" {
		t.Errorf("dshVersion = %q", dshVersion(got))
	}
}

// TestDiscoverDSHWorkspaceRoot: pointing at an installed CLI package resolves
// to the workspace root above it — the case a dev checkout of the monorepo has.
func TestDiscoverDSHWorkspaceRoot(t *testing.T) {
	base := t.TempDir()
	sandboxDiscovery(t, filepath.Join(base, "home"))
	mono := fakeDSHSource(t, filepath.Join(base, "mono"))
	installed := filepath.Join(mono, "node_modules", "@deepseek-ai", "dsh")
	writeFile(t, filepath.Join(installed, "package.json"), `{"name":"@deepseek-ai/dsh"}`)
	repo := filepath.Join(mono, "apps", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	got, tried := discoverDSH(repo)
	if got != mono {
		t.Fatalf("discoverDSH = %q (tried %v), want the workspace root %q", got, tried, mono)
	}
}

// TestDiscoverDSHMiss: with nothing to find, discovery reports every place it
// looked and names the two ways to point it at a checkout.
func TestDiscoverDSHMiss(t *testing.T) {
	base := t.TempDir()
	sandboxDiscovery(t, filepath.Join(base, "home"))
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	got, tried := discoverDSH(repo)
	if got != "" {
		t.Fatalf("discoverDSH found %q in an empty sandbox", got)
	}
	if len(tried) == 0 {
		t.Fatal("no candidates reported")
	}
	var sawNodeModules bool
	for _, c := range tried {
		if strings.Contains(c.path, "node_modules") {
			sawNodeModules = true
		}
		if c.why == "" {
			t.Errorf("candidate %q has no reason", c.path)
		}
	}
	if !sawNodeModules {
		t.Errorf("node_modules hints missing from %v", tried)
	}
}

// TestNotDSHSourceRejectsLookalikes: this repo mirrors a few DSH package.json
// files (packages/preset/agent-preset), so a bare `packages/*/*/package.json`
// glob must not be enough to accept a tree.
func TestNotDSHSourceRejectsLookalikes(t *testing.T) {
	base := t.TempDir()
	lookalike := filepath.Join(base, "lookalike")
	writeFile(t, filepath.Join(lookalike, "packages", "preset", "agent-preset", "package.json"),
		`{"name":"@deepseek-ai/dsh-agent-preset","version":"0.2.3-alpha.3"}`)
	if why := notDSHSource(lookalike); why == "" {
		t.Fatal("a lookalike tree was accepted as the DSH source root")
	}
	// The npm install of the CLI has src/ and lib/ but no packages/ tree.
	npm := filepath.Join(base, "npm")
	writeFile(t, filepath.Join(npm, "package.json"), `{"name":"@deepseek-ai/dsh","version":"0.2.3-alpha.3"}`)
	if why := notDSHSource(npm); why == "" || !strings.Contains(why, "dsh-root") {
		t.Fatalf("npm install accepted or reported unclearly: %q", why)
	}
	if why := notDSHSource(fakeDSHSource(t, filepath.Join(base, "real"))); why != "" {
		t.Fatalf("real source root rejected: %s", why)
	}
}
