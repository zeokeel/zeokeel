package dsl

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// 查引用与重构（ADR-511）。引用不靠另写一套解析：把目标（资源或对象字段）改成一个不存在的新名字后重新检查，
// 新增的错误所在位置就是引用处。检查器覆盖的每一种引用（字段列表、表达式、脚本 ctx.call、事件过滤、权限……）
// 都自动包含在内，与 "过了检查就能运行" 同一标准。

// CheckFunc 对整份 DSL 执行第 5.16 节校验并返回诊断。
type CheckFunc func(src []byte) Diagnostics

// RefSite 是一处引用。
type RefSite struct {
	Kind    Kind   `json:"kind"`
	Name    string `json:"name"`
	ID      string `json:"id,omitempty"`
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Message string `json:"message"` // 目标不存在时检查器在此处报告的错误
}

type refTarget struct {
	doc   *Document
	field string // 对象字段；空表示资源本身
}

func (t refTarget) old() string {
	if t.field != "" {
		return t.field
	}
	return t.doc.Name()
}

// resolveTarget 解析 "<Kind>/<name>"、稳定 ID，可带 "#<字段>"（只用于对象）。
func resolveTarget(docs []*Document, target string) (refTarget, error) {
	ref, field, _ := strings.Cut(target, "#")
	d := FindDocument(docs, ref)
	if d == nil {
		return refTarget{}, fmt.Errorf("资源 %s 不存在", ref)
	}
	if d.Kind() == KindApplication {
		return refTarget{}, errors.New("不支持 Application 本身（应用 key 不能改）")
	}
	if field != "" {
		o, ok := d.Resource.(*Object)
		if !ok {
			return refTarget{}, fmt.Errorf("%s 不是对象，不能指定字段", ref)
		}
		if o.Field(field) == nil {
			return refTarget{}, fmt.Errorf("对象 %s 没有字段 %q", d.Name(), field)
		}
	}
	return refTarget{doc: d, field: field}, nil
}

// replaceDoc 把整份输入中文档 d 的原文替换为 text。
func replaceDoc(src string, d *Document, text string) (string, error) {
	start := byteOffset(src, d.StartLine, 1)
	if start+len(d.Source) > len(src) || src[start:start+len(d.Source)] != d.Source {
		return "", fmt.Errorf("无法在原文中定位资源 %s/%s", d.Kind(), d.Name())
	}
	if !strings.HasSuffix(text, "\n") && strings.HasSuffix(d.Source, "\n") {
		text += "\n"
	}
	return src[:start] + text + src[start+len(d.Source):], nil
}

func diagKey(d Diagnostic) string {
	return fmt.Sprintf("%s/%s|%s|%s|%s", d.Kind, d.Name, d.Path, d.Code, d.Message)
}

// newErrors 返回 after 中不在 before 里的错误，同一位置只留一条。
func newErrors(before, after Diagnostics) []Diagnostic {
	seen := map[string]bool{}
	for _, d := range before.Errors() {
		seen[diagKey(d)] = true
	}
	at := map[string]bool{}
	var out []Diagnostic
	for _, d := range after.Errors() {
		loc := fmt.Sprintf("%d|%s", d.Doc, d.Path)
		if seen[diagKey(d)] || at[loc] {
			continue
		}
		at[loc] = true
		out = append(out, d)
	}
	return out
}

func freshName(target string) string {
	h := sha256.Sum256([]byte(target))
	return "zq" + hex.EncodeToString(h[:5])
}

// FindReferences 返回引用 target（"<Kind>/<name>"、稳定 ID，对象字段写 "#<字段>"）的全部位置，按行号排序。
// 目标的定义处不算引用；同一份 DSL 中检查器已有的错误不计入。
func FindReferences(src []byte, target string, check CheckFunc) ([]RefSite, error) {
	docs, ds := Parse(src)
	if ds.HasErrors() {
		return nil, fmt.Errorf("DSL 有语法错误：%s", ds.Errors().Error())
	}
	t, err := resolveTarget(docs, target)
	if err != nil {
		return nil, err
	}
	r, err := renameFixpoint(string(src), docs, t, freshName(target), check)
	if err != nil {
		return nil, err
	}
	return append(r.sites, r.left...), nil
}

// Rename 把 target 改名为 to，并改写全部引用处。返回新 DSL 与改不了的引用（非空时调用方应提示人工处理，
// 例如一条权限的 when 同时用于多个对象、仪表盘多来源按同名字段 join）。
// 字段与资源都按稳定 ID 识别，改名不会丢数据（第 6 章：同 ID 的字段改名为列改名）。
func Rename(src []byte, target, to string, check CheckFunc) ([]byte, []RefSite, error) {
	if err := naming.CheckAPIName(to); err != nil {
		return nil, nil, err
	}
	docs, ds := Parse(src)
	if ds.HasErrors() {
		return nil, nil, fmt.Errorf("DSL 有语法错误：%s", ds.Errors().Error())
	}
	t, err := resolveTarget(docs, target)
	if err != nil {
		return nil, nil, err
	}
	if t.field != "" {
		if t.doc.Resource.(*Object).Field(to) != nil {
			return nil, nil, fmt.Errorf("对象 %s 已有字段 %q", t.doc.Name(), to)
		}
	} else if FindDocument(docs, ResourceKey(t.doc.Kind(), to)) != nil {
		return nil, nil, fmt.Errorf("已有资源 %s", ResourceKey(t.doc.Kind(), to))
	}
	if to == t.old() {
		return src, nil, nil
	}
	r, err := renameFixpoint(string(src), docs, t, to, check)
	if err != nil {
		return nil, nil, err
	}
	return []byte(r.out), r.left, nil
}

type renameResult struct {
	out   string
	sites []RefSite // 已改写的引用处
	left  []RefSite // 改不了的引用处（仍有错误）
}

// maxRenameRounds 是改写—重查的最多轮数：检查器在一个资源里遇到第一个错误后可能不再检查其余部分，
// 改好一处后再查才会暴露下一处。
const maxRenameRounds = 8

// renameFixpoint 改名定义处，然后反复 "检查 → 改写新增错误处"。每处引用有几种改法（改值中的标识符、改映射键、两者都改：
// 过账 key、转换 lines.map、级联 match、能力参数的键属于一侧对象、值属于另一侧），先用第一种；改后该资源出现提到新名字的错误、
// 或该处仍有错误时换下一种，都不行时恢复原样并作为残留返回。
func renameFixpoint(src string, docs []*Document, t refTarget, to string, check CheckFunc) (*renameResult, error) {
	old := t.old()
	base := check([]byte(src))
	out, err := renameDefinition(src, docs, t, to)
	if err != nil {
		return nil, err
	}
	type site struct {
		doc       int
		path      string
		alts      [][]PatchOp
		at        int    // 当前使用的改法；== len(alts) 表示已放弃
		origPath  string // 恢复时整体写回的位置
		orig      json.RawMessage
		fresh     bool // 本轮刚改过
		abandoned bool
	}
	sites := map[string]*site{}
	var order []string
	for round := 0; round < maxRenameRounds; round++ {
		cur, _ := Parse([]byte(out))
		errs := newErrors(base, check([]byte(out)))
		errAt := map[string]bool{}
		var mention []Diagnostic // 提到新名字的错误
		for _, e := range errs {
			errAt[fmt.Sprintf("%d|%s", e.Doc, e.Path)] = true
			if mentionsName(e.Message, to) {
				mention = append(mention, e)
			}
		}
		// related 报告改动 st 后，同一资源中与该位置相关（相同、祖先或后代路径）的地方出现了提到新名字的错误。
		related := func(st *site) bool {
			for _, e := range mention {
				if e.Doc == st.doc && (e.Path == st.path || strings.HasPrefix(e.Path, st.origPath+"/") || strings.HasPrefix(st.path, e.Path+"/") || e.Path == st.origPath) {
					return true
				}
			}
			return false
		}
		byDoc, restore := map[int][]PatchOp{}, map[int][]PatchOp{}
		progress := false
		// 已改过的位置：所在资源出现提到新名字的错误、或该处仍有错误时换下一种改法。
		for _, loc := range order {
			st := sites[loc]
			if st.abandoned || !st.fresh {
				continue
			}
			st.fresh = false
			if !related(st) && !errAt[loc] {
				continue
			}
			restore[st.doc] = append(restore[st.doc], PatchOp{Op: "set", Path: st.origPath, Value: st.orig})
			st.at++
			if st.at < len(st.alts) {
				byDoc[st.doc] = append(byDoc[st.doc], st.alts[st.at]...)
				st.fresh = true
			} else {
				st.abandoned = true
			}
			progress = true
		}
		for _, e := range errs {
			if e.Doc < 0 || e.Doc >= len(cur) {
				continue
			}
			loc := fmt.Sprintf("%d|%s", e.Doc, e.Path)
			if _, seen := sites[loc]; seen || len(byDoc[e.Doc]) > 0 && hasPrefixOp(byDoc[e.Doc], e.Path) {
				continue
			}
			v := lookup(cur[e.Doc].Value, e.Path)
			alts := renameAlternatives(v, e.Path, old, to, e.Message)
			if len(alts) == 0 {
				continue
			}
			op := e.Path
			if renamesSelf(alts, e.Path) {
				op = joinPointer(splitPointer(e.Path)[:len(splitPointer(e.Path))-1])
			}
			orig := encodeOrderedValue(cur[e.Doc], op)
			st := &site{doc: e.Doc, path: e.Path, alts: alts, origPath: op, orig: orig, fresh: true}
			sites[loc] = st
			order = append(order, loc)
			byDoc[e.Doc] = append(byDoc[e.Doc], alts[0]...)
			progress = true
		}
		if !progress {
			break
		}
		if out, err = applyDocOps(out, restore); err != nil {
			return nil, err
		}
		if out, err = applyDocOps(out, byDoc); err != nil {
			return nil, err
		}
	}
	final, _ := Parse([]byte(out))
	res := &renameResult{out: out}
	var done []Diagnostic
	for _, loc := range order {
		st := sites[loc]
		if st.abandoned || st.doc >= len(final) {
			continue
		}
		d := final[st.doc]
		done = append(done, Diagnostic{Doc: st.doc, Kind: d.Kind(), Name: d.Name(), Path: st.path, Line: d.Pos(st.path).Line, Message: "引用 " + old})
	}
	res.sites = sitesOf(final, done)
	res.left = sitesOf(final, newErrors(base, check([]byte(out))))
	return res, nil
}

// encodeOrderedValue 返回文档中 ptr 处的值（保持键顺序的 JSON）。
func encodeOrderedValue(d *Document, ptr string) json.RawMessage {
	root, err := decodeOrdered(d.JSON)
	if err != nil {
		return nil
	}
	return encodeOrdered(lookupOrdered(root, splitPointer(ptr)))
}

func renamesSelf(alts [][]PatchOp, path string) bool {
	for _, a := range alts {
		for _, o := range a {
			if o.Op == "rename" && o.Path == path {
				return true
			}
		}
	}
	return false
}

// hasPrefixOp 报告 ops 中已有作用于 path 或其祖先 / 后代的操作（同一轮不重复改）。
func hasPrefixOp(ops []PatchOp, path string) bool {
	for _, o := range ops {
		if strings.HasPrefix(o.Path, path) || strings.HasPrefix(path, o.Path+"/") {
			return true
		}
	}
	return false
}

func mentionsName(msg, name string) bool { return wordRe(name).MatchString(msg) }

// renameDefinition 改名定义处，以及由名字派生的名字：流程的 document.name、能力审批的 Approval 名。
func renameDefinition(src string, docs []*Document, t refTarget, to string) (string, error) {
	v, _ := json.Marshal(to)
	ops := map[*Document][]PatchOp{}
	if t.field != "" {
		ops[t.doc] = []PatchOp{{Op: "rename", Path: "/spec/schema/properties/" + escapePtr(t.field), Value: v}}
	} else {
		ops[t.doc] = []PatchOp{{Op: "set", Path: "/metadata/name", Value: v}}
		switch r := t.doc.Resource.(type) {
		case *Workflow:
			if r.Spec.Document.Name == strings.ReplaceAll(t.doc.Name(), "_", "-") {
				dn, _ := json.Marshal(strings.ReplaceAll(to, "_", "-"))
				ops[t.doc] = append(ops[t.doc], PatchOp{Op: "set", Path: "/spec/document/name", Value: dn})
			}
		case *Approval:
			if strings.HasPrefix(t.doc.Name(), naming.CapabilityApprovalPrefix) {
				return "", errors.New("能力审批的名字由对应的 Action 决定，请改 Action 的名字")
			}
		}
		// 能力审批：capability_<对象>_<动作>（或 capability_<动作>）随对象 / 动作改名。
		for _, d := range docs {
			ac, ok := d.Resource.(*Action)
			if !ok || ac.Spec.Confirm != "approval" {
				continue
			}
			obj, act := ac.Spec.Object, ac.Metadata.Name
			switch {
			case t.doc.Kind() == KindObject && obj == t.doc.Name():
				obj = to
			case d == t.doc:
				act = to
			default:
				continue
			}
			oldName := capabilityApprovalName(ac)
			nac := *ac
			nac.Spec.Object, nac.Metadata.Name = obj, act
			if ad := FindDocument(docs, ResourceKey(KindApproval, oldName)); ad != nil {
				nn, _ := json.Marshal(capabilityApprovalName(&nac))
				ops[ad] = append(ops[ad], PatchOp{Op: "set", Path: "/metadata/name", Value: nn})
			}
		}
	}
	// 从后往前替换，前面文档的位置不受影响。
	list := make([]*Document, 0, len(ops))
	for d := range ops {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Index > list[j].Index })
	for _, d := range list {
		text := d.Source
		var err error
		for _, op := range ops[d] {
			if text, err = patchOne(text, op, true); err != nil {
				return "", err
			}
		}
		if src, err = replaceDoc(src, d, text); err != nil {
			return "", err
		}
	}
	return src, nil
}

// applyDocOps 对整份输入中各文档（按序号）执行操作。
func applyDocOps(out string, byDoc map[int][]PatchOp) (string, error) {
	cur, _ := Parse([]byte(out))
	idx := make([]int, 0, len(byDoc))
	for i := range byDoc {
		idx = append(idx, i)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(idx)))
	for _, i := range idx {
		ops := dedupOps(append([]PatchOp(nil), byDoc[i]...))
		if len(ops) == 0 || i >= len(cur) {
			continue
		}
		text, err := patchOpsDeepFirst(cur[i].Source, ops)
		if err != nil {
			return "", fmt.Errorf("改写 %s/%s：%w", cur[i].Kind(), cur[i].Name(), err)
		}
		if out, err = replaceDoc(out, cur[i], text); err != nil {
			return "", err
		}
	}
	return out, nil
}

func dedupOps(ops []PatchOp) []PatchOp {
	seen := map[string]bool{}
	out := ops[:0]
	for _, o := range ops {
		k := o.Op + "|" + o.Path
		if !seen[k] {
			seen[k] = true
			out = append(out, o)
		}
	}
	return out
}

func patchOpsDeepFirst(src string, ops []PatchOp) (string, error) {
	sort.SliceStable(ops, func(i, j int) bool { return strings.Count(ops[i].Path, "/") > strings.Count(ops[j].Path, "/") })
	var err error
	for _, op := range ops {
		if src, err = patchOne(src, op, true); err != nil {
			return "", err
		}
	}
	return src, nil
}

func wordRe(name string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(name) + `($|[^A-Za-z0-9_])`)
}

// replaceIdent 把 s 中作为完整标识符出现的 old 换成 to。
func replaceIdent(s, old, to string) string {
	re := wordRe(old)
	// 相邻出现（"a a"）时一次替换会跳过第二个，重复到不再变化。
	for {
		n := re.ReplaceAllString(s, "${1}"+to+"${2}")
		if n == s {
			return s
		}
		s = n
	}
}

// renameAlternatives 返回一处引用的几种改法（按优先级，去掉空的）：
//  1. 值：字符串中作为完整标识符的旧名字、子树中等于旧名字的字符串；
//  2. 键：路径末段或第一层等于旧名字的映射键；
//  3. 两者都改；
//  4. 只改表达式错误指出的位置（"ref.item.name + ref.warehouse.name" 只改 item 的 name）；
//  5. 逐个只改其中一处出现。
func renameAlternatives(v any, path, old, to, msg string) [][]PatchOp {
	newKey, _ := json.Marshal(to)
	set := func(p, s string) PatchOp {
		b, _ := json.Marshal(s)
		return PatchOp{Op: "set", Path: p, Value: b}
	}
	var vals []PatchOp
	var walk func(x any, p string)
	walk = func(x any, p string) {
		switch y := x.(type) {
		case map[string]any:
			for k, c := range y {
				walk(c, p+"/"+escapePtr(k))
			}
		case []any:
			for i, c := range y {
				walk(c, fmt.Sprintf("%s/%d", p, i))
			}
		case string:
			if n := replaceIdent(y, old, to); n != y {
				vals = append(vals, set(p, n))
			}
		}
	}
	walk(v, path)
	var keys []PatchOp
	segs := splitPointer(path)
	if len(segs) > 0 && segs[len(segs)-1] == old {
		keys = append(keys, PatchOp{Op: "rename", Path: path, Value: newKey})
	} else if m, ok := v.(map[string]any); ok {
		if _, has := m[old]; has {
			keys = append(keys, PatchOp{Op: "rename", Path: path + "/" + escapePtr(old), Value: newKey})
		}
	}
	var out [][]PatchOp
	if len(vals) > 0 {
		out = append(out, vals)
	}
	if len(keys) > 0 {
		out = append(out, keys)
		if len(vals) > 0 {
			out = append(out, append(append([]PatchOp(nil), vals...), keys...))
		}
	}
	if s, ok := v.(string); ok {
		occ := wordRe(old).FindAllStringSubmatchIndex(s, -1)
		if len(occ) > 1 {
			if n := replaceAtColumns(s, old, to, exprColumns(msg, old), occ); n != s && n != replaceIdent(s, old, to) {
				out = append(out, []PatchOp{set(path, n)})
			}
			for i := 0; i < len(occ) && i < 8; i++ {
				st := occ[i][3]
				out = append(out, []PatchOp{set(path, s[:st]+to+s[st+len(old):])})
			}
		}
	}
	return out
}

// exprColumns 取出表达式错误 "第 1 行第 C 列：未定义的字段 'old'" 中的列（单行表达式）。
func exprColumns(msg, old string) map[int]bool {
	re := regexp.MustCompile(`第 1 行第 (\d+) 列：未定义的字段 '` + regexp.QuoteMeta(old) + `'`)
	out := map[int]bool{}
	for _, m := range re.FindAllStringSubmatch(msg, -1) {
		var c int
		fmt.Sscanf(m[1], "%d", &c)
		out[c] = true
	}
	return out
}

// replaceAtColumns 只替换紧跟在第 C 列的 "." 之后（CEL 选择表达式的列在 "." 上）的出现。
func replaceAtColumns(s, old, to string, cols map[int]bool, occ [][]int) string {
	if len(cols) == 0 || strings.Contains(s, "\n") {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range occ {
		st := m[3]
		col := len([]rune(s[:st])) // "." 的列（1 起）= 标识符起点前的字符数
		if !cols[col] {
			continue
		}
		b.WriteString(s[last:st])
		b.WriteString(to)
		last = st + len(old)
	}
	b.WriteString(s[last:])
	return b.String()
}

func sitesOf(docs []*Document, ds []Diagnostic) []RefSite {
	out := make([]RefSite, 0, len(ds))
	for _, d := range ds {
		s := RefSite{Kind: d.Kind, Name: d.Name, Path: d.Path, Line: d.Line, Message: d.Message}
		if d.Doc >= 0 && d.Doc < len(docs) {
			s.ID = docs[d.Doc].ID()
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Path < out[j].Path
	})
	return out
}
