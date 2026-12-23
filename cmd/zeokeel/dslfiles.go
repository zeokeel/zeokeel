package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// DSL 目录格式（第 5.3.3 节）：zeokeel dsl export 写出、zeokeel dsl validate 读入。

// kindDirs 是各 kind 在导出目录中的子目录；Application、Navigation 为单个文件。
// bounded: 只读常量表，初始化后不再写入。
var kindDirs = map[dsl.Kind]string{
	dsl.KindObject: "objects", dsl.KindRole: "roles", dsl.KindWorkflow: "workflows", dsl.KindApproval: "approvals",
	dsl.KindAction: "actions", dsl.KindScript: "scripts", dsl.KindForm: "forms", dsl.KindView: "views",
	dsl.KindPrompt: "prompts", dsl.KindConnector: "connectors", dsl.KindPosting: "postings",
	dsl.KindConversion: "conversions", dsl.KindInbound: "inbounds", dsl.KindPublicForm: "publicforms",
	dsl.KindPrintTemplate: "printtemplates",
}

// dirLayout 是读入目录时各部分的顺序（第 5.3.2 节的 kind 顺序，与 dsl/templates 一致）。
var dirLayout = []string{
	"application.yaml", "objects", "roles", "workflows", "approvals", "actions", "scripts",
	"forms", "views", "navigation.yaml", "prompts", "connectors", "postings", "conversions",
	"inbounds", "publicforms", "printtemplates",
}

// exportPath 返回资源在导出目录中的相对路径。
func exportPath(k dsl.Kind, name string) (string, error) {
	switch k {
	case dsl.KindApplication:
		return "application.yaml", nil
	case dsl.KindNavigation:
		return "navigation.yaml", nil
	}
	d, ok := kindDirs[k]
	if !ok {
		return "", fmt.Errorf("未知的 kind %q", k)
	}
	if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("资源名 %q 不能用作文件名", name)
	}
	return filepath.Join(d, name+".yaml"), nil
}

func indentOf(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

func blank(l string) bool { return strings.TrimSpace(l) == "" }

// specEntry 在单个资源的 YAML 文本行中找到 spec 下键 key 的条目，返回 [start, end) 行区间与缩进。
// 只处理块风格的 spec（导出与模板都是这种写法）；找不到时 ok = false。
func specEntry(lines []string, key string) (start, end, indent int, ok bool) {
	spec := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "spec:") && strings.TrimSpace(strings.SplitN(l[5:], "#", 2)[0]) == "" {
			spec = i
			break
		}
	}
	if spec < 0 {
		return 0, 0, 0, false
	}
	child := -1
	for i := spec + 1; i < len(lines); i++ {
		l := lines[i]
		if blank(l) || strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		if indentOf(l) == 0 {
			break
		}
		if child < 0 {
			child = indentOf(l)
		}
		if indentOf(l) == child && strings.HasPrefix(l[child:], key+":") {
			end := i + 1
			for end < len(lines) && (blank(lines[end]) || indentOf(lines[end]) > child) {
				end++
			}
			for end > i+1 && blank(lines[end-1]) {
				end--
			}
			return i, end, child, true
		}
	}
	return 0, 0, 0, false
}

func scriptSpec(src string) (map[string]any, bool) {
	docs, ds := dsl.Parse([]byte(src))
	if ds.HasErrors() || len(docs) != 1 {
		return nil, false
	}
	m, _ := docs[0].Value.(map[string]any)
	spec, ok := m["spec"].(map[string]any)
	return spec, ok
}

// splitScriptSource 把 Script 资源的 spec.source 移到独立文件 <name>.js（第 5.3.3 节）：返回改写后的 YAML
// （spec 中为 sourceFile: <name>.js，其余文本不变）与脚本源码。无法安全改写时 ok = false，调用方保持内联。
func splitScriptSource(src, name string) (yml, js string, ok bool) {
	spec, ok := scriptSpec(src)
	if !ok {
		return "", "", false
	}
	js, ok = spec["source"].(string)
	if !ok {
		return "", "", false
	}
	lines := strings.SplitAfter(src, "\n")
	start, end, ind, ok := specEntry(lines, "source")
	if !ok {
		return "", "", false
	}
	out := slices.Concat(lines[:start], []string{strings.Repeat(" ", ind) + "sourceFile: " + name + ".js\n"}, lines[end:])
	yml = strings.Join(out, "")
	got, ok := scriptSpec(yml)
	if !ok || got["sourceFile"] != name+".js" || got["source"] != nil || len(got) != len(spec) {
		return "", "", false
	}
	return yml, js, true
}

// joinScriptSource 是 splitScriptSource 的逆操作：把 spec.sourceFile 换成内联的 source（JSON 字符串字面量，
// 也是合法的 YAML 双引号标量，只占一行，因此行号不变）。没有 sourceFile 时原样返回。
func joinScriptSource(src string, read func(name string) ([]byte, error)) (string, error) {
	spec, ok := scriptSpec(src)
	if !ok {
		return src, nil
	}
	name, ok := spec["sourceFile"].(string)
	if !ok {
		return src, nil
	}
	if name == "" || filepath.Base(name) != name || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("sourceFile %q 只能是同目录下的文件名", name)
	}
	js, err := read(name)
	if err != nil {
		return "", fmt.Errorf("读取脚本文件 %s: %w", name, err)
	}
	lines := strings.SplitAfter(src, "\n")
	start, end, ind, ok := specEntry(lines, "sourceFile")
	if !ok || end != start+1 {
		return "", fmt.Errorf("无法定位 spec.sourceFile（应写在 spec 下单独一行）")
	}
	q, err := json.Marshal(string(js))
	if err != nil {
		return "", err
	}
	nl := ""
	if strings.HasSuffix(lines[start], "\n") {
		nl = "\n"
	}
	out := slices.Concat(lines[:start], []string{strings.Repeat(" ", ind) + "source: " + string(q) + nl}, lines[end:])
	return strings.Join(out, ""), nil
}

// dslFile 是读入的一个文件在拼接结果中的位置。
type dslFile struct {
	rel   string // 相对输入目录的路径（单个文件输入时为文件名）
	start int    // 第一行在拼接结果中的行号（1 起）
}

// dslInput 是读入的 DSL：全部文件拼接为一个多文档 YAML。
type dslInput struct {
	src   []byte
	files []dslFile
}

// locate 把拼接结果中的行号换算为 "文件:行"。
func (in *dslInput) locate(line int) (string, int) {
	i := sort.Search(len(in.files), func(i int) bool { return in.files[i].start > line }) - 1
	if i < 0 {
		return "", line
	}
	return in.files[i].rel, line - in.files[i].start + 1
}

func layoutRank(rel string) int {
	rel = filepath.ToSlash(rel)
	for i, p := range dirLayout {
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return i
		}
	}
	return len(dirLayout)
}

// readDSLInput 读入 DSL 目录（第 5.3.3 节，递归读取 *.yaml / *.yml，按 kind 顺序拼接）或单个多文档 YAML 文件；
// Script 的 sourceFile 替换为同目录下脚本文件的内容。
func readDSLInput(path string) (*dslInput, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("读取 DSL: %w", err)
	}
	type entry struct{ abs, rel string }
	var ents []entry
	if fi.IsDir() {
		err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			ext := strings.ToLower(filepath.Ext(p))
			if d.IsDir() || (ext != ".yaml" && ext != ".yml") {
				return nil
			}
			rel, _ := filepath.Rel(path, p)
			ents = append(ents, entry{p, rel})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("读取 DSL 目录: %w", err)
		}
		sort.SliceStable(ents, func(i, j int) bool {
			ri, rj := layoutRank(ents[i].rel), layoutRank(ents[j].rel)
			if ri != rj {
				return ri < rj
			}
			return ents[i].rel < ents[j].rel
		})
	} else {
		ents = []entry{{path, filepath.Base(path)}}
	}
	in := &dslInput{}
	var buf bytes.Buffer
	line := 1
	for _, e := range ents {
		b, err := os.ReadFile(e.abs)
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", e.rel, err)
		}
		text, err := inlineScripts(string(b), filepath.Dir(e.abs))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.rel, err)
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		if buf.Len() > 0 {
			buf.WriteString("---\n")
			line++
		}
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		in.files = append(in.files, dslFile{rel: e.rel, start: line})
		buf.WriteString(text)
		line += strings.Count(text, "\n")
	}
	in.src = buf.Bytes()
	return in, nil
}

// inlineScripts 对文件中每个带 sourceFile 的 Script 文档执行 joinScriptSource（行数不变）。
func inlineScripts(text, dir string) (string, error) {
	if !strings.Contains(text, "sourceFile") {
		return text, nil
	}
	docs, ds := dsl.Parse([]byte(text))
	if ds.HasErrors() {
		return text, nil // 语法错误留给校验报告
	}
	split := func(s string) []string {
		ls := strings.SplitAfter(s, "\n")
		if len(ls) > 0 && ls[len(ls)-1] == "" {
			ls = ls[:len(ls)-1]
		}
		return ls
	}
	lines := split(text)
	for _, d := range docs {
		if d.Kind() != dsl.KindScript {
			continue
		}
		src := split(d.Source)
		start := d.StartLine - 1
		if start < 0 || start+len(src) > len(lines) || strings.TrimSuffix(strings.Join(lines[start:start+len(src)], ""), "\n") != strings.TrimSuffix(d.Source, "\n") {
			continue
		}
		out, err := joinScriptSource(d.Source, func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, name)) })
		if err != nil {
			return "", fmt.Errorf("%s/%s: %w", d.Kind(), d.Name(), err)
		}
		repl := split(out)
		if len(repl) != len(src) {
			return "", fmt.Errorf("%s/%s: 内联脚本后行数变化", d.Kind(), d.Name())
		}
		// 保持原文件中最后一行是否带换行。
		if last := start + len(src) - 1; !strings.HasSuffix(lines[last], "\n") {
			repl[len(repl)-1] = strings.TrimSuffix(repl[len(repl)-1], "\n")
		} else if !strings.HasSuffix(repl[len(repl)-1], "\n") {
			repl[len(repl)-1] += "\n"
		}
		copy(lines[start:], repl)
	}
	return strings.Join(lines, ""), nil
}

// runDSLValidate 离线校验 DSL 目录或文件（zeokeel dsl validate，第 5.2.4 节、第 5.16 节）：按全部功能校验，
// apiGroup 非空时只接受该组名。逐条打印诊断（文件:行:列），有错误时返回错误（非零退出）。
func runDSLValidate(w io.Writer, path, apiGroup string) error {
	in, err := readDSLInput(path)
	if err != nil {
		return err
	}
	if len(in.files) == 0 {
		return fmt.Errorf("%s 中没有 DSL 文件（*.yaml、*.yml）", path)
	}
	// 与服务端保存时一致：检查 CEL 表达式，并按草稿生成的本应用能力定义检查流程参数（ADR-505）；
	// 其他应用与平台能力需要连接平台，离线时不检查；第 8 步按运行时链路编译（ADR-508）。
	eng := expr.NewEngine(expr.EngineOptions{})
	res := dsl.ValidateSource(in.src, dsl.Options{APIGroup: apiGroup, Features: dsl.FeaturesAll,
		Expr: adapt.NewExprChecker(eng), OwnCapabilities: adapt.DraftInputSchemas, OwnObjectCapabilities: adapt.DraftObjectInputSchemas, Runtime: runtimeCheck(eng)})
	nerr, nwarn := 0, 0
	for _, d := range res.Diagnostics {
		line, col := d.Line, d.Column
		if line == 0 && d.Doc >= 0 && d.Doc < len(res.Docs) {
			line, col = res.Docs[d.Doc].StartLine, 0
		}
		loc := "-"
		if line > 0 {
			f, l := in.locate(line)
			loc = fmt.Sprintf("%s:%d:", f, l)
			if col > 0 {
				loc += fmt.Sprintf("%d:", col)
			}
		}
		sev := "错误"
		if d.Severity == dsl.SeverityWarning {
			sev = "警告"
			nwarn++
		} else {
			nerr++
		}
		res := ""
		if d.Kind != "" || d.Name != "" {
			res = fmt.Sprintf("%s/%s ", d.Kind, d.Name)
		}
		if d.Path != "" {
			res += d.Path + ": "
		}
		fmt.Fprintf(w, "%s %s：%s%s\n", loc, sev, res, d.Message)
		printDiagDetails(w, d)
	}
	if nerr > 0 {
		return fmt.Errorf("DSL 校验失败：%d 个错误，%d 个警告", nerr, nwarn)
	}
	fmt.Fprintf(w, "校验通过：%d 个资源，%d 个警告\n", len(res.Docs), nwarn)
	return nil
}

// writeDSLDir 把多文档 YAML 按第 5.3.3 节的目录格式写入 dir（不存在或为空目录），每个资源一个文件，内容为原始文本；
// Script 的 source 另存为 scripts/<name>.js。返回写入的相对路径。
func writeDSLDir(dir string, src []byte) ([]string, error) {
	if ents, err := os.ReadDir(dir); err == nil && len(ents) > 0 {
		return nil, fmt.Errorf("输出目录 %s 不是空目录", dir)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("读取输出目录: %w", err)
	}
	docs, ds := dsl.Parse(src)
	if ds.HasErrors() {
		return nil, fmt.Errorf("解析 DSL: %w", ds.Errors())
	}
	type out struct {
		rel  string
		data string
	}
	var outs []out
	seen := map[string]bool{}
	for _, d := range docs {
		rel, err := exportPath(d.Kind(), d.Name())
		if err != nil {
			return nil, fmt.Errorf("文档 %d: %w", d.Index, err)
		}
		if seen[rel] {
			return nil, fmt.Errorf("资源 %s/%s 重复", d.Kind(), d.Name())
		}
		seen[rel] = true
		text := d.Source
		if d.Kind() == dsl.KindScript {
			if yml, js, ok := splitScriptSource(text, d.Name()); ok {
				text = yml
				outs = append(outs, out{strings.TrimSuffix(rel, ".yaml") + ".js", js})
			}
		}
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		outs = append(outs, out{rel, text})
	}
	var written []string
	for _, o := range outs {
		p := filepath.Join(dir, o.rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return written, fmt.Errorf("创建目录: %w", err)
		}
		if err := os.WriteFile(p, []byte(o.data), 0o644); err != nil {
			return written, fmt.Errorf("写入 %s: %w", o.rel, err)
		}
		written = append(written, o.rel)
	}
	return written, nil
}

// writeSchemaFiles 把各 kind 的 JSON Schema（按组名 group 生成）写入 dir（zeokeel dsl schema）。
func writeSchemaFiles(w io.Writer, dir, group string) error {
	files, err := dsl.GenerateSchemaFiles(group)
	if err != nil {
		return fmt.Errorf("生成 JSON Schema: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建输出目录: %w", err)
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), files[n], 0o644); err != nil {
			return fmt.Errorf("写入 %s: %w", n, err)
		}
		fmt.Fprintf(w, "已写入 %s\n", filepath.Join(dir, n))
	}
	return nil
}

// printDiagDetails 在诊断行下缩进输出结构化字段（ADR-510）：可选值、建议与修复操作；没有时不输出。
func printDiagDetails(w io.Writer, d dsl.Diagnostic) {
	if len(d.Allowed) > 0 {
		fmt.Fprintf(w, "    可选：%s\n", strings.Join(d.Allowed, "、"))
	}
	if d.Suggestion != "" {
		fmt.Fprintf(w, "    建议：%s\n", d.Suggestion)
	}
	for _, f := range d.Fix {
		v := ""
		if f.Value != nil {
			b, err := json.Marshal(f.Value)
			if err == nil {
				v = " = " + string(b)
			}
		}
		fmt.Fprintf(w, "    修复：%s %s%s\n", f.Op, f.Path, v)
	}
}
