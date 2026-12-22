package registry

import (
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// schemaCompiles 统计 schema 编译次数（测试用）。
var schemaCompiles atomic.Int64

// Check 按 Build 的规则检查 spec，不保留编译结果（ADR-511）。结果按定义内容缓存：大应用每次保存草稿，第 8 步都要
// 检查全部能力，而其中绝大多数的定义没有变。函数字段只看是否为空（Build 也只检查这一点）。
func Check(spec contract.CapabilitySpec) error {
	key, ok := specKey(spec)
	if !ok {
		_, err := Build(spec)
		return err
	}
	if err, hit := checkCache.get(key); hit {
		return err
	}
	_, err := Build(spec)
	checkCache.put(key, err)
	return err
}

// checked 是 CheckAppSet 的组装函数：检查通过后只保留集合级检查需要的字段。
func checked(sp contract.CapabilitySpec) (*Capability, error) {
	if err := Check(sp); err != nil {
		return nil, err
	}
	s := sp
	applyDefaults(&s, func(string, ...any) {})
	return &Capability{ID: s.ID, Expose: s.Expose}, nil
}

// specKey 是 spec 定义内容的哈希：全部非函数字段（按反射逐个取，新增字段自动纳入）加函数字段是否为空。
func specKey(sp contract.CapabilitySpec) ([sha256.Size]byte, bool) {
	v := reflect.ValueOf(sp)
	fields := make(map[string]any, v.NumField())
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		name := v.Type().Field(i).Name
		if f.Kind() == reflect.Func {
			fields[name] = !f.IsNil()
			continue
		}
		fields[name] = f.Interface()
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return [sha256.Size]byte{}, false
	}
	return sha256.Sum256(b), true
}

// checkCache 缓存 Check 的结论。
// bounded: 条目数上限 maxCheckEntries，超过时整体清空（每条只有哈希与错误）。
var checkCache = &checkResults{}

const maxCheckEntries = 200000

type checkResults struct {
	mu sync.Mutex
	m  map[[sha256.Size]byte]error
}

func (c *checkResults) get(k [sha256.Size]byte) (error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	err, ok := c.m[k]
	return err, ok
}

func (c *checkResults) put(k [sha256.Size]byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= maxCheckEntries {
		c.m = map[[sha256.Size]byte]error{}
	}
	c.m[k] = err
}

// Summary 是集合级检查需要的能力字段（ADR-512）：第 8 步按对象缓存 "能力已通过 Check" 的结论与摘要，
// 每次保存只对全部摘要做集合级检查（ID 重复、所属应用、mcp.names 与别名引用、工具名），不再逐个计算定义的哈希。
type Summary struct {
	ID     string
	Scope  contract.Scope
	App    string
	Expose contract.Exposure
}

// Summarize 返回 spec 的集合级摘要（暴露方式按 Build 的默认值补全）。
func Summarize(sp contract.CapabilitySpec) Summary {
	s := sp
	applyDefaults(&s, func(string, ...any) {})
	return Summary{ID: sp.ID, Scope: sp.Scope, App: sp.App, Expose: s.Expose}
}

// CheckAppSetSummaries 按 CheckAppSet 的集合级规则检查能力摘要；摘要对应的能力须已逐个通过 Check。
// ac.Specs 中的能力（若有）照常逐个检查，排在摘要之后。
func CheckAppSetSummaries(ac AppCapabilities, sums []Summary) error {
	all := make([]contract.CapabilitySpec, 0, len(ac.Specs)+len(sums))
	sumIDs := make(map[string]int, len(sums)) // 摘要没有 Handler，不能交给 Check：按 ID 认出（appSetInputs 可能过滤）
	for _, s := range sums {
		sumIDs[s.ID]++
		all = append(all, contract.CapabilitySpec{ID: s.ID, Scope: s.Scope, App: s.App, Expose: s.Expose})
	}
	all = append(all, ac.Specs...) // 摘要在前：与整应用生成时 "对象能力在前" 的顺序一致
	ac.Specs = all
	specs, names, aliases, err := appSetInputs(ac)
	if err != nil {
		return err
	}
	_, err = buildSet(contract.ScopeApp, ac.App, ac.SnapshotNo, specs, names, aliases, func(sp contract.CapabilitySpec) (*Capability, error) {
		if sp.Handler == nil && sumIDs[sp.ID] > 0 {
			sumIDs[sp.ID]--
			return &Capability{ID: sp.ID, Expose: sp.Expose}, nil
		}
		return checked(sp)
	})
	return err
}
