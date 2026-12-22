package dsl

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// 增量检查（大应用，ADR-512）。
//
// 检查器的各步仍然遍历整个应用，但 "对一个资源的检查"（checkObjectSchema、checkWorkflowCalls……）的结论只取决于：
// 这个资源的原文、它按名字提到的资源（引用一定要写出名字）、Application、校验选项与外部查询（其他应用、平台能力、
// 日历、本应用生成的能力参数）的答复。于是按这些输入的指纹缓存每个资源检查报出的诊断：改一个资源时，只有它和
// 提到它名字的资源要重新检查，其余资源回放上次的诊断。外部查询逐条记下问题与答复，回放前重新询问，答复变了就重查。
//
// 名字唯一、稳定 ID 唯一、依赖环、工具名冲突、计数类等全局检查不经过缓存，每次对整个应用执行（它们只读索引，很快）。
// 差分测试（TestIncrementalMatchesFull）在大量随机修改上比较增量结果与关闭缓存的全量结果，必须完全一致。

// mentionMemo 缓存资源原文中出现的标识符（键与字符串值按非标识符字符切分），按原文缓存。
var mentionMemo memo[[]string]

// mentions 返回文档中出现过的全部标识符（去重、排序）。
func mentions(on bool, d *Document) []string {
	return mentionMemo.get(on, "m\x00"+srcKey(d), func() []string {
		set := map[string]bool{}
		var walk func(x any)
		add := func(s string) {
			for _, t := range strings.FieldsFunc(s, func(r rune) bool {
				return !(r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
			}) {
				set[t] = true
				// 能力审批名 capability_<对象>_<动作>、带连字符的流程名等：按 _ 与 - 切开后，每段连续的部分都算一个名字
				// （capability_sync_all 提到 sync_all）。
				for _, sep := range []string{"_", "-"} {
					parts := strings.Split(t, sep)
					if len(parts) < 2 || len(parts) > 12 {
						continue
					}
					for i := range parts {
						for j := i + 1; j <= len(parts); j++ {
							set[strings.Join(parts[i:j], sep)] = true
						}
					}
				}
			}
		}
		walk = func(x any) {
			switch t := x.(type) {
			case map[string]any:
				for k, v := range t {
					add(k)
					walk(v)
				}
			case []any:
				for _, v := range t {
					walk(v)
				}
			case string:
				add(t)
			}
		}
		walk(d.Value)
		out := make([]string, 0, len(set))
		for t := range set {
			out = append(out, t)
		}
		sort.Strings(out)
		return out
	})
}

// incState 是一次校验中增量检查用到的索引（首次用到时生成）。
type incState struct {
	byName    map[string][]*Document // metadata.name → 文档（不同 kind 可同名）
	byMention map[string][]*Document // 资源名 → 提到它的文档
	byKey     map[string]*Document   // <Kind>/<name> → 文档
	app       [sha256.Size]byte      // Application 原文的哈希
	opts      string                 // 选项指纹
	fps       map[*Document][sha256.Size]byte
	surfaces  map[*Document][sha256.Size]byte
	answers   map[string]string // 全应用查询（names / kindsrc）的答复，本次校验内不变
	ownBase   string            // 本应用能力参数指纹的公共部分（应用键、分组、功能集合、是否含外部对象），首次用到时计算
}

func docKey(d *Document) string { return string(d.Kind()) + "/" + d.Name() }

func srcHash(d *Document) [sha256.Size]byte {
	if d.hash == nil {
		h := sha256.Sum256([]byte(d.Source))
		d.hash = &h
	}
	return *d.hash
}

// srcKey 是按原文缓存的检查的键（原文的 SHA-256，每个文档只算一次）。
func srcKey(d *Document) string {
	h := srcHash(d)
	return string(h[:])
}

func (v *validator) inc() *incState {
	if v.incs != nil {
		return v.incs
	}
	s := &incState{byName: map[string][]*Document{}, byMention: map[string][]*Document{}, byKey: map[string]*Document{},
		fps: map[*Document][sha256.Size]byte{}, surfaces: map[*Document][sha256.Size]byte{}, answers: map[string]string{}}
	for _, d := range v.docs {
		n := d.Name()
		s.byName[n] = append(s.byName[n], d)
		s.byKey[docKey(d)] = d
		if d.Kind() == KindApplication {
			s.app = srcHash(d)
		}
	}
	for _, d := range v.docs {
		for _, t := range mentions(v.cache, d) {
			if _, ok := s.byName[t]; ok {
				s.byMention[t] = append(s.byMention[t], d)
			}
		}
	}
	s.opts = v.optionsPrint()
	v.incs = s
	return s
}

// optionsPrint 是会影响单个资源检查结论的选项（外部查询另行记录）。
func (v *validator) optionsPrint() string {
	o := v.opts
	b, _ := json.Marshal(struct {
		Group, Key      string
		Features        any
		RequireIDs      bool
		Expr, Own, Run  bool
		ExprType        string
		Apps, Caps, Cal bool
	}{v.group + "|" + o.APIGroup, o.AppKey, o.Features, o.RequireIDs, o.Expr != nil, o.OwnCapabilities != nil || o.OwnObjectCapabilities != nil, o.Runtime != nil,
		fmt.Sprintf("%T", o.Expr), o.Apps != nil, o.Capabilities != nil, o.Calendars != nil})
	return string(b)
}

// fingerprint 是文档 d 的检查输入：原文、它提到的资源与提到它的资源的原文（反向查找如组成关系的上级、
// 对象的转换、能力审批对应的动作都在其中）、Application 原文、选项。
func (v *validator) fingerprint(d *Document) [sha256.Size]byte {
	s := v.inc()
	if fp, ok := s.fps[d]; ok {
		return fp
	}
	h := sha256.New()
	sh := srcHash(d)
	h.Write(sh[:])
	h.Write(s.app[:])
	h.Write([]byte(s.opts))
	for _, t := range mentions(v.cache, d) {
		for _, o := range s.byName[t] {
			if o == d {
				continue
			}
			oh := srcHash(o)
			if o.Kind() == KindObject {
				// 表达式与字段检查会用到对象的关联对象（上级、组成明细、引用目标）的字段：再展开一层。
				oh = v.surface(o)
			}
			h.Write([]byte(t))
			h.Write(oh[:])
		}
	}
	h.Write([]byte{0})
	for _, o := range s.byMention[d.Name()] {
		if o != d {
			oh := srcHash(o)
			h.Write(oh[:])
		}
	}
	var fp [sha256.Size]byte
	copy(fp[:], h.Sum(nil))
	s.fps[d] = fp
	return fp
}

// surface 是对象对其他资源可见的内容：原文、它提到的资源与提到它的资源的原文。
func (v *validator) surface(o *Document) [sha256.Size]byte {
	s := v.inc()
	if h, ok := s.surfaces[o]; ok {
		return h
	}
	h := sha256.New()
	sh := srcHash(o)
	h.Write(sh[:])
	for _, t := range mentions(v.cache, o) {
		for _, x := range s.byName[t] {
			if x != o {
				xh := srcHash(x)
				h.Write([]byte(t))
				h.Write(xh[:])
			}
		}
	}
	h.Write([]byte{0})
	for _, x := range s.byMention[o.Name()] {
		if x != o {
			xh := srcHash(x)
			h.Write(xh[:])
		}
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	s.surfaces[o] = out
	return out
}

// recDiag 是记录下来的诊断：所在文档按 <Kind>/<name> 记，回放时换成本次的文档（序号与行号随之更新）。
type recDiag struct {
	d   Diagnostic
	key string
}

// extRead 是一次外部查询及其答复。
type extRead struct{ q, a string }

type checkEntry struct {
	diags []recDiag
	ext   []extRead
}

// 大应用约 8000 个资源 × 十几项检查，上限按 30 万条（每条只含诊断与外部查询的答复）。
var checkMemo = memo[*checkEntry]{max: 300000}

// each 对资源文档 d 执行一项只取决于 d 与它提到的资源的检查 fn；大应用按指纹缓存 fn 报出的诊断（name 区分检查，
// extra 为 fn 额外依赖的全局输入的摘要）。fn 不能读取它没有按名字提到的其他资源。
func (v *validator) each(d *Document, name, extra string, fn func()) {
	if !v.cache || d == nil || v.rec != nil {
		fn()
		return
	}
	fp := v.fingerprint(d)
	key := name + "\x00" + extra + "\x00" + string(fp[:])
	if e := checkMemo.peek(key); e != nil && v.stillTrue(e.ext) {
		s := v.inc()
		for _, r := range e.diags {
			x := r.d
			var doc *Document
			if r.key != "" {
				if doc = s.byKey[r.key]; doc == nil {
					goto miss // 诊断所在的资源已不在（不应发生：它的原文属于指纹）
				}
			}
			v.replayDiag(x, doc)
		}
		return
	}
miss:
	before := len(v.ds)
	v.rec = &[]extRead{}
	defer func() { v.rec = nil }()
	fn()
	e := &checkEntry{ext: *v.rec}
	for _, x := range v.ds[before:] {
		r := recDiag{d: x}
		if x.Doc >= 0 && x.Doc < len(v.docs) {
			r.key = docKey(v.docs[x.Doc])
		}
		e.diags = append(e.diags, r)
	}
	checkMemo.put(key, e)
}

// replayDiag 把记录的诊断按本次的文档位置追加。
func (v *validator) replayDiag(x Diagnostic, doc *Document) {
	x.Step = v.step
	if doc != nil {
		x.Doc = doc.Index
		p := doc.Pos(x.Path)
		x.Line, x.Column = p.Line, p.Column
		if p.Line > 0 && doc.StartLine > 0 {
			x.ResourceLine = p.Line - doc.StartLine + 1
		}
	}
	v.ds = append(v.ds, x)
}

// stillTrue 重新询问记录的外部查询，答复都没变时返回 true。
func (v *validator) stillTrue(ext []extRead) bool {
	for _, r := range ext {
		if v.ask(r.q) != r.a {
			return false
		}
	}
	return true
}

// ask 执行一次外部查询（q 为 "<类别>\x00<参数>"），返回答复的规范文本。
func (v *validator) ask(q string) string {
	kind, arg, _ := strings.Cut(q, "\x00")
	switch kind {
	case "cap":
		if v.opts.Capabilities == nil {
			return ""
		}
		info, ok := v.opts.Capabilities.CapabilityInfo(arg)
		if !ok {
			return "-"
		}
		b, _ := json.Marshal(info)
		return string(b)
	case "obj":
		app, obj, _ := strings.Cut(arg, "\x00")
		if v.opts.Apps == nil {
			return ""
		}
		return fmt.Sprint(v.opts.Apps.ObjectExists(app, obj))
	case "cal":
		if v.opts.Calendars == nil {
			return ""
		}
		return fmt.Sprint(v.opts.Calendars.CalendarExists(arg))
	case "names", "kindsrc":
		s := v.inc()
		if a, ok := s.answers[q]; ok {
			return a
		}
		var names []string
		h := sha256.New()
		for _, d := range v.docs {
			if string(d.Kind()) == arg {
				names = append(names, d.Name())
				if kind == "kindsrc" {
					sh := srcHash(d)
					h.Write(sh[:])
				}
			}
		}
		a := strings.Join(names, ",") // 保持文档顺序：候选列表按应用中的顺序给出
		if kind == "kindsrc" {
			a = string(h.Sum(nil))
		}
		s.answers[q] = a
		return a
	case "tool":
		t, ok := v.ownTools()[arg]
		if !ok {
			return "-"
		}
		return string(t)
	case "own":
		return v.ownHash(arg)
	}
	return "?"
}

// record 在缓存的检查中记下一次外部查询。
func (v *validator) record(q string) string {
	a := v.ask(q)
	if v.rec != nil {
		*v.rec = append(*v.rec, extRead{q, a})
	}
	return a
}

// capabilityInfo、objectExists、calendarExists、ownInput 是检查中外部查询的唯一入口（经 record 记下）。
func (v *validator) capabilityInfo(id string) (CapabilityInfo, bool) {
	a := v.record("cap\x00" + id)
	if a == "" || a == "-" {
		return CapabilityInfo{}, false
	}
	var info CapabilityInfo
	if err := json.Unmarshal([]byte(a), &info); err != nil {
		return CapabilityInfo{}, false
	}
	return info, true
}

func (v *validator) objectExists(app, obj string) bool {
	return v.record("obj\x00"+app+"\x00"+obj) == "true"
}

func (v *validator) calendarExists(name string) bool {
	return v.record("cal\x00"+name) == "true"
}

// allOf 记下 "检查读取了某类全部资源的名字（names）或内容（kindsrc）"：这类检查的结论随该类任何资源变化。
func (v *validator) allOf(what string, kind Kind) {
	if v.rec != nil {
		v.record(what + "\x00" + string(kind))
	}
}

func (v *validator) ownTool(id string) (Tier, bool) {
	a := v.record("tool\x00" + id)
	if a == "-" {
		return "", false
	}
	return Tier(a), true
}

func (v *validator) ownInput(id string) json.RawMessage {
	v.record("own\x00" + id)
	return v.ownSchema(id)
}
