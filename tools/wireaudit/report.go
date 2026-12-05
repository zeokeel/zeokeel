// Report rendering for the wire audit: docs/WIRE-AUDIT.md.
package main

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

type paramDiff struct {
	Kind   string // "count", "name", "wire", "lookup"
	Pos    int    // 1-based parameter position, 0 for the whole list
	Detail string
}

type pair struct {
	dsh         *dshMethod
	goSide      *goMethod
	paramDiffs  []paramDiff
	resultDiffs []shapeDiff
	skipped     []string
	// transportDiff records a unary/stream mismatch, which no field comparison
	// would reveal.
	transportDiff string
}

// hard reports a difference that breaks the wire contract: the browser would
// reject the value, or a parameter no longer matches what it sends.
func (p *pair) hard() bool {
	if len(p.paramDiffs) > 0 || p.transportDiff != "" {
		return true
	}
	for _, d := range p.resultDiffs {
		if !d.Soft {
			return true
		}
	}
	return false
}

func (p *pair) anyDiff() bool {
	return len(p.paramDiffs) > 0 || len(p.resultDiffs) > 0 || p.transportDiff != ""
}

func (p *pair) hardResultDiffs() []shapeDiff { return filterDiffs(p.resultDiffs, false) }
func (p *pair) softResultDiffs() []shapeDiff { return filterDiffs(p.resultDiffs, true) }

func filterDiffs(diffs []shapeDiff, soft bool) []shapeDiff {
	var out []shapeDiff
	for _, d := range diffs {
		if d.Soft == soft {
			out = append(out, d)
		}
	}
	return out
}

type section struct {
	pkg     string
	goDirs  map[string]bool
	pairs   []*pair
	dshOnly []*dshMethod
	goOnly  []*goMethod
}

func (s *section) hardPairs() []*pair    { return filterPairs(s.pairs, 0) }
func (s *section) softPairs() []*pair    { return filterPairs(s.pairs, 1) }
func (s *section) cleanPairs() []*pair   { return filterPairs(s.pairs, 2) }
func (s *section) skippedPairs() []*pair { return filterPairs(s.pairs, 3) }

func filterPairs(pairs []*pair, kind int) []*pair {
	var out []*pair
	for _, p := range pairs {
		switch kind {
		case 0:
			if p.hard() {
				out = append(out, p)
			}
		case 1:
			if !p.hard() && p.anyDiff() {
				out = append(out, p)
			}
		case 2:
			if !p.anyDiff() && len(p.skipped) == 0 && len(p.goSide.Notes) == 0 {
				out = append(out, p)
			}
		case 3:
			if !p.anyDiff() && (len(p.skipped) > 0 || len(p.goSide.Notes) > 0) {
				out = append(out, p)
			}
		}
	}
	return out
}

type auditResult struct {
	sections       []*section
	problems       []dshProblem
	dshMethods     int
	dshPackages    int
	goMethods      int
	goPackages     int
	pairs          int
	hard           int
	soft           int
	dshOnly        int
	goOnly         int
	unanalyzable   int
	zodFallbacks   int
	dshUnresolved  int
	goUnresolved   int
	paramsCompared int
	// dshOnlyInUnported counts DSH-only endpoints whose package has no Go
	// directory at all; the rest are missing methods in ported packages.
	dshOnlyInUnported int
	dshOnlyMissing    int
}

// audit joins the two sides and classifies every endpoint.
func audit(dshMethods []*dshMethod, goMethods []*goMethod, problems []dshProblem, implemented map[string]string) *auditResult {
	res := &auditResult{problems: problems}
	dshPackages := map[string]bool{}
	for _, m := range dshMethods {
		dshPackages[m.Package] = true
		if len(m.ZodFallbacks) > 0 {
			res.zodFallbacks++
		}
		if !m.Result.isComparable() {
			res.dshUnresolved++
		}
	}
	res.dshPackages = len(dshPackages)
	res.dshMethods = len(dshMethods)

	goPackages := map[string]bool{}
	for _, m := range goMethods {
		goPackages[m.Dir] = true
		res.paramsCompared += len(m.Params)
		if !m.Result.isComparable() {
			res.goUnresolved++
		}
	}
	res.goPackages = len(goPackages)
	res.goMethods = len(goMethods)

	dshByEndpoint := map[string][]*dshMethod{}
	for _, m := range dshMethods {
		dshByEndpoint[m.Endpoint] = append(dshByEndpoint[m.Endpoint], m)
	}
	goByEndpoint := map[string][]*goMethod{}
	for _, m := range goMethods {
		goByEndpoint[m.Endpoint] = append(goByEndpoint[m.Endpoint], m)
	}

	sections := map[string]*section{}
	sectionFor := func(pkg string) *section {
		s, ok := sections[pkg]
		if !ok {
			s = &section{pkg: pkg, goDirs: map[string]bool{}}
			sections[pkg] = s
		}
		return s
	}

	var endpoints []string
	for endpoint := range dshByEndpoint {
		endpoints = append(endpoints, endpoint)
	}
	for endpoint := range goByEndpoint {
		if _, ok := dshByEndpoint[endpoint]; !ok {
			endpoints = append(endpoints, endpoint)
		}
	}
	sort.Strings(endpoints)

	for _, endpoint := range endpoints {
		dshList := dshByEndpoint[endpoint]
		goList := goByEndpoint[endpoint]
		sort.Slice(dshList, func(i, j int) bool { return dshList[i].Package < dshList[j].Package })
		sort.Slice(goList, func(i, j int) bool { return goList[i].File < goList[j].File })
		n := len(dshList)
		if len(goList) > n {
			n = len(goList)
		}
		for i := 0; i < n; i++ {
			var dm *dshMethod
			var gm *goMethod
			if i < len(dshList) {
				dm = dshList[i]
			}
			if i < len(goList) {
				gm = goList[i]
			}
			switch {
			case dm != nil && gm != nil:
				p := &pair{dsh: dm, goSide: gm}
				if dm.Mode != gm.Mode {
					p.transportDiff = "调用种类不同：DSH " + dm.Mode + "，Go " + gm.Mode
				}
				p.paramDiffs = compareParams(dm.Params, gm.Params)
				p.resultDiffs = compareResults(dm.Result, gm.Result, &p.skipped)
				s := sectionFor(dm.Package)
				s.goDirs[gm.Dir] = true
				s.pairs = append(s.pairs, p)
				res.pairs++
				switch {
				case p.hard():
					res.hard++
				case p.anyDiff():
					res.soft++
				}
				if len(p.skipped) > 0 || len(gm.Notes) > 0 {
					res.unanalyzable++
				}
				for _, note := range gm.Notes {
					res.problems = append(res.problems, dshProblem{
						File:   fmt.Sprintf("%s:%d", gm.File, gm.Line),
						Reason: endpoint + "：" + note,
					})
				}
				if dm.Package != gm.PackageName && gm.PackageName != "" {
					res.problems = append(res.problems, dshProblem{
						File:   fmt.Sprintf("%s:%d", gm.File, gm.Line),
						Reason: endpoint + "：DSH 描述符属于 " + dm.Package + "，Go 注册在 " + gm.PackageName,
					})
				}
			case dm != nil:
				s := sectionFor(dm.Package)
				s.dshOnly = append(s.dshOnly, dm)
				res.dshOnly++
				if _, ok := implemented[dm.Package]; ok {
					res.dshOnlyMissing++
				} else {
					res.dshOnlyInUnported++
				}
			case gm != nil:
				pkg := gm.PackageName
				if pkg == "" {
					pkg = "(未声明 PackageName) " + gm.Dir
				}
				s := sectionFor(pkg)
				s.goDirs[gm.Dir] = true
				s.goOnly = append(s.goOnly, gm)
				res.goOnly++
			}
		}
	}

	for _, s := range sections {
		res.sections = append(res.sections, s)
	}
	sort.Slice(res.sections, func(i, j int) bool { return res.sections[i].pkg < res.sections[j].pkg })
	return res
}

// compareParams compares the ordered business parameters. The wire name is what
// the browser sends, so both the source name and the wire name must match.
func compareParams(dsh []dshParam, goSide []goParam) []paramDiff {
	var diffs []paramDiff
	if len(dsh) != len(goSide) {
		diffs = append(diffs, paramDiff{
			Kind:   "count",
			Detail: fmt.Sprintf("参数数量不同：DSH %d %s，Go %d %s", len(dsh), formatDSHParams(dsh), len(goSide), formatGoParams(goSide)),
		})
	}
	for i := 0; i < len(dsh) && i < len(goSide); i++ {
		d, g := dsh[i], goSide[i]
		switch {
		case d.Name != g.Name:
			diffs = append(diffs, paramDiff{
				Kind:   "name",
				Pos:    i + 1,
				Detail: fmt.Sprintf("第 %d 个参数名不同：DSH %q，Go %q", i+1, d.Name, g.Name),
			})
		case d.wireName() != g.Wire && g.Wire != "":
			diffs = append(diffs, paramDiff{
				Kind:   "wire",
				Pos:    i + 1,
				Detail: fmt.Sprintf("第 %d 个参数 %q 的 wire 名不同：DSH %q，Go %q", i+1, d.Name, d.wireName(), g.Wire),
			})
		}
		if (d.Source == "lookup") != (g.Lookup != "") {
			diffs = append(diffs, paramDiff{
				Kind:   "lookup",
				Pos:    i + 1,
				Detail: fmt.Sprintf("第 %d 个参数 %q 的解析方式不同：DSH source=%q，Go lookup=%q", i+1, d.Name, d.Source, g.Lookup),
			})
		}
	}
	return diffs
}

func compareResults(dsh, goSide *shape, skipped *[]string) []shapeDiff {
	return compareShapes("", dsh, goSide, skipped, 0, false)
}

func formatDSHParams(params []dshParam) string {
	parts := make([]string, 0, len(params))
	for _, p := range params {
		name := p.Name
		if w := p.wireName(); w != name {
			name += "→" + w
		}
		if p.Source == "lookup" {
			name = "lookup " + name
		}
		parts = append(parts, name)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func formatGoParams(params []goParam) string {
	parts := make([]string, 0, len(params))
	for _, p := range params {
		name := p.Name
		if p.Wire != "" && p.Wire != name {
			name += "→" + p.Wire
		}
		if p.Lookup != "" {
			name = "lookup " + name
		}
		parts = append(parts, name)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// renderReport writes docs/WIRE-AUDIT.md.
func renderReport(res *auditResult) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("# WIRE-AUDIT：DSH ↔ ZeoKeel 线协议审计")
	line("")
	line("> **生成物，勿手改。** 生成命令：`go run ./tools/wireaudit`（或 `make wire-audit`）。")
	line("> DSH 侧依据 `frontend/node_modules/@deepseek-ai/<pkg>/lib/typert.remote-client.js` 与 `typert.host.js`")
	line("> 里的 `createTypertRemoteInfo` 描述符（docs/PORTING.md §5 规定的线格式最终依据）：")
	line("> 参数顺序与 wire 名、结果 JSON Schema 都从描述符原文读出；描述符没有 `jsonSchema` 时")
	line("> （生成器写了 `jsonSchemaError`）改读同一文件里该值对应的 zod schema 常量。")
	line("> Go 侧是 `packages/**` 里 `gateway.Unary` / `gateway.Stream` 的注册与参数/结果结构体（ast 静态扫描，不构建、不运行）。")
	line("")
	line("证据写法：DSH 列是相对包目录的 `lib/…:行`（方法是该 endpoint 在描述符里的行），Go 列是仓库相对路径 `文件:行`（注册调用所在行）。")
	line("")
	line("## 结论")
	line("")
	line("| 项 | 数量 |")
	line("| --- | --- |")
	line("| DSH 包（含 Typert 描述符） | %d |", res.dshPackages)
	line("| DSH Remote 方法（client 与 host 合并后） | %d |", res.dshMethods)
	line("| 其中结果/参数形状取自 zod（无 jsonSchema） | %d |", res.zodFallbacks)
	line("| Go 包（有注册） | %d |", res.goPackages)
	line("| Go Remote 注册 | %d |", res.goMethods)
	line("| 两边都有（按 `命名空间/方法` 配对） | %d |", res.pairs)
	line("| **两边都有但线格式不同（门槛拦截）** | **%d** |", res.hard)
	line("| 仅提示的差异（不拦截，见下文） | %d |", res.soft)
	line("| 仅 DSH 有 | %d |", res.dshOnly)
	line("| ├ 包根本没有 Go 实现（未移植） | %d |", res.dshOnlyInUnported)
	line("| └ 包已移植、缺这些方法 | %d |", res.dshOnlyMissing)
	line("| 仅 Go 有 | %d |", res.goOnly)
	line("| 比对了参数的 Go 注册（累计参数个数） | %d 个方法 / %d 个参数 |", res.pairs, res.paramsCompared)
	line("| 形状无法完整比对（一侧静态不可知） | %d |", res.unanalyzable)
	line("| DSH 方法结果形状非结构化（联合/opaque/无 schema） | %d |", res.dshUnresolved)
	line("| Go 注册结果形状无法静态解析（`any`/接口/自定义 `MarshalJSON`） | %d |", res.goUnresolved)
	line("")
	line("退出码：拦截项 > 0 时返回 1；`-strict` 时提示项也返回 1。扫描/解析错误返回 2。")
	line("")

	var hard, soft []*pair
	for _, s := range res.sections {
		hard = append(hard, s.hardPairs()...)
		soft = append(soft, s.softPairs()...)
	}
	sortPairsBySeverity(hard)
	sortPairsBySeverity(soft)

	line("## 拦截项：线格式不同（共 %d）", len(hard))
	line("")
	if len(hard) == 0 {
		line("无。所有两边都有的方法，参数顺序/wire 名与结果字段都能对上。")
		line("")
	} else {
		line("| # | 包 | endpoint | 差异（参数） | 差异（结果） | DSH 证据 | Go 证据 |")
		line("| --- | --- | --- | --- | --- | --- | --- |")
		for i, p := range hard {
			line("| %d | %s | `%s` | %s | %s | %s | %s |",
				i+1,
				shortPackage(p.dsh.Package),
				p.dsh.Endpoint,
				cell(joinNonEmpty(p.transportDiff, paramSummary(p.paramDiffs))),
				cell(resultSummary(p.hardResultDiffs())),
				cell("`"+shortLib(p.dsh.LibFile)+":"+fmt.Sprint(p.dsh.LibLine)+"`"),
				cell("`"+p.goSide.File+":"+fmt.Sprint(p.goSide.Line)+"`"))
		}
		line("")
	}

	line("## 提示项：不改变校验结果的差异（共 %d）", len(soft))
	line("")
	if len(soft) == 0 {
		line("无。")
		line("")
	} else {
		line("这些是「多一个键」「少一个可选键」：浏览器侧的 zod 校验仍然通过，但两边并不逐字段一致，")
		line("补实现或补字段之前先看这里的清单。")
		line("")
		line("| # | 包 | endpoint | 差异 | 结论 | DSH 证据 | Go 证据 |")
		line("| --- | --- | --- | --- | --- | --- | --- |")
		for i, p := range soft {
			line("| %d | %s | `%s` | %s | %s | %s | %s |",
				i+1,
				shortPackage(p.dsh.Package),
				p.dsh.Endpoint,
				cell(resultSummary(p.softResultDiffs())),
				cell(hintVerdict(p.dsh.Endpoint)),
				cell("`"+shortLib(p.dsh.LibFile)+":"+fmt.Sprint(p.dsh.LibLine)+"`"),
				cell("`"+p.goSide.File+":"+fmt.Sprint(p.goSide.Line)+"`"))
		}
		line("")
		renderVerifiedHints(&b, soft)
	}

	renderDSHOnlyInventory(&b, res)

	line("## 按包对照")
	line("")
	for _, s := range res.sections {
		renderSection(&b, s)
	}

	line("## 无法静态解析 / 其它提示")
	line("")
	if len(res.problems) == 0 {
		line("无。")
		line("")
	} else {
		sorted := append([]dshProblem(nil), res.problems...)
		sort.Slice(sorted, func(i, j int) bool {
			if sorted[i].File != sorted[j].File {
				return sorted[i].File < sorted[j].File
			}
			return sorted[i].Reason < sorted[j].Reason
		})
		line("| 位置 | 说明 |")
		line("| --- | --- |")
		seen := map[string]bool{}
		for _, p := range sorted {
			key := p.File + "\x00" + p.Reason
			if seen[key] {
				continue
			}
			seen[key] = true
			line("| `%s` | %s |", p.File, cell(p.Reason))
		}
		line("")
	}

	line("## 比对规则")
	line("")
	line("- **配对**：两边都以 `命名空间/方法` 为线身份（与包归属无关），同名的按文件排序逐一配对，多出来的算「仅某一边有」。")
	line("  Go 侧把命名空间写成函数参数（`gateway.Unary(service, …)`）时，若同包 DSH 描述符里恰有同名方法，则用它的命名空间补全并记为「推断」，不当作静态事实。")
	line("- **种类**：DSH 的 `mode`（unary / stream）必须与 Go 的 `gateway.Unary` / `gateway.Stream` 一致。")
	line("- **参数**：按顺序比较 `name` 与 wire 名（Go 的 `wire=` 标签，lookup 参数的 wire 取自 `gateway.LookupDefinition`），并比较是否为 lookup 参数。数量、顺序、任一名称不同都算拦截项。")
	line("- **结果**：递归比较字段名集合（JSON 字段顺序不影响线格式）、primitive 类型，以及「必填/可缺省」。`T | null` 按 `T` 比较；`oneOf` 只有一个非 null 分支时同样按该分支比较。")
	line("  - 拦截项：DSH 必有而 Go 没有的字段、Go 标了 `omitempty` 的必填字段、DSH `additionalProperties:false` 时多出的 Go 字段、种类或 primitive 类型不同、DSH 联合类型某一分支的必有字段 Go 未覆盖。")
	line("  - 提示项：DSH 可缺省而 Go 总是发送、Go 多出的字段（DSH 结构允许额外键）、DSH 联合分支里可缺省的字段 Go 未覆盖、联合分支内的「必填但 Go 标 omitempty」。")
	line("- **不判差异**：任一侧形状静态不可知（`any`、`json.RawMessage`、外部类型、自定义 `MarshalJSON`、递归类型、嵌套深于 14 层、`z.record`/`z.instanceof` 等）时，该分支只记录到「无法静态解析」，绝不当作「没有字段」。")
	line("- 本工具只读：不构建、不运行、不写产品代码，唯一输出是本文件。")
	line("")
	return b.String()
}

func renderSection(b *strings.Builder, s *section) {
	line := func(format string, args ...any) { fmt.Fprintf(b, format+"\n", args...) }

	var goDirs []string
	for d := range s.goDirs {
		goDirs = append(goDirs, d)
	}
	sort.Strings(goDirs)
	line("### `%s`", s.pkg)
	line("")
	if len(goDirs) > 0 {
		quoted := make([]string, 0, len(goDirs))
		for _, d := range goDirs {
			quoted = append(quoted, "`"+d+"/`")
		}
		line("Go 实现：%s", strings.Join(quoted, "、"))
	} else {
		line("Go 实现：**无**（该包没有任何 Remote 注册）")
	}
	line("")

	if hard := s.hardPairs(); len(hard) > 0 {
		line("**拦截项（%d）**", len(hard))
		line("")
		line("| endpoint | 差异 | DSH 证据 | Go 证据 |")
		line("| --- | --- | --- | --- |")
		for _, p := range hard {
			var details []string
			if p.transportDiff != "" {
				details = append(details, p.transportDiff)
			}
			for _, d := range p.paramDiffs {
				details = append(details, d.Detail)
			}
			for _, d := range p.hardResultDiffs() {
				details = append(details, detailWithPath(d))
			}
			line("| `%s` | %s | %s | %s |",
				p.dsh.Endpoint,
				cell(strings.Join(details, "；")),
				cell("`"+shortLib(p.dsh.LibFile)+":"+fmt.Sprint(p.dsh.LibLine)+"`"),
				cell("`"+p.goSide.File+":"+fmt.Sprint(p.goSide.Line)+"`"))
		}
		line("")
	}
	if soft := s.softPairs(); len(soft) > 0 {
		line("**提示项（%d）**", len(soft))
		line("")
		line("| endpoint | 差异 | DSH 证据 | Go 证据 |")
		line("| --- | --- | --- | --- |")
		for _, p := range soft {
			line("| `%s` | %s | %s | %s |",
				p.dsh.Endpoint,
				cell(resultSummary(p.softResultDiffs())),
				cell("`"+shortLib(p.dsh.LibFile)+":"+fmt.Sprint(p.dsh.LibLine)+"`"),
				cell("`"+p.goSide.File+":"+fmt.Sprint(p.goSide.Line)+"`"))
		}
		line("")
	}
	if clean := s.cleanPairs(); len(clean) > 0 {
		line("一致（%d）：%s", len(clean), endpointList(clean))
		line("")
	}
	if skipped := s.skippedPairs(); len(skipped) > 0 {
		line("部分一致、部分无法静态比对（%d）：", len(skipped))
		line("")
		line("| endpoint | 未比对的部分 | DSH 证据 | Go 证据 |")
		line("| --- | --- | --- | --- |")
		for _, p := range skipped {
			why := append([]string{}, p.skipped...)
			why = append(why, p.goSide.Notes...)
			line("| `%s` | %s | %s | %s |",
				p.dsh.Endpoint,
				cell(strings.Join(why, "；")),
				cell("`"+shortLib(p.dsh.LibFile)+":"+fmt.Sprint(p.dsh.LibLine)+"`"),
				cell("`"+p.goSide.File+":"+fmt.Sprint(p.goSide.Line)+"`"))
		}
		line("")
	}
	if len(s.dshOnly) > 0 {
		line("**仅 DSH 有（Go 未实现，%d）**", len(s.dshOnly))
		line("")
		line("| endpoint | 种类 | 参数 | 结果 | DSH 证据 |")
		line("| --- | --- | --- | --- | --- |")
		for _, m := range s.dshOnly {
			line("| `%s` | %s | %s | %s | %s |",
				m.Endpoint, m.Mode, cell(formatDSHParams(m.Params)), cell(m.Result.describe()),
				cell("`"+shortLib(m.LibFile)+":"+fmt.Sprint(m.LibLine)+"`"))
		}
		line("")
	}
	if len(s.goOnly) > 0 {
		line("**仅 Go 有（DSH 没有该 endpoint，%d）**", len(s.goOnly))
		line("")
		line("| endpoint | 种类 | 参数 | 结果 | Go 证据 |")
		line("| --- | --- | --- | --- | --- |")
		for _, m := range s.goOnly {
			line("| `%s` | %s | %s | %s | %s |",
				m.Endpoint, m.Mode, cell(formatGoParams(m.Params)), cell(m.Result.describe()),
				cell("`"+m.File+":"+fmt.Sprint(m.Line)+"`"))
		}
		line("")
	}
}

func sortPairsBySeverity(pairs []*pair) {
	sort.SliceStable(pairs, func(i, j int) bool {
		wi := len(pairs[i].paramDiffs)*3 + len(pairs[i].resultDiffs)
		wj := len(pairs[j].paramDiffs)*3 + len(pairs[j].resultDiffs)
		if pairs[i].transportDiff != "" {
			wi += 10
		}
		if pairs[j].transportDiff != "" {
			wj += 10
		}
		if wi != wj {
			return wi > wj
		}
		if pairs[i].dsh.Package != pairs[j].dsh.Package {
			return pairs[i].dsh.Package < pairs[j].dsh.Package
		}
		return pairs[i].dsh.Endpoint < pairs[j].dsh.Endpoint
	})
}

func detailWithPath(d shapeDiff) string {
	if d.Path == "" {
		return d.Detail
	}
	return d.Path + "：" + d.Detail
}

func endpointList(pairs []*pair) string {
	names := make([]string, 0, len(pairs))
	for _, p := range pairs {
		names = append(names, "`"+p.dsh.Endpoint+"`")
	}
	return strings.Join(names, "、")
}

func paramSummary(diffs []paramDiff) string {
	if len(diffs) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(diffs))
	for _, d := range diffs {
		parts = append(parts, d.Detail)
	}
	return strings.Join(parts, "；")
}

func resultSummary(diffs []shapeDiff) string {
	if len(diffs) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(diffs))
	for _, d := range diffs {
		parts = append(parts, detailWithPath(d))
	}
	return strings.Join(parts, "；")
}

// shortPackage drops the npm scope for table cells.
func shortPackage(pkg string) string {
	return strings.TrimPrefix(pkg, "@deepseek-ai/")
}

// shortLib shortens a descriptor path to lib/<file>.
func shortLib(rel string) string {
	if i := strings.LastIndex(rel, "/lib/"); i >= 0 {
		return rel[i+1:]
	}
	return rel
}

// cell escapes a Markdown table cell.
func cell(s string) string {
	if s == "" {
		return "—"
	}
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

func joinNonEmpty(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" && p != "—" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return "—"
	}
	return strings.Join(out, "；")
}

// verifiedHint is one audited soft difference whose runtime shape was checked
// against a live DSH host. The audit leaves the hint in place (the descriptor
// really is looser than the implementation) but records the verdict and the
// packet evidence instead of an open question.
type verifiedHint struct {
	endpoint string
	verdict  string
	// evidence lists the captured request/response lines, indented as a fenced
	// block in the report.
	evidence []string
}

// verifiedHints is the runtime-verified set. Commands used to capture it
// (2026-12-03, loopback only):
//
//	DSH     node frontend/node_modules/@deepseek-ai/dsh/lib/bin.js --profile web --no-open --port 3411
//	ZeoKeel .local/bin/zeokeel web --no-open --port 3422
//
// then login with the printed token URL and POST /api/<endpoint>. For
// account/getProfile the profile path needs a grant, so both hosts ran with
// `.credentials.yaml` holding `{version:1, token, issuer}` and a loopback
// platformOrigin stub that answers GET /auth-api/v0/users/current.
var verifiedHints = []verifiedHint{
	{
		endpoint: "agentPresets/list",
		verdict:  "已知非差异：DSH 运行时确实发送 `order`（描述符里可缺省只是 zod 更宽松）",
		evidence: []string{
			`POST /api/agentPresets/list  {"args":{}}`,
			`DSH     {"presets":[{"id":"standard","order":1,"isDefault":true},{"id":"ptc","order":2,"isDefault":false},{"id":"minimal","order":3,"isDefault":false},{"id":"cordis","order":4,"isDefault":false}]}`,
			`ZeoKeel {"presets":[{"id":"standard","order":1,"isDefault":true},{"id":"ptc","order":2,"isDefault":false},{"id":"minimal","order":3,"isDefault":false},{"id":"cordis","order":4,"isDefault":false}]}`,
			`结论：空 home 首屏轨迹与本次两侧回环调用逐字节一致，order 与 isDefault 都对得上；提示项来自 zod 描述符的可选标记，实现并不会省略该字段。`,
			`旁证：testdata/dsh/boot-empty-home.ndjson:17/42/44（DSH 参考轨迹）也带 order。`,
			`原始报文：testdata/dsh/wire-live-capture-2026-12-03.json。`,
		},
	},
	{
		endpoint: "account/getProfile",
		verdict:  "已知非差异：DSH 运行时确实发送 `avatarUrl`（无图片时为 `null`）",
		evidence: []string{
			`POST /api/account/getProfile  {"client":{"version":"0.0.0-capture","locale":"en-US","timezoneOffsetSeconds":28800}}`,
			`有图片（stub 返回 id_profile.picture="https://img.example.test/a.png"）：`,
			`DSH     {"status":"ready","value":{"id":"u-1","avatarUrl":"https://img.example.test/a.png","name":"Alice","contact":"13800000000"}}`,
			`ZeoKeel {"status":"ready","value":{"id":"u-1","name":"Alice","contact":"13800000000","avatarUrl":"https://img.example.test/a.png"}}`,
			`无图片（id_profile 只有 name）：`,
			`DSH     {"status":"ready","value":{"id":"u-1","avatarUrl":null,"name":"Alice","contact":"13800000000"}}`,
			`ZeoKeel {"status":"ready","value":{"id":"u-1","name":"Alice","contact":"13800000000","avatarUrl":null}}`,
			`未登录（空 home，无 grant）：两边都是 {"ok":true,"value":null}，逐字节一致。`,
			`结论：字段集合与取值一致，只有 JSON 对象键顺序不同（前端不依赖顺序；写盘顺序不涉及 Remote 结果）。DSH 源码 details.ts:32 是 avatarUrl: identity?.picture || null，恒定发送。`,
			`原始报文：testdata/dsh/wire-live-capture-2026-12-03.json。`,
		},
	},
}

// hintVerdict returns the runtime verdict for one soft-difference endpoint.
func hintVerdict(endpoint string) string {
	for _, hint := range verifiedHints {
		if hint.endpoint == endpoint {
			return hint.verdict
		}
	}
	return "待核对"
}

// renderVerifiedHints writes the 已核对 section for the hints that have a
// runtime verdict, with the captured packet snippets.
func renderVerifiedHints(b *strings.Builder, soft []*pair) {
	line := func(format string, args ...any) { fmt.Fprintf(b, format+"\n", args...) }
	var matched []*pair
	for _, p := range soft {
		if hintVerdict(p.dsh.Endpoint) != "待核对" {
			matched = append(matched, p)
		}
	}
	if len(matched) == 0 {
		return
	}
	line("## 已核对（运行时抓包）：%d 条提示项均为已知非差异", len(matched))
	line("")
	line("方法：起真实 web profile（DSH 0.2.3-alpha.3 与 ZeoKeel 各一份，独立 home），用令牌登录后直接")
	line("`POST /api/<方法>` 取原始报文；`account/getProfile` 另用 `.credentials.yaml` 的 grant + 本机回环")
	line("platform 桩提供有/无头像两种资料。下面是抓到的报文（已省略 rpcId 外壳）。")
	line("")
	for _, p := range matched {
		for _, hint := range verifiedHints {
			if hint.endpoint != p.dsh.Endpoint {
				continue
			}
			line("### `%s`", hint.endpoint)
			line("")
			line("%s", hint.verdict)
			line("")
			line("```text")
			for _, row := range hint.evidence {
				line("%s", row)
			}
			line("```")
			line("")
		}
	}
}

// policySkippedRemote lists packages whose PARITY status is partial but whose
// remaining Remote methods are themselves a decision not to port (D5/D6), so a
// DSH-only endpoint there is not a gap.
var policySkippedRemote = map[string]string{
	"dsh-cordis-host-runner": "D5 动态 Cordis 运行器（该包 partial 只因非 D5 部分已补齐）",
}

// parityStatuses reads the package status column of docs/PARITY.md (generated
// by tools/dshinv): package name -> 不做 / 已移植 / 部分 / 进行中 / 未开始.
func parityStatuses() map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile("docs/PARITY.md")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		fields := strings.Split(line, "|")
		if len(fields) < 7 {
			continue
		}
		// Descriptors name packages without the npm scope, so key by that short
		// name; the table carries the scoped one.
		name := strings.TrimPrefix(strings.Trim(strings.TrimSpace(fields[2]), "`"), "@deepseek-ai/")
		status := strings.TrimSpace(fields[5])
		if name != "" && status != "" {
			out[name] = status
		}
	}
	return out
}

// renderDSHOnlyInventory writes the DSH-only endpoints grouped by package,
// split into the packages deliberately not ported (D5/D6) and the real gaps
// inside ported packages, so the 136 count is actionable instead of a number.
func renderDSHOnlyInventory(b *strings.Builder, res *auditResult) {
	line := func(format string, args ...any) { fmt.Fprintf(b, format+"\n", args...) }
	statuses := parityStatuses()
	type group struct {
		pkg    string
		status string
		items  []*dshMethod
	}
	var skipped, gaps, unknown []group
	for _, s := range res.sections {
		if len(s.dshOnly) == 0 {
			continue
		}
		short := strings.TrimPrefix(s.pkg, "@deepseek-ai/")
		status, ok := statuses[short]
		if !ok {
			status = statuses[s.pkg]
		}
		g := group{pkg: s.pkg, status: status, items: s.dshOnly}
		if reason, policy := policySkippedRemote[short]; policy {
			g.status = "不做（" + reason + "）"
			skipped = append(skipped, g)
			continue
		}
		switch status {
		case "不做":
			skipped = append(skipped, g)
		case "", "未开始", "未知":
			unknown = append(unknown, g)
		default:
			gaps = append(gaps, g)
		}
	}
	sortGroups := func(list []group) {
		sort.Slice(list, func(i, j int) bool { return list[i].pkg < list[j].pkg })
		for _, g := range list {
			sort.Slice(g.items, func(a, c int) bool { return g.items[a].Endpoint < g.items[c].Endpoint })
		}
	}
	sortGroups(skipped)
	sortGroups(gaps)
	sortGroups(unknown)
	count := func(list []group) (pkgs, methods int) {
		for _, g := range list {
			pkgs++
			methods += len(g.items)
		}
		return
	}
	renderGroup := func(title string, list []group) {
		pkgs, methods := count(list)
		line("### %s：%d 包 / %d 方法", title, pkgs, methods)
		line("")
		if len(list) == 0 {
			line("无。")
			line("")
			return
		}
		line("| 包 | 状态 | 方法（`命名空间/方法`） |")
		line("| --- | --- | --- |")
		for _, g := range list {
			var endpoints []string
			for _, m := range g.items {
				endpoints = append(endpoints, "`"+m.Endpoint+"`")
			}
			status := g.status
			if status == "" {
				status = "未知"
			}
			line("| %s | %s | %s |", shortPackage(g.pkg), status, strings.Join(endpoints, "、"))
		}
		line("")
	}
	line("## 仅 DSH 有的方法（%d，按包归并）", res.dshOnly)
	line("")
	line("分类依据是 `docs/PARITY.md` 的包状态：`不做` 是已定决策 D5/D6（动态 Cordis、插件市场/生成器、")
	line("experimental 与 IM 类），按设计不移植；其余是已移植包内缺的方法或尚未开始的包，属于真缺口。")
	line("")
	renderGroup("按设计不做（D5/D6）", skipped)
	renderGroup("已移植包内缺的方法（真缺口）", gaps)
	renderGroup("未开始 / 状态未知（真缺口）", unknown)
}
