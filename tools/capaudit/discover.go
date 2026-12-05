// DSH source discovery for capaudit.
//
// The audit needs the DSH monorepo *source* checkout (v0.2.3-alpha.3): the
// per-package `package.json` files, the TypeScript under `src/`, the
// `cordis.patch.yml` rows and `scripts/gen-cordis-catalog.ts`. The npm install
// under `frontend/node_modules/@deepseek-ai` is deliberately not enough (it
// ships `lib/` and `src/` but no `packages/` tree), so discovery walks a fixed
// list of documented places and validates each candidate the same way the rest
// of the tool uses it: `packages/*/*/package.json` must exist and belong to
// `@deepseek-ai/*`.
//
// `-dsh` and `$DSH` still win when given; discovery only fills the gap so that
// the bare `go run ./tools/capaudit` of the release gate works.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// dshRootPackage is the `name` of the DSH monorepo root package.json. Every
// candidate must carry it (or a `@deepseek-ai/dsh*` variant) to rule out an
// unrelated monorepo that happens to have `packages/<x>/<y>/package.json`.
const dshRootPackage = "@deepseek-ai/dsh-root"

// candidate is one place discovery looked at, kept for the failure message.
type candidate struct {
	path string
	why  string
}

// minDSHPackages is the floor for `packages/*/*/package.json` under a source
// root. DSH 0.2.3-alpha.3 has 400+; a handful means we are looking at
// something else — this repo itself mirrors a few DSH package.json files
// (packages/preset/agent-preset), so a bare glob is not proof enough.
const minDSHPackages = 20

// notDSHSource returns why dir cannot serve as the DSH source root, or "" when
// it can. The root package.json name is the decisive marker: the monorepo root
// is `@deepseek-ai/dsh-root`, while an npm install of `@deepseek-ai/dsh` is the
// single `apps/cli` package (no `packages/` tree at all) and this repo has no
// root package.json.
func notDSHSource(dir string) string {
	info, err := os.Stat(dir)
	if err != nil {
		return "目录不存在"
	}
	if !info.IsDir() {
		return "不是目录"
	}
	name := packageJSONName(dir)
	if name == "" {
		return "没有可读的根 package.json（DSH monorepo 根的名字是 " + dshRootPackage + "）"
	}
	if name != dshRootPackage {
		return "根 package.json 的 name 是 " + name + "，不是 " + dshRootPackage
	}
	if _, err := os.Stat(filepath.Join(dir, "packages")); err != nil {
		return "没有 packages/ 目录（npm 安装的 @deepseek-ai/dsh 只有 lib/ 与 src/，不是源码检出）"
	}
	matches, err := filepath.Glob(filepath.Join(dir, "packages", "*", "*", "package.json"))
	if err != nil || len(matches) < minDSHPackages {
		return "packages/*/*/package.json 只有 " + itoa(len(matches)) + " 个（少于 " + itoa(minDSHPackages) + "），不像源码检出"
	}
	return ""
}

// packageJSONName reads the `name` of <dir>/package.json ("" when unreadable).
func packageJSONName(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return ""
	}
	var doc struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	return doc.Name
}

// dshVersion reports the monorepo version for the discovery log line.
func dshVersion(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "版本未知"
	}
	var doc struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Version == "" {
		return "版本未知"
	}
	return "v" + doc.Version
}

// dshKnownPaths are absolute clones conventions this repo records: HANDOFF §A
// puts the read-only DSH copy at /root/.cache/zeokeel-scratch/src/dsh. They are
// variables so tests can run discovery against a sandbox.
var dshKnownPaths = []string{
	"/root/.cache/zeokeel-scratch/src/dsh",
}

// dshKnownGlobs catch the same layout under another scratch directory.
var dshKnownGlobs = []string{
	"/root/.cache/*/src/dsh",
	"~/.cache/*/src/dsh",
}

// discoverDSH looks for the DSH source checkout and returns its absolute path,
// or "" plus the list of places tried (for the error message).
//
// Search order, first hit wins:
//  1. $DSH_SRC — the variable docs/HANDOFF.md §A exports
//  2. a sibling checkout of this repo (../dsh, ../deepseek-harness, ./dsh)
//  3. the installed CLI package (`node_modules/@deepseek-ai/dsh`,
//     `frontend/node_modules/@deepseek-ai/dsh`) and its ancestors — a dev
//     checkout of the monorepo links apps/cli there, so walking up finds
//     the workspace root
//  4. the documented fixed clone location (HANDOFF §A), under $HOME and under
//     /root, plus `<cache>/*/src/dsh`
//
// Every existing candidate is also checked against its ancestors, so pointing
// at any dir inside the tree still resolves to the workspace root.
func discoverDSH(repoRoot string) (string, []candidate) {
	var tried []candidate
	seen := map[string]bool{}

	home, _ := os.UserHomeDir()
	expand := func(pat string) string {
		if strings.HasPrefix(pat, "~/") && home != "" {
			return filepath.Join(home, pat[2:])
		}
		return pat
	}
	var hints []string
	if v := strings.TrimSpace(os.Getenv("DSH_SRC")); v != "" {
		hints = append(hints, v)
	}
	parent := filepath.Dir(repoRoot)
	for _, rel := range []string{"dsh", "deepseek-harness", "dsh-src"} {
		hints = append(hints, filepath.Join(parent, rel), filepath.Join(repoRoot, rel))
	}
	if home != "" {
		hints = append(hints,
			filepath.Join(home, ".cache", "zeokeel-scratch", "src", "dsh"),
			filepath.Join(home, ".cache", "dsh", "src", "dsh"),
			filepath.Join(home, "src", "dsh"),
			filepath.Join(home, "dsh"),
		)
	}
	hints = append(hints,
		filepath.Join(repoRoot, "frontend", "node_modules", "@deepseek-ai", "dsh"),
		filepath.Join(repoRoot, "node_modules", "@deepseek-ai", "dsh"),
	)
	for _, p := range dshKnownPaths {
		hints = append(hints, expand(p))
	}
	for _, pat := range dshKnownGlobs {
		if matches, err := filepath.Glob(expand(pat)); err == nil {
			sort.Strings(matches)
			hints = append(hints, matches...)
		}
	}

	for _, hint := range hints {
		abs, err := filepath.Abs(hint)
		if err != nil {
			abs = hint
		}
		for i, dir := 0, abs; i < 6; i++ {
			if seen[dir] {
				break
			}
			seen[dir] = true
			if _, err := os.Stat(dir); err != nil {
				if i == 0 {
					tried = append(tried, candidate{path: dir, why: "目录不存在"})
				}
			} else if why := notDSHSource(dir); why != "" {
				if i == 0 {
					tried = append(tried, candidate{path: dir, why: why})
				}
			} else {
				return dir, tried
			}
			next := filepath.Dir(dir)
			if next == dir {
				break
			}
			dir = next
		}
	}
	return "", tried
}
