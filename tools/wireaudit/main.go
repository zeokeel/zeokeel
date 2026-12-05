// Command wireaudit 审计 DSH 与本仓库的 Remote 线协议是否一致（只读诊断）。
//
//	go run ./tools/wireaudit                     # 扫描、写 docs/WIRE-AUDIT.md，形状不同则退出 1
//	make wire-audit                              # 同上（CI / 提交前门槛）
//
// DSH 侧读 npm 发布产物的 Typert 描述符（frontend/node_modules/@deepseek-ai/<pkg>/lib/
// typert.remote-client.js 与 typert.host.js），它们是线格式的最终依据（docs/PORTING.md §5）；
// Go 侧 ast 扫描 packages/** 里的 gateway.Unary / gateway.Stream 注册。
//
// 退出码：0 = 没有「两边都有但形状不同」；1 = 有（门槛失败）；2 = 扫描/IO 错误。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	root := flag.String("root", ".", "仓库根目录")
	frontend := flag.String("frontend", filepath.Join("frontend", "node_modules", "@deepseek-ai"), "DSH npm 包目录（含有 lib/typert.*.js）")
	out := flag.String("md", filepath.Join("docs", "WIRE-AUDIT.md"), "报告输出路径（- 表示写到标准输出，不写文件）")
	quiet := flag.Bool("quiet", false, "只输出摘要行，不打印报告正文")
	dump := flag.String("dump", "", "只诊断：打印匹配该子串的 endpoint 在两侧解析出的形状，然后退出")
	matrixOut := flag.String("matrix", "", "把配对方法写成机器可读 JSON（tools/e2e/remote-matrix.mjs 的输入）")
	strict := flag.Bool("strict", false, "把「仅提示」的差异也算门槛失败")
	flag.Parse()

	if err := os.Chdir(*root); err != nil {
		fmt.Fprintf(os.Stderr, "wireaudit: %v\n", err)
		os.Exit(2)
	}
	rootAbs, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "wireaudit: %v\n", err)
		os.Exit(2)
	}

	dshMethods, dshProblems, err := scanDSH(*frontend)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wireaudit: DSH 描述符：%v\n", err)
		os.Exit(2)
	}
	goMethods, goProblems, implemented, err := scanGo(rootAbs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wireaudit: Go 源码：%v\n", err)
		os.Exit(2)
	}

	resolveUnknownNamespaces(dshMethods, goMethods)

	if *dump != "" {
		dumpEndpoint(*dump, dshMethods, goMethods)
		return
	}

	res := audit(dshMethods, goMethods, append(dshProblems, goProblems...), implemented)
	report := renderReport(res)

	if *matrixOut != "" {
		dump := res.matrix()
		encoded, err := json.MarshalIndent(dump, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "wireaudit: 编码矩阵：%v\n", err)
			os.Exit(2)
		}
		if err := os.WriteFile(*matrixOut, append(encoded, '\n'), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "wireaudit: 写 %s：%v\n", *matrixOut, err)
			os.Exit(2)
		}
		fmt.Printf("wireaudit: 矩阵已写入 %s（%d 个方法）\n", *matrixOut, dump.Pairs)
	}

	if *out == "-" {
		fmt.Print(report)
	} else {
		if err := os.WriteFile(*out, []byte(report), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "wireaudit: 写 %s：%v\n", *out, err)
			os.Exit(2)
		}
	}

	fmt.Printf("wireaudit: DSH %d 包 / %d 方法；Go %d 包 / %d 注册；两边都有 %d（拦截 %d，提示 %d）；仅 DSH %d；仅 Go %d；未完整比对 %d\n",
		res.dshPackages, res.dshMethods, res.goPackages, res.goMethods,
		res.pairs, res.hard, res.soft, res.dshOnly, res.goOnly, res.unanalyzable)
	if *out != "-" && !*quiet {
		fmt.Printf("wireaudit: 报告已写入 %s\n", *out)
	}
	for _, p := range res.problems {
		fmt.Fprintf(os.Stderr, "wireaudit: %s: %s\n", p.File, p.Reason)
	}
	failed := res.hard
	if *strict {
		failed = res.hard + res.soft
	}
	if failed > 0 {
		fmt.Fprintf(os.Stderr, "wireaudit: %d 个方法两边都有但线格式不同（拦截 %d，提示 %d；见 %s）\n", res.hard+res.soft, res.hard, res.soft, *out)
		os.Exit(1)
	}
}

// dumpEndpoint prints the shapes the scanner resolved for one endpoint on both
// sides. It is a maintenance aid for the audit itself, not part of the gate.
func dumpEndpoint(match string, dshMethods []*dshMethod, goMethods []*goMethod) {
	for _, m := range dshMethods {
		if !strings.Contains(m.Endpoint, match) {
			continue
		}
		fmt.Printf("DSH %s (%s, %s) %s:%d\n", m.Endpoint, m.Package, m.Mode, m.LibFile, m.LibLine)
		fmt.Printf("  params: ")
		for _, p := range m.Params {
			fmt.Printf("%s(%s) ", p.Name, p.Shape.describe())
		}
		fmt.Printf("\n  result: %s\n", m.Result.describe())
		if len(m.ZodFallbacks) > 0 {
			fmt.Printf("  zod fallback: %v\n", m.ZodFallbacks)
		}
	}
	for _, m := range goMethods {
		if !strings.Contains(m.Endpoint, match) {
			continue
		}
		fmt.Printf("Go  %s (%s, %s) %s:%d\n", m.Endpoint, m.Dir, m.Mode, m.File, m.Line)
		fmt.Printf("  params: ")
		for _, p := range m.Params {
			fmt.Printf("%s(%s) ", p.Name, p.Wire)
		}
		fmt.Printf("\n  result: %s\n", m.Result.describe())
		if len(m.Notes) > 0 {
			fmt.Printf("  notes: %v\n", m.Notes)
		}
	}
}

// resolveUnknownNamespaces fills in a namespace that the scan could not read,
// when the registration takes it as a function parameter
// (`gateway.Unary(service, "restart", ...)`) and the package declares exactly
// one DSH Remote method with that name. The inference is recorded as a note so
// the report never presents it as a static fact.
func resolveUnknownNamespaces(dshMethods []*dshMethod, goMethods []*goMethod) {
	index := map[string][]*dshMethod{}
	for _, m := range dshMethods {
		key := m.Package + "\x00" + m.Method
		index[key] = append(index[key], m)
	}
	for _, gm := range goMethods {
		if gm.Namespace != "?" {
			continue
		}
		candidates := index[gm.PackageName+"\x00"+gm.Method]
		if len(candidates) != 1 {
			continue
		}
		gm.Namespace = candidates[0].Namespace
		gm.Endpoint = gm.Namespace + "/" + gm.Method
		var notes []string
		for _, note := range gm.Notes {
			if note != "namespace 无法静态解析" {
				notes = append(notes, note)
			}
		}
		gm.Notes = append(notes, "namespace 由同包 DSH 描述符唯一推断（Go 侧第一个参数是函数参数）")
	}
}

// remoteMatrixDump is the machine-readable companion of the report: every
// endpoint both sides implement, with the facts a runtime A/B matrix needs
// (transport, wire parameter names, evidence lines). tools/e2e/remote-matrix.mjs
// consumes it so the matrix and this audit can never drift apart.
type matrixDump struct {
	Pairs   int             `json:"pairs"`
	Methods []matrixMethods `json:"methods"`
}

type matrixMethods struct {
	Endpoint string        `json:"endpoint"`
	Package  string        `json:"package"`
	Mode     string        `json:"mode"`
	Params   []matrixParam `json:"params"`
	DSH      string        `json:"dshEvidence"`
	Go       string        `json:"goEvidence"`
	Notes    []string      `json:"notes,omitempty"`
}

type matrixParam struct {
	Wire    string `json:"wire"`
	Name    string `json:"name"`
	Source  string `json:"source"`
	Lookup  string `json:"lookup,omitempty"`
	GoType  string `json:"goName"`
	GoWire  string `json:"goWire"`
	GoExtra bool   `json:"goOptional,omitempty"`
}

func (res *auditResult) matrix() matrixDump {
	dump := matrixDump{}
	for _, s := range res.sections {
		for _, p := range s.pairs {
			m := matrixMethods{
				Endpoint: p.dsh.Endpoint,
				Package:  s.pkg,
				Mode:     p.dsh.Mode,
				DSH:      fmt.Sprintf("%s:%d", p.dsh.LibFile, p.dsh.LibLine),
				Go:       fmt.Sprintf("%s:%d", p.goSide.File, p.goSide.Line),
				Notes:    p.goSide.Notes,
			}
			for i, param := range p.dsh.Params {
				row := matrixParam{Wire: param.wireName(), Name: param.Name, Source: param.Source, Lookup: param.Lookup}
				if i < len(p.goSide.Params) {
					row.GoType = p.goSide.Params[i].Name
					row.GoWire = p.goSide.Params[i].Wire
					row.GoExtra = p.goSide.Params[i].Optional
				}
				m.Params = append(m.Params, row)
			}
			dump.Methods = append(dump.Methods, m)
		}
	}
	dump.Pairs = len(dump.Methods)
	return dump
}
