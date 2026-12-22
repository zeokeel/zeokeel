package dsl

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
)

// 本应用生成能力的 inputSchema（ADR-505、ADR-512）。Options.OwnObjectCapabilities 设置时按对象生成：
// 一次校验只为用到的对象生成；大应用跨校验按对象依赖的指纹缓存 inputSchema 的哈希，回放时只为依赖变了的对象重新生成。

// CapabilityClosure 是为 objects 生成数据能力时要编译的对象（按首次加入的顺序）：它们、组成明细（逐层向下）、
// 所属主对象（逐层向上）与以它们为源的转换的目标对象。
func (a *App) CapabilityClosure(objects []string) []string {
	seen := map[string]bool{}
	var out []string
	var add func(n string)
	add = func(n string) {
		o := a.Object(n)
		if o == nil || seen[n] {
			return
		}
		seen[n] = true
		out = append(out, n)
		for _, rn := range o.Compositions() {
			add(o.Spec.Relations[rn].Object)
		}
		if p, _ := a.Owner(n); p != nil {
			add(p.Metadata.Name)
		}
		for _, c := range a.ObjectConversions(n) {
			add(c.Spec.To)
		}
	}
	for _, n := range objects {
		add(n)
	}
	return out
}

// CapabilityFingerprint 返回对象 name 生成的数据能力的输入指纹（同 OwnObjectCapabilities 的缓存键，ADR-512）：
// 指纹相同则 Restrict(CapabilityClosure([name])) 上生成的能力定义相同。只在大应用增量检查的第 8 步（Options.Runtime）
// 调用期间可用，其余时候 ok 为 false。
func (a *App) CapabilityFingerprint(name string) ([sha256.Size]byte, bool) {
	if a.fp == nil {
		return [sha256.Size]byte{}, false
	}
	return a.fp(name)
}

// ownObjectOf 返回能力 id 所属的对象名（<app>.<对象>.<动作>）；应用级能力或不是本应用对象的返回 ""。
func (v *validator) ownObjectOf(id string) string {
	rest, ok := strings.CutPrefix(id, v.app.Key+".")
	if !ok {
		return ""
	}
	n, _, ok := strings.Cut(rest, ".")
	if ok && v.app.Object(n) != nil {
		return n
	}
	return ""
}

// ownSchema 返回本应用能力 id 的 inputSchema；没有时返回 nil。
func (v *validator) ownSchema(id string) json.RawMessage {
	if v.opts.OwnObjectCapabilities == nil {
		return v.ownInputSchemas()[id]
	}
	return v.ownObjectInputs(v.ownObjectOf(id))[id]
}

// ownObjectInputs 返回对象 obj（"" 为应用级）的能力 inputSchema，本次校验内只生成一次。
func (v *validator) ownObjectInputs(obj string) map[string]json.RawMessage {
	if m, ok := v.ownObj[obj]; ok {
		return m
	}
	var objects []string
	if obj != "" {
		objects = []string{obj}
	}
	m := v.opts.OwnObjectCapabilities(v.app, objects)
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	if v.ownObj == nil {
		v.ownObj = map[string]map[string]json.RawMessage{}
	}
	v.ownObj[obj] = m
	return m
}

// ownMemo 跨校验缓存按对象生成的能力 inputSchema 的哈希（键为对象依赖的指纹）。
var ownMemo = memo[map[string]string]{max: 100000}

// ownHash 是外部查询 own 的答复：inputSchema 的哈希，没有这个能力时为 "-"。
func (v *validator) ownHash(id string) string {
	if v.opts.OwnObjectCapabilities == nil || !v.cache {
		var s json.RawMessage
		var ok bool
		if v.opts.OwnObjectCapabilities == nil {
			s, ok = v.ownInputSchemas()[id]
		} else {
			s, ok = v.ownObjectInputs(v.ownObjectOf(id))[id]
		}
		if !ok {
			return "-"
		}
		h := sha256.Sum256(s)
		return string(h[:])
	}
	obj := v.ownObjectOf(id)
	hs := ownMemo.get(true, v.ownKey(obj), func() map[string]string {
		out := map[string]string{}
		for id, s := range v.ownObjectInputs(obj) {
			h := sha256.Sum256(s)
			out[id] = string(h[:])
		}
		return out
	})
	if h, ok := hs[id]; ok {
		return h
	}
	return "-"
}

// ownKey 是对象 obj 的能力 inputSchema 的输入指纹：应用键与分组、功能集合、Application 原文、应用是否含外部对象，
// 以及 CapabilityClosure 中每个对象的 surface（原文、它提到的与提到它的资源的原文）；应用级能力取对象名列表。
func (v *validator) ownKey(obj string) string {
	s := v.inc()
	if s.ownBase == "" {
		ext := "n"
		for _, o := range v.app.Objects {
			if v.app.IsExternal(o) {
				ext = "y"
				break
			}
		}
		feat, _ := json.Marshal(v.opts.Features) // 生成只取决于应用键、分组与功能集合，不取决于其他检查选项
		s.ownBase = v.app.Key + "\x00" + v.group + "\x00" + string(feat) + "\x00" + ext + "\x00"
	}
	h := sha256.New()
	h.Write([]byte(s.ownBase + obj + "\x00"))
	h.Write(s.app[:])
	if obj == "" {
		h.Write([]byte(v.ask("names\x00" + string(KindObject))))
	} else {
		for _, n := range v.app.CapabilityClosure([]string{obj}) {
			d := s.byKey[string(KindObject)+"/"+n]
			if d == nil {
				continue
			}
			sf := v.surface(d)
			h.Write([]byte(n + "\x00"))
			h.Write(sf[:])
		}
	}
	return string(h.Sum(nil))
}
