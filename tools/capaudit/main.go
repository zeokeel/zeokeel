// Command capaudit 审计「每个 DSH 包的能力面」是否与 ZeoKeel 的 Go 实现一致（只读诊断）。
//
//	go run ./tools/capaudit                 # 扫描、写 docs/CAPABILITY-AUDIT.md；有「仅 DSH」的缺口则退出 1
//	go run ./tools/capaudit -warn-only      # 只报告，不改退出码
//	make capaudit                           # 同上（CI / 提交前门槛）
//
// 与 tools/wireaudit 的分工：wireaudit 只管线协议（Remote 端点的参数/结果形状），
// 本工具管「能力面」——一个包对外声明了哪些入口、服务键、事件名、Remote 方法、工具名、
// 配置字段、命令与技能。Remote 面复用 wireaudit 的同一份事实源（npm 产物里的 Typert
// 描述符）；其余面都是两侧源码的静态抽取，无法静态判定的条目显式记入「无法判定」。
//
// 退出码：0 = 门槛面没有「仅 DSH」；1 = 有（门槛失败）；2 = 扫描/IO 错误。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// repoRoot is the ZeoKeel checkout root (absolute) and dshRoot the DSH source
// checkout; both are set once and used by the rel* helpers.
var (
	repoRoot string
	dshRoot  string
)

// face describes one capability face of the audit.
type face struct {
	key   string
	label string
	// gated marks the faces whose "DSH only" items fail the exit code. Export
	// symbols are reported but not gated: Go names exported declarations by
	// its own idiom (ConfigSchema vs Config, exported types vs TS interfaces),
	// so a symbol-name difference is not by itself a missing capability.
	gated bool
}

// faces is the capability surface in report order.
var faces = []face{
	{"entry", "Loader 行（cordis.patch.yml 的 row name）", true},
	{"subpath", "package.json 子路径导出（公开入口名）", false},
	{"export", "导出符号（运行时有值：函数/常量/类/枚举）", false},
	{"export-type", "导出类型（interface/type，无运行时面）", false},
	{"service", "服务键（Context['x'] / ctx.provide / Provide）", true},
	{"event", "事件名（emit / on / waterfall）", true},
	{"remote", "Remote 端点（命名空间/方法）", true},
	{"tool", "工具名", true},
	{"config", "配置字段", true},
	{"command", "命令", true},
	{"skill", "技能", true},
}

func faceLabel(key string) string {
	for _, f := range faces {
		if f.key == key {
			return f.label
		}
	}
	return key
}

func isGated(key string) bool {
	for _, f := range faces {
		if f.key == key {
			return f.gated
		}
	}
	return false
}

// cite is the evidence for one capability item.
type cite struct {
	File string
	Line int
}

// unresolved is a capability the scanner could not decide statically.
type unresolved struct {
	Face   string
	Where  string
	Reason string
}

// capSets is the unified per-package view both sides are converted into.
type capSets struct {
	Faces      map[string]map[string]cite
	Unresolved []unresolved
}

func newCapSets() *capSets {
	m := map[string]map[string]cite{}
	for _, f := range faces {
		m[f.key] = map[string]cite{}
	}
	return &capSets{Faces: m}
}

func (c *capSets) add(faceKey, name string, at cite) {
	if _, ok := c.Faces[faceKey]; !ok {
		c.Faces[faceKey] = map[string]cite{}
	}
	if _, exists := c.Faces[faceKey][name]; !exists {
		c.Faces[faceKey][name] = at
	}
}

func (c *capSets) unresolvedOf(faceKey, where, reason string) {
	c.Unresolved = append(c.Unresolved, unresolved{Face: faceKey, Where: where, Reason: reason})
}

func (c *capSets) total() int {
	n := 0
	for _, m := range c.Faces {
		n += len(m)
	}
	return n
}

func fromTS(c *tsCaps) *capSets {
	out := newCapSets()
	for name, at := range c.Entries {
		out.add("entry", name, at)
	}
	for name, at := range c.Exports {
		out.add("export", name, at)
	}
	for name, at := range c.ExportTypes {
		out.add("export-type", name, at)
	}
	for name, at := range c.Subpaths {
		out.add("subpath", name, at)
	}
	for name, at := range c.Services {
		out.add("service", name, at)
	}
	for name, at := range c.Events {
		out.add("event", name, at)
	}
	for name, at := range c.Tools {
		out.add("tool", name, at)
	}
	for name, at := range c.Config {
		out.add("config", name, at)
	}
	for name, at := range c.Commands {
		out.add("command", name, at)
	}
	for name, at := range c.Skills {
		out.add("skill", name, at)
	}
	out.Unresolved = append(out.Unresolved, c.Unresolved...)
	return out
}

func fromGo(c *goCaps) *capSets {
	out := newCapSets()
	for name, at := range c.Entry {
		out.add("entry", name, at)
	}
	for name, at := range c.Subpaths {
		out.add("subpath", name, at)
	}
	for name, at := range c.Exports {
		out.add("export", name, at)
	}
	for name, at := range c.ExportTypes {
		out.add("export-type", name, at)
	}
	for name, at := range c.Services {
		out.add("service", name, at)
	}
	for name, at := range c.Events {
		out.add("event", name, at)
	}
	for name, at := range c.Remotes {
		out.add("remote", name, at)
	}
	for name, at := range c.Tools {
		out.add("tool", name, at)
	}
	for name, at := range c.Config {
		out.add("config", name, at)
	}
	for name, at := range c.Commands {
		out.add("command", name, at)
	}
	for name, at := range c.Skills {
		out.add("skill", name, at)
	}
	out.Unresolved = append(out.Unresolved, c.Unresolved...)
	return out
}

// dshPkg is one DSH package from its package.json.
type dshPkg struct {
	Dir     string // repo-relative DSH path, e.g. packages/fs/tool-fs or vendor/cordis
	GoRel   string // repo-relative Go directory (vendor/X → third_party/X)
	Name    string // "@deepseek-ai/dsh-tool-fs"
	Exports []string
	// ExcludedExports lists subpaths skipped as plumbing (client/types/locale…).
	ExcludedExports []string
}

// plumbingExports are package.json subpaths that are build plumbing rather
// than Loader rows, so they have no Go counterpart by design.
var plumbingExports = map[string]bool{
	".":              false, // handled as PackageName
	"./package.json": true, "./src/*": true, "./locale/*.json": true,
	"./client": true, "./types": true, "./typert": true, "./remote": true,
	"./remote-info": true, "./cordis.patch.yml": true, "./assets/*": true,
	"./skills/*.md": true, "./examples/*": true, "./tsdown": true, "./grammar": true,
	"./locale/de.json": true, "./locale/en.json": true, "./locale/es.json": true,
	"./locale/fr.json": true, "./locale/ja.json": true, "./locale/pt.json": true,
	"./locale/ru.json": true, "./locale/zh.json": true, "./server/locale/*.json": true,
}

// readDSHInventory lists every DSH package with its entry points.
func readDSHInventory(root string) ([]dshPkg, error) {
	var out []dshPkg
	patterns := []string{
		filepath.Join(root, "packages", "*", "*", "package.json"),
		filepath.Join(root, "apps", "*", "package.json"),
		// vendor/<X> is the only renamed tree: Go puts it under third_party/<X>
		// (CONVENTIONS.md §1). The two skill template assets are packages too.
		filepath.Join(root, "vendor", "*", "package.json"),
		filepath.Join(root, "vendor", "*", "*", "package.json"), // vendor/im/<adapter>
		filepath.Join(root, "packages", "preset", "agent-preset", "skills", "*", "templates", "*", "package.json"),
	}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return nil, err
		}
		sort.Strings(matches)
		for _, path := range matches {
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			var doc struct {
				Name    string          `json:"name"`
				Exports json.RawMessage `json:"exports"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			dir := strings.TrimPrefix(strings.TrimSuffix(filepath.Dir(path), string(filepath.Separator)), root+string(filepath.Separator))
			dir = filepath.ToSlash(dir)
			goRel := dir
			if strings.HasPrefix(dir, "vendor/") {
				goRel = "third_party/" + strings.TrimPrefix(dir, "vendor/")
			}
			pkg := dshPkg{Dir: dir, GoRel: goRel, Name: doc.Name}
			if len(doc.Exports) > 0 {
				var asMap map[string]json.RawMessage
				if err := json.Unmarshal(doc.Exports, &asMap); err == nil {
					var keys []string
					for k := range asMap {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					for _, k := range keys {
						if plumbing, ok := plumbingExports[k]; ok && plumbing {
							pkg.ExcludedExports = append(pkg.ExcludedExports, k)
							continue
						}
						if strings.Contains(k, "*") {
							pkg.ExcludedExports = append(pkg.ExcludedExports, k)
							continue
						}
						if k == "." {
							pkg.Exports = append(pkg.Exports, doc.Name)
							continue
						}
						pkg.Exports = append(pkg.Exports, doc.Name+strings.TrimPrefix(k, "."))
					}
				}
			}
			if len(pkg.Exports) == 0 && doc.Name != "" {
				pkg.Exports = []string{doc.Name}
			}
			out = append(out, pkg)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out, nil
}

// readPatchRows collects every `name: '<pkg>'` written in a cordis.patch.yml
// under the DSH tree. Those rows — not the package.json subpath list — are the
// Loader 行 that a profile actually loads (bundles, profile patches and the
// per-connector patches all use the same shape).
func readPatchRows(root string) map[string]cite {
	out := map[string]cite{}
	re := regexp.MustCompile(`^\s*-?\s*name:\s*'([^']+)'`)
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			if info != nil && info.IsDir() && (info.Name() == "node_modules" || info.Name() == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Name() != "cordis.patch.yml" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for i, line := range strings.Split(string(raw), "\n") {
			m := re.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			name := m[1]
			if _, exists := out[name]; !exists {
				out[name] = cite{File: relFromDSH(path), Line: i + 1}
			}
		}
		return nil
	})
	return out
}

// parityStatus reads the 状态 column of docs/PARITY.md, keyed by DSH directory.
// It is only used to classify a package (按设计不做 / 未移植 / 已移植), never to
// excuse a missing capability: the report prints the status next to every gap.
func parityStatus(root string) map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(filepath.Join(root, "docs", "PARITY.md"))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 7 {
			continue
		}
		dir := strings.Trim(strings.TrimSpace(cells[1]), "`")
		status := strings.TrimSpace(cells[5])
		switch status {
		case "不做", "已移植", "部分":
			out[dir] = status
		}
	}
	return out
}

// pkgResult is one audited package.
type pkgResult struct {
	Dir     string
	DSHName string
	Status  string
	Ported  bool
	DSH     *capSets
	Go      *capSets
	Diffs   map[string]*faceDiff
	// Missing lists gated faces where the DSH side has items the Go side lacks.
	Missing []string
	// TSFiles / GoFiles are the files scanned on each side (coverage evidence).
	TSFiles int
	GoFiles int
	// Notes are human-readable explanations for packages that cannot be
	// compared item by item (e.g. frontend-only packages).
	Notes []string
	// Elsewhere lists event names that this DSH package uses but that only
	// appear in a different Go package (Go declares event names in the owning
	// package and consumers subscribe through On* helpers).
	Elsewhere []string
	// KernelSignals lists DSH `internal/*` event names: those are Cordis
	// framework signals between the loader and the kernel, which the Go kernel
	// implements with typed APIs instead of same-named string events. They are
	// reported separately and do not fail the gate.
	KernelSignals []string
	// Uncertain maps a face to the DSH-only items that cannot be called gaps
	// because the Go side has registrations on that face the scanner could not
	// resolve (loop-built tool tables, event names from variables, …).
	Uncertain map[string][]string
	// Accepted lists the DSH-only items this project decided not to implement,
	// as `<face>/<name>`; the decision covering the package is in acceptedGaps.
	// They are reported under 「按设计不做（已书面对账）」 and do not fail the gate.
	Accepted []string
}

type faceDiff struct {
	Face    string
	DSH     int
	Go      int
	Both    int
	DSHOnly []string
	GoOnly  []string
}

func (r *pkgResult) computeDiffs(globalGo map[string]map[string]cite) {
	r.Diffs = map[string]*faceDiff{}
	r.Uncertain = map[string][]string{}
	// Faces where the Go side carries an unresolved registration: a missing
	// DSH item there may still be implemented, so it is reported as undecided
	// rather than as a gap.
	goUnresolved := map[string]int{}
	for _, u := range r.Go.Unresolved {
		goUnresolved[u.Face]++
	}
	for _, f := range faces {
		d := &faceDiff{Face: f.key}
		dsh := r.DSH.Faces[f.key]
		goc := r.Go.Faces[f.key]
		d.DSH, d.Go = len(dsh), len(goc)
		for name := range dsh {
			if _, ok := goc[name]; ok {
				d.Both++
				continue
			}
			// An item the project decided not to implement is listed with that
			// decision instead of counting as a gap; anything else still does.
			if decision, ok := acceptedGapFor(r.Dir, f.key, name); ok {
				r.Accepted = append(r.Accepted, f.key+"/"+name+" → "+decision)
				continue
			}
			// Event names are declared once in Go (owning package) and services
			// may be provided by a neighbouring package: comparing only within
			// the paired package would report a gap for code that exists. These
			// two faces are therefore judged against the repo-wide Go set, and
			// the package that provides the item is recorded.
			if f.key == "event" || f.key == "service" {
				if at, ok := globalGo[f.key][name]; ok {
					d.Both++
					r.Elsewhere = append(r.Elsewhere, name+" → "+at.File)
					continue
				}
			}
			if f.key == "event" && strings.HasPrefix(name, "internal/") {
				r.KernelSignals = append(r.KernelSignals, name)
				continue
			}
			d.DSHOnly = append(d.DSHOnly, name)
		}
		for name := range goc {
			if _, ok := dsh[name]; !ok {
				d.GoOnly = append(d.GoOnly, name)
			}
		}
		sort.Strings(d.DSHOnly)
		sort.Strings(d.GoOnly)
		if len(d.DSHOnly) > 0 && goUnresolved[f.key] > 0 {
			r.Uncertain[f.key] = d.DSHOnly
			d.DSHOnly = nil
		}
		r.Diffs[f.key] = d
		if f.gated && len(d.DSHOnly) > 0 {
			r.Missing = append(r.Missing, f.key)
		}
	}
	sort.Strings(r.Accepted)
	sort.Slice(r.Missing, func(i, j int) bool { return faceOrder(r.Missing[i]) < faceOrder(r.Missing[j]) })
}

func faceOrder(key string) int {
	for i, f := range faces {
		if f.key == key {
			return i
		}
	}
	return len(faces)
}

// sortUnresolved puts an unresolved list in a stable order: evidence location,
// then reason, then face. The scanners append as they walk, and a few walks are
// map-driven (see exemptNonServices), so without this the report — and the
// 「无法判定」 table's capped example lists — differ from run to run even when
// nothing changed.
func sortUnresolved(items []unresolved) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Where != items[j].Where {
			return items[i].Where < items[j].Where
		}
		if items[i].Reason != items[j].Reason {
			return items[i].Reason < items[j].Reason
		}
		return items[i].Face < items[j].Face
	})
}

// sortedKeys returns the keys of a capability map in lexical order, so callers
// that iterate a map (evidence rows are first-wins) make the same choice on
// every run.
func sortedKeys(m map[string]cite) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func main() {
	root := flag.String("root", ".", "ZeoKeel 仓库根目录")
	dsh := flag.String("dsh", os.Getenv("DSH"), "DSH 源码检出目录（v0.2.3-alpha.3）；缺省读 $DSH，再缺省按固定候选表自动发现")
	frontend := flag.String("frontend", filepath.Join("frontend", "node_modules", "@deepseek-ai"), "DSH npm 包目录（Remote 描述符）")
	out := flag.String("md", filepath.Join("docs", "CAPABILITY-AUDIT.md"), "报告输出路径（- 表示只打印摘要，不写文件）")
	warnOnly := flag.Bool("warn-only", false, "只报告，不改退出码（不作为门槛）")
	includeUnported := flag.Bool("include-unported", false, "把「DSH 有包、Go 无实现」的包也算作缺口（默认单列）")
	dump := flag.String("dump", "", "只诊断：打印匹配该子目录/包名的两侧抽取结果后退出")
	quiet := flag.Bool("quiet", false, "只输出摘要行")
	flag.Parse()

	abs, err := filepath.Abs(*root)
	if err != nil {
		fail(err)
	}
	if err := os.Chdir(abs); err != nil {
		fail(err)
	}
	repoRoot = abs
	if *dsh == "" {
		// No -dsh and no $DSH: find the checkout instead of failing, so the bare
		// `go run ./tools/capaudit` of the gate list works on a machine that has
		// the source in one of the documented places.
		found, tried := discoverDSH(repoRoot)
		if found == "" {
			fmt.Fprintln(os.Stderr, "capaudit: 找不到 DSH 源码检出（需要 v0.2.3-alpha.3 的 monorepo 根，含 packages/*/*/package.json）。")
			for _, c := range tried {
				fmt.Fprintf(os.Stderr, "  - %s：%s\n", c.path, c.why)
			}
			fmt.Fprintln(os.Stderr, "capaudit: 用一个参数或环境变量指定它，例如：")
			fmt.Fprintln(os.Stderr, "  go run ./tools/capaudit -dsh /path/to/deepseek-harness")
			fmt.Fprintln(os.Stderr, "  DSH=/path/to/deepseek-harness go run ./tools/capaudit")
			fmt.Fprintln(os.Stderr, "（源码获取见 docs/HANDOFF.md §A：git clone … && git checkout dsh-v0.2.3-alpha.3）")
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "capaudit: 未指定 -dsh/$DSH，自动发现 DSH 源码：%s（%s）\n", found, dshVersion(found))
		*dsh = found
	}
	dshRoot, err = filepath.Abs(*dsh)
	if err != nil {
		fail(err)
	}
	if why := notDSHSource(dshRoot); why != "" {
		fmt.Fprintf(os.Stderr, "capaudit: %s 不像 DSH 源码检出：%s\n", dshRoot, why)
		os.Exit(2)
	}

	inventory, err := readDSHInventory(dshRoot)
	if err != nil {
		fail(err)
	}
	status := parityStatus(repoRoot)
	goPkgs, goProblems := scanGoTree(repoRoot)
	if len(goPkgs) == 0 {
		fmt.Fprintln(os.Stderr, "capaudit: 没有找到 Go 包（-root 指错了？）")
		os.Exit(2)
	}
	sortUnresolved(goProblems)

	results, scanErrors := auditPackages(inventory, goPkgs, status, *frontend)
	sortUnresolved(scanErrors)

	if *dump != "" {
		dumpPackage(results, *dump)
		return
	}

	report := renderReport(results, scanErrors, goProblems)
	if *out == "-" {
		fmt.Print(report)
	} else {
		if err := os.WriteFile(*out, []byte(report), 0o644); err != nil {
			fail(err)
		}
	}

	stats := summarize(results)

	fmt.Printf("capaudit: DSH %d 包 / Go %d 包；配对 %d；门槛面有缺口 %d 包；只有导出符号差异 %d 包；未实现 %d 包；按设计不做 %d 包；无法判定 %d 条\n",
		stats.dshPackages, stats.goPackages, stats.paired, stats.gapPackages, stats.exportOnly, stats.unported, stats.declined, stats.unresolved)
	if *out != "-" && !*quiet {
		fmt.Printf("capaudit: 报告已写入 %s\n", *out)
	}
	for _, p := range goProblems {
		fmt.Fprintf(os.Stderr, "capaudit: %s: %s\n", p.Where, p.Reason)
	}
	if stats.gapPackages > 0 {
		fmt.Fprintf(os.Stderr, "capaudit: %d 个已移植包存在「仅 DSH 有」的能力（见 %s 的「仅 DSH」列）\n", stats.gapPackages, *out)
	}
	extra := 0
	if *includeUnported {
		extra = stats.unportedGap
	}
	if !*warnOnly && stats.gapPackages+extra > 0 {
		os.Exit(1)
	}
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "capaudit: %v\n", err)
	os.Exit(2)
}

// scanGoTree parses every Go package directory that declares code.
func scanGoTree(root string) (map[string]*goPkg, []unresolved) {
	out := map[string]*goPkg{}
	var problems []unresolved
	patterns := []string{
		filepath.Join(root, "packages", "*", "*"),
		filepath.Join(root, "apps", "*"),
		filepath.Join(root, "third_party", "*"),
		filepath.Join(root, "internal", "*"),
	}
	for _, pattern := range patterns {
		dirs, _ := filepath.Glob(pattern)
		sort.Strings(dirs)
		for _, dir := range dirs {
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() {
				continue
			}
			if !hasGoFiles(dir) {
				continue
			}
			rel := relToRepo(dir)
			pkg, err := parseGoPkg(dir, rel)
			if pkg == nil {
				problems = append(problems, unresolved{Face: "file", Where: rel, Reason: "解析失败：" + err.Error()})
				continue
			}
			pkg.collectConsts()
			if err != nil {
				problems = append(problems, unresolved{Face: "file", Where: rel, Reason: "部分文件解析失败：" + err.Error()})
			}
			out[rel] = pkg
		}
	}
	return out, problems
}

func hasGoFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
			return true
		}
	}
	return false
}

// auditPackages pairs DSH packages with Go packages and computes the per-face
// differences.
func auditPackages(inventory []dshPkg, goPkgs map[string]*goPkg, status map[string]string, frontend string) ([]*pkgResult, []unresolved) {
	var results []*pkgResult
	var scanErrors []unresolved

	// Go package names, to pair a DSH package whose directory moved.
	byName := map[string]*goPkg{}
	ix := &goIndex{pkgs: goPkgs}
	goCapsByDir := map[string]*goCaps{}
	dirs := make([]string, 0, len(goPkgs))
	for dir := range goPkgs {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		pkg := goPkgs[dir]
		caps := newGoCaps()
		scanGoPkg(ix, pkg, caps)
		goCapsByDir[dir] = caps
		if caps.PackageName != "" {
			byName[caps.PackageName] = pkg
		}
	}

	patchRows := readPatchRows(dshRoot)
	nonServices := readNonServiceDeclarations(dshRoot)
	remotes, remoteProblems := scanTypertDescriptors(filepath.Join(repoRoot, frontend))
	scanErrors = append(scanErrors, remoteProblems...)

	for _, pkg := range inventory {
		res := &pkgResult{Dir: pkg.Dir, DSHName: pkg.Name, Status: status[pkg.Dir]}
		tsCaps, tsFiles, err := scanTSDir(filepath.Join(dshRoot, pkg.Dir))
		if err != nil {
			scanErrors = append(scanErrors, unresolved{Face: "file", Where: pkg.Dir, Reason: "DSH 源码扫描失败：" + err.Error()})
			tsCaps = newTSCaps()
		}
		res.TSFiles = len(tsFiles)
		dshCaps := fromTS(tsCaps)
		// `entry` is the set of Loader rows other bundles/profiles load for
		// this package; `subpath` is the package.json export surface.
		for row, at := range patchRows {
			if row == pkg.Name || strings.HasPrefix(row, pkg.Name+"/") {
				dshCaps.add("entry", row, at)
			}
		}
		for _, sub := range pkg.Exports {
			dshCaps.add("subpath", sub, cite{File: pkg.Dir + "/package.json", Line: 0})
		}
		// Remote methods come from the Typert descriptors, the same authority
		// wireaudit uses; packages without descriptors have none.
		for _, m := range remotes[pkg.Name] {
			dshCaps.add("remote", m.Endpoint, cite{File: m.File, Line: m.Line})
		}
		if len(tsFiles) == 0 && len(pkg.Exports) == 0 {
			res.Notes = append(res.Notes, "DSH 侧没有宿主源码（纯前端/纯资产包）")
		}

		goPkg := goPkgs[pkg.GoRel]
		if goPkg == nil {
			goPkg = goPkgs[pkg.Dir]
		}
		if goPkg == nil {
			goPkg = byName[pkg.Name]
		}
		res.DSH = dshCaps
		// A `Context` member DSH itself documents as "not a service" (a
		// launcher-provided value or a per-call accessor) is not a service a
		// plugin provides, so it leaves the face on both sides and is listed
		// with DSH's own reason instead of counting as a gap.
		exemptNonServices(res, nonServices)
		if goPkg != nil {
			res.Ported = true
			res.Go = fromGo(goCapsByDir[goPkg.Rel])
			res.GoFiles = len(goPkg.Files)
			if goPkg.Rel != pkg.Dir {
				res.Notes = append(res.Notes, "Go 实现位于 "+goPkg.Rel+"（目录名与 DSH 不同）")
			}
			if res.Go.Unresolved == nil {
				res.Go.Unresolved = []unresolved{}
			}
		} else {
			res.Go = newCapSets()
		}
		results = append(results, res)
	}

	// Repo-wide Go sets, used by the event face (see computeDiffs).
	globalGo := map[string]map[string]cite{}
	for _, f := range faces {
		globalGo[f.key] = map[string]cite{}
	}
	for _, res := range results {
		for _, f := range faces {
			for name, at := range res.Go.Faces[f.key] {
				if _, ok := globalGo[f.key][name]; !ok {
					globalGo[f.key][name] = at
				}
			}
		}
	}
	for _, res := range results {
		res.computeDiffs(globalGo)
		sort.Strings(res.Elsewhere)
		sort.Strings(res.KernelSignals)
		// Evidence lists are printed per package and feed the 「无法判定」
		// table: sort them so two runs are byte-identical.
		sortUnresolved(res.DSH.Unresolved)
		if res.Go != nil {
			sortUnresolved(res.Go.Unresolved)
		}
	}
	return results, scanErrors
}

// stats is the headline summary.
type stats struct {
	dshPackages int
	goPackages  int
	paired      int
	gapPackages int
	// acceptedItems counts DSH-only capability items covered by a standing
	// decision (acceptedGaps); they are reported and not gated.
	acceptedItems int
	exportOnly    int
	unported      int
	unportedGap   int
	declined      int
	unresolved    int
	itemsByFace   map[string][5]int // face → {DSH, Go, both, onlyDSH, onlyGo} (all packages)
	pairedByFace  map[string][5]int // same, restricted to paired packages
	dshTotal      int
	tsFiles       int
	goFiles       int
	remoteItems   int
	goTotal       int
	dshOnlyTotal  int
	goOnlyTotal   int
}

func summarize(results []*pkgResult) stats {
	s := stats{itemsByFace: map[string][5]int{}, pairedByFace: map[string][5]int{}}
	s.dshPackages = len(results)
	for _, r := range results {
		s.dshTotal += r.DSH.total()
		s.tsFiles += r.TSFiles
		s.goFiles += r.GoFiles
		s.remoteItems += len(r.DSH.Faces["remote"])
		s.goTotal += r.Go.total()
		s.unresolved += len(r.DSH.Unresolved) + len(r.Go.Unresolved)
		for _, f := range faces {
			d := r.Diffs[f.key]
			cur := s.itemsByFace[f.key]
			cur[0] += d.DSH
			cur[1] += d.Go
			cur[2] += d.Both
			cur[3] += len(d.DSHOnly)
			cur[4] += len(d.GoOnly)
			s.itemsByFace[f.key] = cur
			if r.Ported {
				pc := s.pairedByFace[f.key]
				pc[0] += d.DSH
				pc[1] += d.Go
				pc[2] += d.Both
				pc[3] += len(d.DSHOnly)
				pc[4] += len(d.GoOnly)
				s.pairedByFace[f.key] = pc
			}
			s.dshOnlyTotal += len(d.DSHOnly)
			s.goOnlyTotal += len(d.GoOnly)
		}
		switch {
		case !r.Ported:
			s.unported++
			if r.DSH.total() > 0 {
				s.unportedGap++
			}
			if r.Status == "不做" {
				s.declined++
			}
		default:
			s.paired++
			s.acceptedItems += len(r.Accepted)
			if len(r.Missing) > 0 {
				s.gapPackages++
			} else if exportOnlyGap(r) {
				s.exportOnly++
			}
		}
	}
	seen := map[string]bool{}
	for _, r := range results {
		if r.Ported {
			seen[r.Dir] = true
		}
	}
	// Go packages that no DSH package claims are not counted here; the report
	// lists them under「仅 Go 有」.
	s.goPackages = len(seen)
	return s
}

// exportOnlyGap reports a package whose only DSH-only items are export symbols.
func exportOnlyGap(r *pkgResult) bool {
	if len(r.Missing) > 0 {
		return false
	}
	d := r.Diffs["export"]
	return d != nil && len(d.DSHOnly) > 0
}

// dumpPackage prints what both sides resolved for one package.
func dumpPackage(results []*pkgResult, match string) {
	for _, r := range results {
		if !strings.Contains(r.Dir, match) && !strings.Contains(r.DSHName, match) {
			continue
		}
		fmt.Printf("%s (%s) status=%s ported=%v\n", r.Dir, r.DSHName, r.Status, r.Ported)
		for _, f := range faces {
			d := r.Diffs[f.key]
			fmt.Printf("  %-8s DSH %3d  Go %3d  both %3d\n", f.key, d.DSH, d.Go, d.Both)
			for _, name := range d.DSHOnly {
				at := r.DSH.Faces[f.key][name]
				fmt.Printf("    only DSH  %-40s %s:%d\n", name, at.File, at.Line)
			}
			for _, name := range d.GoOnly {
				at := r.Go.Faces[f.key][name]
				fmt.Printf("    only Go   %-40s %s:%d\n", name, at.File, at.Line)
			}
		}
		for _, u := range r.DSH.Unresolved {
			fmt.Printf("  unresolved DSH %s %s: %s\n", u.Face, u.Where, u.Reason)
		}
		for _, u := range r.Go.Unresolved {
			fmt.Printf("  unresolved Go  %s %s: %s\n", u.Face, u.Where, u.Reason)
		}
	}
}

// relToRepo makes an absolute path repo-relative with forward slashes.
func relToRepo(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	rel, err := filepath.Rel(repoRoot, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

// relFromDSH makes an absolute path relative to the DSH checkout.
func relFromDSH(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	rel, err := filepath.Rel(dshRoot, abs)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

// nonServiceReasonPrefix is how DSH's catalog exemption table marks a `Context`
// member that is not a service.
const nonServiceReasonPrefix = "not a service:"

// readNonServiceDeclarations reads DSH's own answer for the `Context` members
// that are not services: the `SERVICE_WALK_EXEMPTIONS` table in
// `scripts/gen-cordis-catalog.ts`, whose entries read `name: 'not a service: …'`.
// The scan that table enforces covers every `declare module
// '@deepseek-ai/cordis'` merge, so DSH's classification is authoritative: these
// keys are launcher-provided boot values (`launcherSessionQueryPath`,
// `appReady`, `cmdlineArgs`, …) or per-call accessors (`invocation`), which no
// plugin provides and `inject` cannot reach.
func readNonServiceDeclarations(root string) map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(filepath.Join(root, "scripts", "gen-cordis-catalog.ts"))
	if err != nil {
		return out
	}
	re := regexp.MustCompile(`(?m)^\s*([A-Za-z_$][\w$]*):\s*['"](not a service:[^'"]*)['"]`)
	for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
		reason := strings.TrimSpace(strings.TrimPrefix(m[2], nonServiceReasonPrefix))
		out[m[1]] = reason
	}
	return out
}

// exemptNonServices moves the declared-not-a-service keys out of the `service`
// face of both sides and records DSH's reason for each one it removed from the
// DSH side.
func exemptNonServices(res *pkgResult, nonServices map[string]string) {
	if len(nonServices) == 0 || res.DSH == nil {
		return
	}
	services, ok := res.DSH.Faces["service"]
	if !ok {
		return
	}
	for _, name := range sortedKeys(services) {
		at := services[name]
		reason, exempt := nonServices[name]
		if !exempt {
			continue
		}
		res.DSH.Unresolved = append(res.DSH.Unresolved, unresolved{
			Face:  "service",
			Where: at.File + ":" + itoa(at.Line),
			Reason: "DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：" +
				reason + " —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面",
		})
		delete(services, name)
		if res.Go != nil && res.Go.Faces != nil {
			delete(res.Go.Faces["service"], name)
		}
	}
}

// acceptedGap is one standing decision that keeps a package's DSH-only items
// out of the gate.
type acceptedGap struct {
	// decision is the written decision (a HANDOFF entry) that covers items.
	decision string
	// items are the exact `<face>/<name>` capability items it covers.
	items []string
}

// acceptedGaps are the DSH-only capability items this project has decided not to
// implement, per DSH directory. The list is exact — one entry per item, naming
// the face — so a newly appearing capability can never hide behind it: anything
// not spelled out here still fails the gate. The report prints the items and
// their decision under 「按设计不做（已书面对账）」.
var acceptedGaps = map[string]acceptedGap{
	"packages/extensions/cordis-host-runner": {
		decision: "HANDOFF §7 D5：v1 不移植动态 Cordis 运行器（运行期加载/执行用户提供的 TS 插件）。" +
			"运行器的 9 个 Remote 方法与 4 个 cordis/* 事件不注册、不发出；" +
			"不属 D5 的宿主面（inventory、syncInspectManifest、resolveInspectQuery、inspect 注册表、Runtime/Tool 提供者）已实现。" +
			"前端看到什么见该包 PARITY §2 与「4 个 cordis/* 事件（D5）」小节",
		items: []string{
			"remote/dynamicCordisRunner/getClientCode",
			"remote/dynamicCordisRunner/invoke",
			"remote/dynamicCordisRunner/reportClientGuardFailure",
			"remote/dynamicCordisRunner/reportRenderFailure",
			"remote/dynamicCordisRunner/resolveRequestRun",
			"remote/dynamicCordisRunner/runHostHalf",
			"remote/dynamicCordisRunner/settleUserRun",
			"remote/dynamicCordisRunner/stopFromPanel",
			"remote/dynamicCordisRunner/undefineFromPanel",
			"event/cordis/dynamic-package",
			"event/cordis/dynamic-retract",
			"event/cordis/request-run",
			"event/cordis/request-run-resolved",
		},
	},
}

// acceptedGapFor reports the decision covering one DSH-only item.
func acceptedGapFor(dir, face, name string) (string, bool) {
	gap, ok := acceptedGaps[dir]
	if !ok {
		return "", false
	}
	key := face + "/" + name
	for _, item := range gap.items {
		if item == key {
			return gap.decision, true
		}
	}
	return "", false
}

// acceptedResults lists the packages with decided-not-to-implement items.
func acceptedResults(results []*pkgResult) []*pkgResult {
	var out []*pkgResult
	for _, r := range results {
		if len(r.Accepted) > 0 {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out
}
