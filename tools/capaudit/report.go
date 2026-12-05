// Report rendering for docs/CAPABILITY-AUDIT.md.
package main

import (
	"fmt"
	"sort"
	"strings"
)

// renderReport builds the whole Markdown document.
func renderReport(results []*pkgResult, scanErrors, goProblems []unresolved) string {
	var b strings.Builder
	s := summarize(results)

	b.WriteString("# CAPABILITY-AUDIT：DSH ↔ ZeoKeel 能力面对照\n\n")
	b.WriteString("> **生成物，勿手改。** 生成命令：`go run ./tools/capaudit`（或 `make capaudit`）。DSH 源码检出**自动发现**：\n")
	b.WriteString("> 依次看 `$DSH_SRC`/`$DSH`、仓库同级 clone（`../dsh`）、`node_modules/@deepseek-ai/dsh` 所在的 workspace 根、\n")
	b.WriteString("> `~/.cache/*/src/dsh`（HANDOFF §A 的固定 clone 位置）；也可以用 `-dsh <dir>` 显式指定。\n")
	b.WriteString("> Remote 面还需要 `frontend/node_modules`（`make frontend`）。\n")
	b.WriteString("> 同一棵树上重跑逐字节相同（所有列表按包名/方法名/证据位置稳定排序）。\n")
	b.WriteString("> 与 [WIRE-AUDIT.md](WIRE-AUDIT.md) 的分工：那边只审**线协议**（Remote 端点的参数与结果形状），\n")
	b.WriteString("> 这边审**能力面**——一个包对外声明了哪些入口、服务键、事件名、Remote 方法、工具名、配置字段、命令与技能。\n")
	b.WriteString("> 规则见 [PORTING.md](PORTING.md) §5 与 [CONVENTIONS.md](CONVENTIONS.md)。\n\n")

	b.WriteString("## 口径\n\n")
	b.WriteString("对每个 DSH 包，从两侧源码静态抽取同一组能力项，按**能力项**逐项配对（配对键 = 能力项名字符串，逐字一致）：\n\n")
	b.WriteString("| 能力项 | DSH 侧抽取处 | Go 侧抽取处 |\n| --- | --- | --- |\n")
	b.WriteString("| `entry` Loader 行 | 全部 `cordis.patch.yml` 里 `name: '@pkg…'` 的行（bundle/profile/连接器补丁同一个形状） | 任何 `…Register(<行名>, <插件工厂>)`，行名解析到 `PackageName` 或子路径常量 |\n")
	b.WriteString("| `subpath` 公开子路径 | `package.json` 的 `exports`（`./client`、`./types`、`./typert`、`./remote`、`./locale/*`、`./src/*` 等构建敷料除外） | 同上（Go 只登记 Loader 行） |\n")
	b.WriteString("| `export` 运行时导出 | `src/index.ts` 的 `export`（`export * from './x.js'` 展开 ≤4 层；含子路径入口文件） | 包级 `func`/`var`/`const` 的导出名（`_test.go` 除外） |\n")
	b.WriteString("| `export-type` 导出类型 | `export interface` / `export type` | 包级 `type` 的导出名 |\n")
	b.WriteString("| `service` 服务键 | `declare module '@deepseek-ai/cordis' { interface Context { … } }` 成员 + `ctx.provide('x')` / `ctx.set('x')` | `ctx.Provide/Set(<键>)`、`const ServiceName = \"x\"`、`var Key = NewServiceKey[X](…)` |\n")
	b.WriteString("| `event` 事件名 | `ctx.emit/bail('x')`、`.on('x')`、`.waterfall('x')` | `ctx.Emit/On/Waterfall/Bail(<常量>)`、`On*` 帮助函数、`const EventX = \"ns/event\"` |\n")
	b.WriteString("| `remote` Remote 端点 | npm 产物 `lib/typert.{remote-client,host}.js` 描述符里的 `'ns/method'` 键（与 wireaudit 同源） | `gateway.Unary/Stream(<ns>, <method>, …)` |\n")
	b.WriteString("| `tool` 工具名 | `defineTool({ name: 'x' })`、`ctx.tools.register(defineTool(…))`、内联 `register({ name: 'x' })` | `tools.DefineTool[…](…{ Name: \"x\" })`、`ToolDefinition`/`ToolSchema{Name: …}` |\n")
	b.WriteString("| `config` 配置字段 | `export const Config = <schema>.object({ … })` 的**顶层**键 | `schemastery.Object(schemastery.Field(\"x\", …))` 的顶层 `Field`，或 `Config` 结构体的 json tag |\n")
	b.WriteString("| `command` 命令 | `ctx.commands.register({ name: 'x' })` | `commands.CommandDefinition{Name: \"x\"}` |\n")
	b.WriteString("| `skill` 技能 | skill provider 文件里技能候选对象字面量的 `name: 'x'` | 注册 provider 的文件里 `skill.SkillCandidate{Name: \"x\"}` |\n\n")
	b.WriteString("**门槛面**：`entry`/`service`/`event`/`remote`/`tool`/`config`/`command`/`skill`——任一包在这些面上出现「仅 DSH 有」即退出码 1。\n")
	b.WriteString("`export` **只报告不进门槛**：Go 按自己的惯例命名导出（`ConfigSchema` vs `Config`、接口 vs 结构体），\n")
	b.WriteString("符号名不同本身不构成能力缺口；需要看时按本表的导出行逐项读。\n\n")
	b.WriteString("**无法判定**：名字不是字面量、配置字段来自变量/别处、技能名运行时从磁盘载入、`export *` 解析不到、\n")
	b.WriteString("描述符缺失等，逐条记入「无法判定」一节并写原因——**不静默跳过，也不算作「两边都没有」**。\n\n")
	b.WriteString("退出码：门槛面存在「仅 DSH」→ 1；`-warn-only` 时恒 0（仅报错仍为 2）；扫描/解析失败 → 2。\n")
	b.WriteString("`-include-unported` 可把「DSH 有包、Go 完全无实现」也计入退出码（默认单列，不混进已移植包的缺口统计）。\n\n")

	b.WriteString("## 口径限制（读报告前必看）\n\n")
	b.WriteString("1. **`export` 面按字面名字配对，不做命名映射。** Go 按自己的惯例实现 Cordis 插件成员\n")
	b.WriteString("   （DSH `name`/`inject`/`apply`/`Config` ↔ Go `Name()`/`Inject()`/`Activate()`/`ConfigSchema`），\n")
	b.WriteString("   导出常量的命名也独立（`EvChanged` vs 名字面量），所以这一面的「仅 DSH」大都是命名差异，\n")
	b.WriteString("   **不是能力缺口，不进门槛**；两侧都有的 `export-type`（类型名）与行为面才是可比的。\n")
	b.WriteString("2. **`event`/`service` 面按全仓 Go 集合判定。** Go 在 owning package 里声明事件常量与服务键，\n")
	b.WriteString("   消费方调用 `On*`/`Emit*` 帮助函数（DSH 则在每个调用点写字面量）。因此这两面比较的是\n")
	b.WriteString("   「这个能力名在 Go 全仓是否存在」，并在包里标注它实际所在文件；代价是可能漏报\n")
	b.WriteString("   「名字在但用法不同」的情况，需要人工抽检。\n")
	b.WriteString("3. **DSH `internal/*` 事件单列。** 那是包与 Cordis 内核之间的框架信号（`internal/plugin` 等），\n")
	b.WriteString("   Go 内核用类型化 API 完成同一契约，不会出现同名字符串，故单列且不进门槛。\n")
	b.WriteString("4. **`subpath` 面不进门槛。** 它列的是 `package.json` 的公开子路径；只有出现在某个\n")
	b.WriteString("   `cordis.patch.yml` 里的行才是 Loader 行（`entry` 面），库式子路径（`/fork`、`/types`…）\n")
	b.WriteString("   不需要 Go 注册。\n")
	b.WriteString("5. **浏览器代码不扫。** `src/client/**`、`*.tsx`、`*.spec.ts`、`tests/` 按 CONVENTIONS §3\n")
	b.WriteString("   不属于宿主能力面；DSH 侧只扫生产 TypeScript（含子路径入口），Go 侧只扫非 `_test.go`。\n")
	b.WriteString("6. **无法判定优先于猜测。** 循环构造的 `tools.register`/`ToolDefinition`、由变量拼装的\n")
	b.WriteString("   Config schema、运行时从磁盘载入的技能、`export *` 解析不到的模块，都记入「无法判定」。\n")
	b.WriteString("   若某个面上 Go 侧存在无法解析的注册，该面所有「仅 DSH」条目降级为「无法判定」而不是缺口，\n")
	b.WriteString("   避免把静态盲区报成缺失。\n")
	b.WriteString("7. **Remote 面只比命名空间与方法名**，参数与结果形状由 `make wire-audit` 负责（WIRE-AUDIT.md）。\n")
	b.WriteString("8. **DSH 自述「不是服务」的 `Context` 成员移出 `service` 面。** DSH 的\n")
	b.WriteString("   `scripts/gen-cordis-catalog.ts` 里有 `SERVICE_WALK_EXEMPTIONS` 表，把启动方注入的引导值\n")
	b.WriteString("   （`launcherSessionQueryPath`、`appReady`、`appExit`、`cmdlineArgs`、`launchEnvironment`、\n")
	b.WriteString("   `configuredAgentIdentities`、`dshHomePath`、`dshPath`）与调用期访问器（`invocation`）标成\n")
	b.WriteString("   `not a service: …`；那张表由「扫遍所有 `declare module '@deepseek-ai/cordis'` 合并」的检查\n")
	b.WriteString("   强制维护，所以是 DSH 自己的权威判定。这些名字两侧都不按服务配对，逐条记入「无法判定」并带上\n")
	b.WriteString("   DSH 的理由——它们不是插件提供的服务，`inject` 也够不到，缺了不构成「仅 DSH 有」的能力。\n\n")

	// --- 结论 ---
	b.WriteString("## 结论\n\n")
	b.WriteString("| 项 | 数量 |\n| --- | ---: |\n")
	fmt.Fprintf(&b, "| DSH 包（package.json） | %d |\n", s.dshPackages)
	fmt.Fprintf(&b, "| 其中按设计不做（PARITY.md 状态「不做」） | %d |\n", s.declined)
	fmt.Fprintf(&b, "| 已配对（有 Go 实现） | %d |\n", s.paired)
	fmt.Fprintf(&b, "| 未实现（DSH 有、Go 无实现） | %d |\n", s.unported)
	fmt.Fprintf(&b, "| **门槛面存在「仅 DSH 有」的已配对包** | **%d** |\n", s.gapPackages)
	fmt.Fprintf(&b, "| 其中按已定决策不做（D5，已书面对账） | %d |\n", s.acceptedItems)
	fmt.Fprintf(&b, "| 仅导出符号有差异的已配对包（不计入门槛） | %d |\n", s.exportOnly)
	fmt.Fprintf(&b, "| 能力项合计：DSH / Go | %d / %d |\n", s.dshTotal, s.goTotal)
	fmt.Fprintf(&b, "| 仅 DSH / 仅 Go（能力项） | %d / %d |\n", s.dshOnlyTotal, s.goOnlyTotal)
	fmt.Fprintf(&b, "| 无法判定条目 | %d |\n", s.unresolved)
	extracted := s.dshTotal + s.goTotal
	ratio := 0.0
	if extracted+s.unresolved > 0 {
		ratio = 100 * float64(s.unresolved) / float64(extracted+s.unresolved)
	}
	fmt.Fprintf(&b, "| 无法判定占（已抽取+无法判定）条目 | %.2f%% |\n", ratio)
	fmt.Fprintf(&b, "| 扫描的 DSH TypeScript 文件 / Go 文件 | %d / %d |\n", s.tsFiles, s.goFiles)
	fmt.Fprintf(&b, "| Remote 描述符里的端点（与 wireaudit 同源） | %d |\n\n", s.remoteItems)

	b.WriteString("按面统计（全部包，含未实现包的 DSH 项）：\n\n")
	b.WriteString("| 能力项 | DSH 项 | Go 项 | 两边都有 | 仅 DSH | 仅 Go |\n| --- | ---: | ---: | ---: | ---: | ---: |\n")
	for _, f := range faces {
		d := s.itemsByFace[f.key]
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d | %d |\n", f.key, d[0], d[1], d[2], d[3], d[4])
	}
	b.WriteString("\n")
	b.WriteString("同一张表，只统计**已配对**（有 Go 实现）的 295 个包——这是「已移植包缺什么」的口径：\n\n")
	b.WriteString("| 能力项 | DSH 项 | Go 项 | 两边都有 | 仅 DSH | 仅 Go |\n| --- | ---: | ---: | ---: | ---: | ---: |\n")
	for _, f := range faces {
		d := s.pairedByFace[f.key]
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d | %d |\n", f.key, d[0], d[1], d[2], d[3], d[4])
	}
	b.WriteString("\n")

	// --- 关键输出：有缺口的包 ---
	gaps := gapResults(results)
	b.WriteString("## 门槛：已配对包中「仅 DSH 有」的能力（" + itoa(len(gaps)) + " 包）\n\n")
	if len(gaps) == 0 {
		b.WriteString("无：所有已配对包在门槛面上都被 Go 覆盖。\n\n")
	} else {
		b.WriteString("按缺口条目数从多到少。明细逐条列出「能力项=名字」；同名但两侧含义不同的请回源码核对。\n\n")
		b.WriteString("| # | 包 | 状态 | 缺口面 | 条目数 | 明细（仅 DSH 有） |\n| ---: | --- | --- | --- | ---: | --- |\n")
		for i, r := range gaps {
			var d []string
			total := 0
			for _, f := range r.Missing {
				items := r.Diffs[f].DSHOnly
				total += len(items)
				d = append(d, "`"+f+"`: "+joinItems(items, 60))
			}
			fmt.Fprintf(&b, "| %d | `%s` | %s | %s | %d | %s |\n", i+1, r.Dir, statusText(r.Status), strings.Join(r.Missing, "+"), total, strings.Join(d, "<br>"))
		}
		b.WriteString("\n")
	}

	// --- 按设计不做（已书面对账） ---
	if accepted := acceptedResults(results); len(accepted) > 0 {
		b.WriteString("## 按设计不做（已书面对账，不计入门槛）\n\n")
		b.WriteString("这些「仅 DSH 有」的能力项由项目已定决策覆盖（`tools/capaudit` 的 `acceptedGaps` 逐条列出，" +
			"新增的能力项不会自动落入豁免）。\n\n")
		for _, r := range accepted {
			fmt.Fprintf(&b, "- **`%s`**（%s）—— %d 项：%s\n", r.Dir, statusText(r.Status), len(r.Accepted),
				joinItems(codeItems(r.Accepted), 60))
		}
		b.WriteString("\n")
	}

	// --- 未实现包 ---
	b.WriteString("## 未实现（DSH 有包、Go 无实现，单列不计入门槛）\n\n")
	unported := unportedResults(results)
	if len(unported) == 0 {
		b.WriteString("无。\n\n")
	} else {
		b.WriteString("这些包整包没有 Go 目录（PARITY.md 的「不做」属于已定决策）。DSH 侧抽取到 **0 项**能力的包\n")
		b.WriteString("（纯前端/纯资产包）不在此表；它们在 Go 侧没有宿主面，两边都无事可对照。\n\n")
		b.WriteString("| 包 | 状态 | DSH 能力项数 | 主要面向 |\n| --- | --- | ---: | --- |\n")
		for _, r := range unported {
			if r.DSH.total() == 0 {
				continue
			}
			var parts []string
			for _, f := range faces {
				if n := r.Diffs[f.key].DSH; n > 0 {
					parts = append(parts, fmt.Sprintf("%s %d", f.key, n))
				}
			}
			fmt.Fprintf(&b, "| `%s` | %s | %d | %s |\n", r.Dir, statusText(r.Status), r.DSH.total(), strings.Join(parts, "，"))
		}
		b.WriteString("\n")
		empty := 0
		for _, r := range unported {
			if r.DSH.total() == 0 {
				empty++
			}
		}
		fmt.Fprintf(&b, "另有 %d 个未实现包的 DSH 侧抽取到 0 项能力（纯前端/纯资产）。\n\n", empty)
	}

	// --- Cordis 内核内部信号 ---
	b.WriteString("## Cordis 内部信号（`internal/*`，不进门槛）\n\n")
	signals := kernelSignalResults(results)
	if len(signals) == 0 {
		b.WriteString("无。\n\n")
	} else {
		b.WriteString("DSH 在业务包里以 `internal/plugin`、`internal/config`、`internal/status` 等字符串事件与 Cordis 内核通信；\n")
		b.WriteString("Go 内核用类型化 API 完成同一契约，因此这些名字**不会**以同名字符串出现。它们不是包的能力面，单列于此。\n\n")
		b.WriteString("| 包 | 内部信号 |\n| --- | --- |\n")
		for _, r := range signals {
			fmt.Fprintf(&b, "| `%s` | %s |\n", r.Dir, joinItems(r.KernelSignals, 0))
		}
		b.WriteString("\n")
	}

	// --- 仅 Go 有 ---
	extra := goOnlyResults(results)
	b.WriteString("## 仅 Go 有（多余面，不进门槛）\n\n")
	if len(extra) == 0 {
		b.WriteString("无。\n\n")
	} else {
		b.WriteString("只列**行为面**（导出符号/类型的「仅 Go」是命名与实现粒度的差异，见按包对照的计数列）。\n\n")
		b.WriteString("| 包 | 能力项 | 仅 Go 有条目 |\n| --- | --- | --- |\n")
		for _, r := range extra {
			for _, f := range faces {
				if f.key == "export" || f.key == "export-type" {
					continue
				}
				d := r.Diffs[f.key]
				if len(d.GoOnly) == 0 {
					continue
				}
				fmt.Fprintf(&b, "| `%s` | `%s` | %s |\n", r.Dir, f.key, joinItems(d.GoOnly, 12))
			}
		}
		b.WriteString("\n")
	}

	// --- 无法判定 ---
	b.WriteString("## 无法判定（静态不可知，逐条列原因）\n\n")
	unresolvedAll := collectUnresolved(results, scanErrors, goProblems)
	if len(unresolvedAll) == 0 {
		b.WriteString("无。\n\n")
	} else {
		type group struct {
			face   string
			reason string
			where  []string
		}
		byReason := map[string]*group{}
		var order []string
		for _, u := range unresolvedAll {
			key := u.Face + "\x00" + u.Reason
			g, ok := byReason[key]
			if !ok {
				g = &group{face: u.Face, reason: u.Reason}
				byReason[key] = g
				order = append(order, key)
			}
			if len(g.where) < 6 {
				g.where = append(g.where, u.Where)
			}
		}
		sort.Strings(order)
		b.WriteString("| 能力项 | 原因 | 条数 | 位置（最多 6 个示例） |\n| --- | --- | ---: | --- |\n")
		for _, key := range order {
			g := byReason[key]
			count := 0
			for _, u := range unresolvedAll {
				if u.Face+"\x00"+u.Reason == key {
					count++
				}
			}
			fmt.Fprintf(&b, "| `%s` | %s | %d | %s |\n", g.face, escapeCell(g.reason), count, escapeCell(strings.Join(g.where, "、")))
		}
		b.WriteString("\n")
	}

	// --- 按包对照 ---
	b.WriteString("## 按包对照\n\n")
	b.WriteString("每包一张表：每个能力项的 DSH/Go 项数与两侧独有的条目名（每格最多 30 条，`…(+N)` 表示省略）。`—` 表示该侧为空。\n")
	b.WriteString("要看某包完整明细（含两侧证据行号）：`go run ./tools/capaudit -dump <包路径子串>`。\n\n")
	byGroup := map[string][]*pkgResult{}
	var groupOrder []string
	for _, r := range results {
		if !r.Ported {
			continue
		}
		if r.DSH.total() == 0 && r.Go.total() == 0 && len(r.DSH.Unresolved) == 0 && len(r.Go.Unresolved) == 0 {
			continue
		}
		g := "."
		if i := strings.LastIndex(r.Dir, "/"); i > 0 {
			g = r.Dir[:i]
		}
		if _, ok := byGroup[g]; !ok {
			groupOrder = append(groupOrder, g)
		}
		byGroup[g] = append(byGroup[g], r)
	}
	sort.Strings(groupOrder)
	for _, g := range groupOrder {
		fmt.Fprintf(&b, "### %s\n\n", g)
		for _, r := range byGroup[g] {
			fmt.Fprintf(&b, "#### `%s` — `%s`（%s）\n\n", r.Dir, r.DSHName, statusText(r.Status))
			if len(r.Notes) > 0 {
				for _, n := range r.Notes {
					fmt.Fprintf(&b, "- %s\n", n)
				}
				b.WriteString("\n")
			}
			b.WriteString("| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |\n| --- | ---: | ---: | --- | --- |\n")
			for _, f := range faces {
				d := r.Diffs[f.key]
				if d.DSH == 0 && d.Go == 0 {
					continue
				}
				if f.key == "export" || f.key == "export-type" {
					// Symbol names are not gated and differ by idiom; listing every
					// one per package would triple the report for no decision value.
					fmt.Fprintf(&b, "| `%s` | %d | %d | %d 项（命名差异，用 `-dump` 查） | %d 项 |\n", f.key, d.DSH, d.Go, len(d.DSHOnly), len(d.GoOnly))
					continue
				}
				fmt.Fprintf(&b, "| `%s` | %d | %d | %s | %s |\n", f.key, d.DSH, d.Go, joinItems(d.DSHOnly, 30), joinItems(d.GoOnly, 30))
			}
			if len(r.Elsewhere) > 0 {
				fmt.Fprintf(&b, "\nGo 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：%s\n", joinItems(r.Elsewhere, 8))
			}
			if len(r.Uncertain) > 0 {
				var keys []string
				for k := range r.Uncertain {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				var parts []string
				for _, k := range keys {
					parts = append(parts, "`"+k+"`: "+joinItems(r.Uncertain[k], 12))
				}
				fmt.Fprintf(&b, "\n无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：%s\n", strings.Join(parts, "；"))
			}
			if u := r.DSH.Unresolved; len(u) > 0 {
				fmt.Fprintf(&b, "\n无法判定（DSH）：%s\n", describeUnresolved(u, 8))
			}
			if u := r.Go.Unresolved; len(u) > 0 {
				fmt.Fprintf(&b, "\n无法判定（Go）：%s\n", describeUnresolved(u, 8))
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("## 如何接入门槛\n\n")
	b.WriteString("```sh\nmake capaudit        # 门槛面出现「仅 DSH」→ 退出 1\nmake capaudit-warn   # 只报告（-warn-only），不改退出码\n```\n\n")
	b.WriteString("建议挂在 `make test` 之前的快速检查里（全仓扫描约几秒，不构建、不运行）：\n")
	b.WriteString("能力面缺口与 wireaudit 的线格式差异是两把尺子——线格式差异拦在 wireaudit，\n")
	b.WriteString("「这个包少了哪些服务/事件/工具/配置字段」拦在这里。\n\n")
	b.WriteString("改工具本身：`go test ./tools/capaudit`。测试在临时目录里造一对最小 DSH/Go 包，覆盖每个能力的正例、\n")
	b.WriteString("必须**不**计数的反例（HTTP 头 `.set`、流 `.on('close')`、嵌套 Config 字段）与「无法判定」路径，\n")
	b.WriteString("防止抽取规则悄悄漂移成多报。\n")
	return b.String()
}

// statusText renders a PARITY status cell.
func statusText(status string) string {
	if status == "" {
		return "未知"
	}
	return status
}

func gapResults(results []*pkgResult) []*pkgResult {
	var out []*pkgResult
	for _, r := range results {
		if r.Ported && len(r.Missing) > 0 {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ni, nj := gapCount(out[i]), gapCount(out[j])
		if ni != nj {
			return ni > nj
		}
		return out[i].Dir < out[j].Dir
	})
	return out
}

// codeItems renders accepted records without the trailing decision text, so the
// list stays readable; the decision is printed once per package by the caller.
func codeItems(records []string) []string {
	out := make([]string, 0, len(records))
	for _, record := range records {
		if item, _, ok := strings.Cut(record, " → "); ok {
			out = append(out, item)
			continue
		}
		out = append(out, record)
	}
	return out
}

func gapCount(r *pkgResult) int {
	n := 0
	for _, f := range r.Missing {
		n += len(r.Diffs[f].DSHOnly)
	}
	return n
}

func unportedResults(results []*pkgResult) []*pkgResult {
	var out []*pkgResult
	for _, r := range results {
		if !r.Ported {
			out = append(out, r)
		}
	}
	return out
}

func kernelSignalResults(results []*pkgResult) []*pkgResult {
	var out []*pkgResult
	for _, r := range results {
		if len(r.KernelSignals) > 0 {
			out = append(out, r)
		}
	}
	return out
}

func goOnlyResults(results []*pkgResult) []*pkgResult {
	var out []*pkgResult
	for _, r := range results {
		if !r.Ported {
			continue
		}
		for _, f := range faces {
			if len(r.Diffs[f.key].GoOnly) > 0 {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

func collectUnresolved(results []*pkgResult, scanErrors, goProblems []unresolved) []unresolved {
	var out []unresolved
	out = append(out, scanErrors...)
	out = append(out, goProblems...)
	for _, r := range results {
		out = append(out, r.DSH.Unresolved...)
		out = append(out, r.Go.Unresolved...)
	}
	return out
}

// joinItems renders up to limit item names (0 = no limit) as inline code.
func joinItems(items []string, limit int) string {
	if len(items) == 0 {
		return "—"
	}
	shown := items
	suffix := ""
	if limit > 0 && len(items) > limit {
		shown = items[:limit]
		suffix = fmt.Sprintf(" …(+%d)", len(items)-limit)
	}
	var parts []string
	for _, it := range shown {
		parts = append(parts, "`"+escapeItem(it)+"`")
	}
	return strings.Join(parts, ", ") + suffix
}

func describeUnresolved(items []unresolved, limit int) string {
	shown := items
	suffix := ""
	if limit > 0 && len(items) > limit {
		shown = items[:limit]
		suffix = fmt.Sprintf(" …(+%d)", len(items)-limit)
	}
	var parts []string
	for _, u := range shown {
		p := u.Where
		if u.Reason != "" {
			p += "（" + u.Reason + "）"
		}
		parts = append(parts, "`"+escapeItem(p)+"`")
	}
	return strings.Join(parts, "、") + suffix
}

// escapeItem keeps an item name safe inside a Markdown table cell.
func escapeItem(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return s
}

func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}
