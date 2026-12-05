// Command dshinv 生成 DSH 包清单与本仓库的对照报告。
//
//	go run ./tools/dshinv -dsh <DSH 源码检出目录>   # 重新生成 docs/dsh-packages.json，再写 docs/PARITY.md
//	go run ./tools/dshinv                          # 只用已提交的 docs/dsh-packages.json 写 docs/PARITY.md
//	go run ./tools/dshinv -check                   # 只校验 PARITY 与代码是否一致（CI 用，不写文件）
//
// 对照规则见 docs/CONVENTIONS.md：DSH 的 packages/<group>/<pkg> 对应本仓库同名目录，
// vendor/<X> 对应 third_party/<X>。一个目录里存在声明了 `PackageName` 的 Go 文件即视为"已开始"；
// 该目录的 PARITY.md 第一行**必须**是 `status: done|partial|skip`（CONVENTIONS.md §5，`-check`
// 会对缺 status 行的包报错，不再静默当成"进行中"）。
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Package 是 DSH 源码树里的一个包。
type Package struct {
	Dir     string `json:"dir"`     // DSH 内的相对目录
	Name    string `json:"name"`    // package.json 的 name
	Client  bool   `json:"client"`  // 声明了 dsh.client（有浏览器半边）
	Host    bool   `json:"host"`    // 存在 src/index.ts（有宿主半边）
	Private bool   `json:"private"` // 不发布到 npm
	HostLOC int    `json:"hostLoc"` // 宿主侧非测试 TS 行数（不含 src/client、*.tsx）
}

const inventoryPath = "docs/dsh-packages.json"

func main() {
	dshRoot := flag.String("dsh", "", "DSH 源码检出目录（v0.2.3-alpha.3）；为空则使用已提交的清单")
	checkOnly := flag.Bool("check", false, "只校验 PARITY.md 与代码事实是否一致（不写文件）；有问题时以非零状态退出")
	flag.Parse()

	var pkgs []Package
	if *dshRoot != "" {
		var err error
		pkgs, err = scan(*dshRoot)
		check(err)
		data, err := json.MarshalIndent(pkgs, "", "  ")
		check(err)
		check(os.WriteFile(inventoryPath, append(data, '\n'), 0o644))
		fmt.Printf("wrote %s (%d packages)\n", inventoryPath, len(pkgs))
	} else {
		data, err := os.ReadFile(inventoryPath)
		check(err)
		check(json.Unmarshal(data, &pkgs))
	}
	if *checkOnly {
		problems := checkParity(pkgs)
		for _, problem := range problems {
			fmt.Fprintln(os.Stderr, "parity:", problem)
		}
		if len(problems) > 0 {
			fmt.Fprintf(os.Stderr, "dshinv: %d PARITY problem(s)\n", len(problems))
			os.Exit(1)
		}
		items, inline, _ := deviationTotals(pkgs)
		fmt.Printf("parity: ok（%d 包；偏差 %d 条，行内 Deviations: %d 条）\n", len(pkgs), items, inline)
		return
	}
	check(writeParity(pkgs))
}

func scan(root string) ([]Package, error) {
	var out []Package
	for _, top := range []string{"packages", "vendor", "apps"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") || d.Name() == "src" || d.Name() == "tests") {
				return filepath.SkipDir
			}
			if d.IsDir() || d.Name() != "package.json" {
				return nil
			}
			dir := filepath.Dir(path)
			rel, _ := filepath.Rel(root, dir)
			if rel == top {
				return nil
			}
			var manifest struct {
				Name    string `json:"name"`
				Private bool   `json:"private"`
				DSH     struct {
					Client json.RawMessage `json:"client"`
				} `json:"dsh"`
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(data, &manifest); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			if manifest.Name == "" {
				return nil
			}
			_, statErr := os.Stat(filepath.Join(dir, "src", "index.ts"))
			out = append(out, Package{
				Dir:     filepath.ToSlash(rel),
				Name:    manifest.Name,
				Client:  len(manifest.DSH.Client) > 0 && string(manifest.DSH.Client) != "null",
				Host:    statErr == nil,
				Private: manifest.Private,
				HostLOC: hostLOC(filepath.Join(dir, "src")),
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out, nil
}

var testFile = regexp.MustCompile(`\.(test|spec)\.ts$|\.d\.ts$`)

func hostLOC(src string) int {
	total := 0
	_ = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "client", "browser", "test", "tests", "__tests__":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".ts") || testFile.MatchString(path) {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 1<<20), 1<<24)
		for s.Scan() {
			total++
		}
		return nil
	})
	return total
}

// goDir 把 DSH 目录映射到本仓库目录（见 docs/CONVENTIONS.md §1）。
func goDir(dshDir string) string {
	if rest, ok := strings.CutPrefix(dshDir, "vendor/"); ok {
		return "third_party/" + rest
	}
	return dshDir
}

var packageNameDecl = regexp.MustCompile(`(?m)^\s*(?:const\s+)?PackageName\s*=\s*"([^"]+)"`)

type status struct {
	label   string
	goFiles int
	goLOC   int
}

// skillAssetDirs are DSH packages that live inside an embedded skill asset
// (`packages/preset/agent-preset/skills/**`): example templates the skill ships
// to users, not host plugins. They carry no PARITY.md on purpose — the whole
// skill tree is embedded verbatim by dsh-agent-preset and any extra file would
// make the materialised copy differ from the published package — so they are
// reported as "不做" here instead (CONVENTIONS.md §5).
var skillAssetDirs = map[string]string{
	"packages/preset/agent-preset/skills/dsh-doc/templates/decoration": "技能内示例模板（@local/my-decoration），随 dsh-doc 技能原样内嵌，不是宿主插件",
	"packages/preset/agent-preset/skills/dsh-doc/templates/mcp":        "技能内示例模板（@local/demo-mcp），随 dsh-doc 技能原样内嵌，不是宿主插件",
}

// statusLine 匹配 PARITY.md 首行的 `status:` 行（CONVENTIONS.md §5）。
var statusLine = regexp.MustCompile(`^status:\s*(done|partial|skip)\s*$`)

// parityStatus 读取 PARITY.md 首行声明的状态。第二个返回值说明首行是否合法：缺 status 行、
// 写成别的词，都算不合法（§5.1 第 3 条：缺了不再静默退化成“进行中”并跳过 done 校验）。
func parityStatus(parity string) (label string, ok bool) {
	first, _, _ := strings.Cut(parity, "\n")
	m := statusLine.FindStringSubmatch(strings.TrimSpace(first))
	if m == nil {
		return "", false
	}
	switch m[1] {
	case "done":
		return "已移植", true
	case "partial":
		return "部分", true
	default:
		return "不做", true
	}
}

func goStatus(p Package) status {
	if _, ok := skillAssetDirs[p.Dir]; ok {
		return status{label: "不做"}
	}
	dir := goDir(p.Dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return status{label: "未开始"}
	}
	st := status{}
	declared := false
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		st.goFiles++
		st.goLOC += strings.Count(string(data), "\n")
		if m := packageNameDecl.FindSubmatch(data); m != nil {
			if string(m[1]) != p.Name {
				st.label = fmt.Sprintf("包名不一致：%s", m[1])
				return st
			}
			declared = true
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "PARITY.md")); err == nil {
		if label, ok := parityStatus(string(data)); ok {
			st.label = label
			return st
		}
		if declared || st.goFiles > 0 {
			st.label = "缺 status"
			return st
		}
	}
	switch {
	case declared:
		st.label = "进行中"
	case st.goFiles > 0:
		st.label = "缺 PackageName"
	default:
		st.label = "未开始"
	}
	return st
}

func writeParity(pkgs []Package) error {
	var b strings.Builder
	b.WriteString("# DSH 对照报告\n\n")
	b.WriteString("> 由 `go run ./tools/dshinv` 生成，勿手改。对标 DSH v0.2.3-alpha.3。规则见 [CONVENTIONS.md](CONVENTIONS.md)。\n\n")

	counts := map[string]int{}
	type row struct {
		p  Package
		st status
	}
	groups := map[string][]row{}
	var order []string
	for _, p := range pkgs {
		st := goStatus(p)
		counts[st.label]++
		parts := strings.Split(p.Dir, "/")
		group := parts[0]
		if len(parts) > 2 {
			group = parts[0] + "/" + parts[1]
		}
		if _, ok := groups[group]; !ok {
			order = append(order, group)
		}
		groups[group] = append(groups[group], row{p, st})
	}

	labels := make([]string, 0, len(counts))
	for k := range counts {
		labels = append(labels, k)
	}
	sort.Strings(labels)
	fmt.Fprintf(&b, "共 %d 个 DSH 包：", len(pkgs))
	for i, k := range labels {
		if i > 0 {
			b.WriteString(" · ")
		}
		fmt.Fprintf(&b, "%s %d", k, counts[k])
	}
	b.WriteString("\n\n")

	devItems, devInline, devPkgs := deviationTotals(pkgs)
	fmt.Fprintf(&b, "偏差合计 %d 条（%d 个包有偏差；其中行内 `Deviations:` 写法 %d 条）。", devItems, devPkgs, devInline)
	if devInline > 0 {
		b.WriteString("行内写法应改成 `## 偏差` 小节（CONVENTIONS.md §5.1）。")
	}
	b.WriteString("\n\n")

	sort.Strings(order)
	for _, g := range order {
		fmt.Fprintf(&b, "## %s\n\n| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |\n| --- | --- | --- | ---: | --- | ---: |\n", g)
		for _, r := range groups[g] {
			face := ""
			if r.p.Host {
				face += "宿主"
			}
			if r.p.Client {
				if face != "" {
					face += "+"
				}
				face += "前端"
			}
			goLOC := ""
			if r.st.goLOC > 0 {
				goLOC = fmt.Sprint(r.st.goLOC)
			}
			fmt.Fprintf(&b, "| `%s` | `%s` | %s | %d | %s | %s |\n", r.p.Dir, r.p.Name, face, r.p.HostLOC, r.st.label, goLOC)
		}
		b.WriteString("\n")
	}
	return os.WriteFile("docs/PARITY.md", []byte(b.String()), 0o644)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "dshinv:", err)
		os.Exit(1)
	}
}

// checkParity 校验 PARITY.md 与代码事实一致（HANDOFF §7 D22，审计 2026-12-03 #5）：
//   - 已有 Go 实现的包，PARITY.md 首行必须是 `status: done|partial|skip`（CONVENTIONS.md §5.1）；
//   - 标 `status: done` 的包，PARITY.md 里不得还有未移植条目；
//   - 标 `status: done` 的包，测试里不得有以“未移植/unported”为由的 t.Skip；
//   - 已有 Go 实现（含 PackageName 声明）的包必须有 PARITY.md。
func checkParity(pkgs []Package) []string {
	var problems []string
	for _, p := range pkgs {
		if _, ok := skillAssetDirs[p.Dir]; ok {
			continue
		}
		dir := goDir(p.Dir)
		st := goStatus(p)
		parityPath := filepath.Join(dir, "PARITY.md")
		data, err := os.ReadFile(parityPath)
		if err != nil {
			if st.label == "进行中" || st.label == "缺 PackageName" || st.label == "已移植" || st.label == "部分" {
				problems = append(problems, fmt.Sprintf("%s: %s 没有 PARITY.md（CONVENTIONS.md §1 要求每个包都有）", p.Dir, st.label))
			}
			continue
		}
		if st.label == "缺 status" {
			problems = append(problems, fmt.Sprintf("%s: PARITY.md 首行必须是 `status: done|partial|skip`（CONVENTIONS.md §5.1）", p.Dir))
			continue
		}
		if st.label != "已移植" {
			continue
		}
		if items := unportedItems(string(data)); len(items) > 0 {
			problems = append(problems, fmt.Sprintf("%s: PARITY 标 done 但仍列未移植项：%s", p.Dir, strings.Join(items, "；")))
		}
		if skips := unportedSkips(dir); len(skips) > 0 {
			problems = append(problems, fmt.Sprintf("%s: PARITY 标 done 但测试里有未移植原因跳过：%s", p.Dir, strings.Join(skips, "；")))
		}
	}
	sort.Strings(problems)
	return problems
}

// isUnportedHeading 判断一行是否是“未移植 / not ported”一节的标题。
// 带豁免标记的标题不算：`非宿主行为`/`not host behavior`（浏览器 spec、TS 类型断言、
// 代码生成检查等本来就不移植）以及 `后续波次`/`later wave`（已在 HANDOFF 计划里排期）。
func isUnportedHeading(line string) bool {
	trimmed := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#"))
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(strings.TrimSpace(line), "#") {
		return false
	}
	if !containsAny(lower, "未移植", "not ported", "unported") {
		return false
	}
	if containsAny(lower, "非宿主行为", "not host behavior", "browser", "前端", "type-test", "代码生成") {
		return false
	}
	return true
}

func containsAny(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

// unportedItems 返回未移植一节里仍列着条目的标题（空一节或用“无”占位算作已清空）。
func unportedItems(parity string) []string {
	var found []string
	lines := strings.Split(parity, "\n")
	for i := 0; i < len(lines); i++ {
		if !isUnportedHeading(lines[i]) {
			continue
		}
		heading := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(lines[i]), "#"))
		items := 0
		for j := i + 1; j < len(lines); j++ {
			line := strings.TrimSpace(lines[j])
			if strings.HasPrefix(line, "#") {
				break
			}
			if line == "" || strings.HasPrefix(line, "|") {
				continue
			}
			lower := strings.ToLower(line)
			if lower == "无" || lower == "无。" || lower == "none" || lower == "none." || lower == "n/a" || lower == "（无）" || lower == "(none)" {
				continue
			}
			if strings.HasPrefix(line, "-") || strings.HasPrefix(line, "*") || regexp.MustCompile(`^\d+[.)]`).MatchString(line) {
				items++
			}
		}
		if items > 0 {
			found = append(found, fmt.Sprintf("%q 有 %d 条", heading, items))
		}
	}
	return found
}

// isDeviationHeading 判断一行是否是“偏差 / deviations”一节的标题。
func isDeviationHeading(line string) bool {
	if !strings.HasPrefix(strings.TrimSpace(line), "#") {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")))
	return strings.Contains(lower, "偏差") || strings.Contains(lower, "deviation")
}

// inlineDeviations 匹配行内 `Deviations:` 标记（2026-12-03 前的旧写法，见 CONVENTIONS.md §5.1 第 4 条）。
var inlineDeviations = regexp.MustCompile(`^\s*(?:\*\*|__)?Deviations:(?:\*\*|__)?\s*$`)

var numberedItem = regexp.MustCompile(`^\d+[.)]`)

func isListItem(line string) bool {
	return strings.HasPrefix(line, "-") || strings.HasPrefix(line, "*") || numberedItem.MatchString(line)
}

// deviationStats 返回 PARITY.md 里偏差条目的总数，以及其中来自行内 `Deviations:` 标记的条数。
// 统计同时认 `## 偏差` / `## Deviations` 小节与行内标记：只按标题扫会把行内整段漏掉
// （CONVENTIONS.md §5.1 第 4 条，只用于统计一致性，不参与失败判定）。
func deviationStats(parity string) (items, inline int) {
	lines := strings.Split(parity, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if isDeviationHeading(line) {
			for j := i + 1; j < len(lines); j++ {
				next := strings.TrimSpace(lines[j])
				if strings.HasPrefix(next, "#") {
					break
				}
				if isListItem(next) {
					items++
				}
			}
			continue
		}
		if !inlineDeviations.MatchString(line) {
			continue
		}
		// 行内标记后面直接跟列表，遇到空行或标题即结束。
		for j := i + 1; j < len(lines); j++ {
			next := strings.TrimSpace(lines[j])
			if next == "" || strings.HasPrefix(next, "#") {
				break
			}
			if isListItem(next) {
				items++
				inline++
			}
		}
	}
	return items, inline
}

// deviationTotals 汇总全部包的偏差条目（跳过技能资产：它们本来就不写 PARITY.md）。
func deviationTotals(pkgs []Package) (items, inline, packages int) {
	for _, p := range pkgs {
		if _, ok := skillAssetDirs[p.Dir]; ok {
			continue
		}
		data, err := os.ReadFile(filepath.Join(goDir(p.Dir), "PARITY.md"))
		if err != nil {
			continue
		}
		n, k := deviationStats(string(data))
		items += n
		inline += k
		if n > 0 {
			packages++
		}
	}
	return items, inline, packages
}

// unportedSkips 返回以“未移植/unported”为由的 t.Skip 位置（说明测试自己承认未移植）。
func unportedSkips(dir string) []string {
	var hits []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if !strings.Contains(line, "t.Skip") {
				continue
			}
			context := line
			if i > 0 {
				context += " " + lines[i-1]
			}
			lower := strings.ToLower(context)
			if strings.Contains(lower, "unported") || strings.Contains(context, "未移植") {
				hits = append(hits, fmt.Sprintf("%s:%d", filepath.ToSlash(path), i+1))
			}
		}
		return nil
	})
	return hits
}
