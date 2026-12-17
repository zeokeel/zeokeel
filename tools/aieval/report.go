package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// ReportMeta 是报告头部信息。
type ReportMeta struct {
	Model   string
	URL     string
	Started time.Time
}

type group struct {
	name        string
	pass, total int
}

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) * 100 / float64(b)
}

// Report 生成 Markdown 评测报告（第 14.4 节 "新建应用" 评测集）。
func Report(results []*Result, meta ReportMeta) string {
	var b strings.Builder
	n := len(results)
	pass, viaSyn, questions, fix, retries := 0, 0, 0, 0, 0
	var dur time.Duration
	var in, out int64
	tpl, other := group{name: "模板"}, group{name: "非模板"}
	for _, r := range results {
		g := &other
		if r.Template != "" {
			g = &tpl
		}
		g.total++
		if r.Pass {
			pass++
			g.pass++
			if len(r.Synonyms) > 0 {
				viaSyn++
			}
		}
		if r.Questions > 0 {
			questions++
		}
		fix += r.FixRounds
		retries += r.Retries
		dur += r.Duration
		in += r.Usage.InputTokens
		out += r.Usage.OutputTokens
	}
	avg := func(v float64) float64 {
		if n == 0 {
			return 0
		}
		return v / float64(n)
	}
	b.WriteString("# 新建应用评测报告（规格第 14.4 节）\n\n")
	fmt.Fprintf(&b, "- 实例：%s\n- 模型：%s\n- 开始时间：%s\n- 用例数：%d\n\n", meta.URL, meta.Model, meta.Started.Format(time.RFC3339), n)
	b.WriteString("## 汇总\n\n")
	fmt.Fprintf(&b, "- 通过率：%d/%d（%.1f%%）；其中精确名通过 %d、同义名通过 %d（对象名按同义名表判定）\n", pass, n, pct(pass, n), pass-viaSyn, viaSyn)
	fmt.Fprintf(&b, "- 平均自动修复轮数：%.2f\n", avg(float64(fix)))
	fmt.Fprintf(&b, "- 平均耗时：%.1f 秒（对话耗时，含追问轮）\n", avg(dur.Seconds()))
	fmt.Fprintf(&b, "- 追问用例：%d 个\n", questions)
	fmt.Fprintf(&b, "- 模型重试：%d 次\n", retries)
	fmt.Fprintf(&b, "- token 用量：输入 %d、输出 %d（平均每用例 %.0f / %.0f）\n\n", in, out, avg(float64(in)), avg(float64(out)))
	b.WriteString("| 分组 | 通过 | 通过率 |\n|---|---|---|\n")
	for _, g := range []group{tpl, other} {
		fmt.Fprintf(&b, "| %s | %d/%d | %.1f%% |\n", g.name, g.pass, g.total, pct(g.pass, g.total))
	}
	b.WriteString("\n## 用例明细\n\n| 用例 | 模板 | 结果 | 追问 | 修复轮数 | 提议项 | 警告 | 接受后有效 | 对话耗时(秒) | token（入/出） |\n|---|---|---|---|---|---|---|---|---|---|\n")
	for _, r := range results {
		res := "通过"
		if !r.Pass {
			res = "失败"
		}
		if len(r.Synonyms) > 0 {
			res += "（同义名 " + formatBound(r.Synonyms) + "）"
		}
		valid := "-"
		if r.DraftValid != nil {
			valid = map[bool]string{true: "是", false: "否"}[*r.DraftValid]
		}
		tplName := r.Template
		if tplName == "" {
			tplName = "-"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %d | %d | %d | %d | %s | %.0f | %d/%d |\n", r.Case, tplName, res, r.Questions, r.FixRounds,
			r.Items, r.Warnings, valid, r.Duration.Seconds(), r.Usage.InputTokens, r.Usage.OutputTokens)
	}
	for _, r := range results {
		if r.Stop {
			b.WriteString("\n> **评测提前停止**：" + r.Case + "：" + strings.Join(r.Reasons, "；") +
				"。请先处理下方待确认的操作或丢弃之前的评测应用，再重跑剩余用例；评测驱动不修改平台设置。\n")
		}
	}
	var pending strings.Builder
	for _, r := range results {
		for _, p := range r.Pending {
			fmt.Fprintf(&pending, "| %s | %s | %s | %s |\n", r.App, r.Case, p.Capability, p.ConfirmURL)
		}
	}
	if pending.Len() > 0 {
		b.WriteString("\n## 待用户确认的操作\n\n以下调用需要人工确认，评测驱动不代为批准。请在已登录的浏览器中逐个打开链接确认：\n\n" +
			"| 应用 | 用例 | 能力 | 确认链接 |\n|---|---|---|---|\n" + pending.String())
	}
	var failed []*Result
	for _, r := range results {
		if !r.Pass {
			failed = append(failed, r)
		}
	}
	if len(failed) > 0 {
		b.WriteString("\n## 失败用例\n")
		for _, r := range failed {
			fmt.Fprintf(&b, "\n### %s\n\n", r.Case)
			if r.Category != "" {
				fmt.Fprintf(&b, "- 分类：%s\n", r.Category)
			}
			for _, s := range r.Reasons {
				fmt.Fprintf(&b, "- %s\n", truncate(s, 1500))
			}
			for _, s := range r.Notes {
				fmt.Fprintf(&b, "- 备注：%s\n", s)
			}
			if len(r.Asked) > 0 {
				fmt.Fprintf(&b, "- 追问：%s\n", strings.Join(r.Asked, " / "))
			}
			if strings.TrimSpace(r.Text) != "" {
				fmt.Fprintf(&b, "- 助手最后回复（节选）：%s\n", strings.ReplaceAll(truncate(strings.TrimSpace(r.Text), 400), "\n", " "))
			}
		}
	}
	return b.String()
}

// formatBound 按期望名排序输出同义绑定，例如 "asset_assignment→assignment"。
func formatBound(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "→" + m[k]
	}
	return strings.Join(parts, "、")
}
