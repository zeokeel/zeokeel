package dsl

import (
	"crypto/sha256"
	"sync"
)

// 增量校验（大应用，ADR-511）：只取决于单个资源原文的检查（结构 JSON Schema、Open Workflow SDK 解析、
// 生成能力 inputSchema 的大小、内嵌 JSON Schema 的编译）按 "检查名 + 原文" 缓存结果。保存一个资源时其余资源原文不变，
// 这些检查直接取缓存；跨资源的检查（引用、表达式、依赖）每次全量执行，保证与全量校验结果相同。

type memo[V any] struct {
	mu sync.Mutex
	m  map[string]V
}

// maxMemoEntries 是每类缓存的条目上限，超过时整体清空。
const maxMemoEntries = 50000

// get 在 on 为 false 时（小应用）直接计算、不进缓存。
func (c *memo[V]) get(on bool, key string, f func() V) V {
	if !on {
		return f()
	}
	key = memoKey(key)
	c.mu.Lock()
	if v, ok := c.m[key]; ok {
		c.mu.Unlock()
		return v
	}
	c.mu.Unlock()
	v := f()
	c.mu.Lock()
	if c.m == nil || len(c.m) >= maxMemoEntries {
		c.m = map[string]V{}
	}
	c.m[key] = v
	c.mu.Unlock()
	return v
}

var (
	structMemo memo[error]  // 第 2 步：kind 的 JSON Schema 校验结果
	sdkMemo    memo[error]  // 第 3 步：Open Workflow SDK 解析结果
	inputMemo  memo[[]bool] // 第 4 步：生成能力 inputSchema 是否超限（create、update、各流转 / Action）
)

// recorded 是一条与位置无关的诊断（重放时按本次的文档重新定位）。
type recorded struct {
	sev  Severity
	code string
	ptr  string
	msg  string
}

var embedDiagMemo memo[[]recorded] // 第 3 步：内嵌 JSON Schema 检查（正则、元模式、默认值）的诊断

// replay 按 key 缓存 fn 在文档 d 上报告的诊断：未命中时在临时校验器上执行 fn 并记录，命中时直接按本次文档重放。
// fn 只能读取 d 的原文与类型化资源，不能依赖其他资源。
func (v *validator) replay(m *memo[[]recorded], key string, d *Document, fn func(sub *validator)) {
	rs := m.get(v.cache, key, func() []recorded {
		sub := &validator{opts: v.opts, feat: v.feat, step: v.step, group: v.group}
		fn(sub)
		out := make([]recorded, 0, len(sub.ds))
		for _, x := range sub.ds {
			out = append(out, recorded{sev: x.Severity, code: x.Code, ptr: x.Path, msg: x.Message})
		}
		return out
	})
	for _, r := range rs {
		v.report(r.sev, r.code, d, r.ptr, "%s", r.msg)
	}
}

// memoKey 把 "检查名 + 原文" 压成 SHA-256，缓存不持有原文。
func memoKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return string(h[:])
}

func (c *memo[V]) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// resetMemos 清空全部检查缓存（测试用）。
func resetMemos() {
	for _, f := range []func(){structMemo.reset, sdkMemo.reset, inputMemo.reset, embedDiagMemo.reset} {
		f()
	}
}

func (c *memo[V]) reset() {
	c.mu.Lock()
	c.m = nil
	c.mu.Unlock()
}

// cacheMinBytes：输入至少这么大时才使用解析缓存与检查缓存（ADR-511）。
var cacheMinBytes = 256 << 10

// cacheable 报告这些文档合起来是否达到缓存门槛。
func cacheable(docs []*Document) bool {
	n := 0
	for _, d := range docs {
		n += len(d.Source)
	}
	return n >= cacheMinBytes
}

// setCacheMinBytes 供测试调整缓存门槛，返回恢复函数。
func setCacheMinBytes(n int) func() {
	old := cacheMinBytes
	cacheMinBytes = n
	return func() { cacheMinBytes = old }
}
