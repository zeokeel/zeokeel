package adapt

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unsafe"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/store"
)

// policyCacheSize 是 PolicyCompiler 缓存的编译结果数上限（一次迁移对同一 content 的每个对象各调用一次）。
const policyCacheSize = 16

// PolicyCompiler 实现 physical.PolicyCompiler（schema → authz 注入边，第 6.3、8.10 节）：
// 从 dsl_version.content 还原 DSL，经 authz.Compile 生成对象的 RLS 策略 USING 表达式。
// 按 (应用 key, content 哈希) 缓存编译结果。可并发使用。
type PolicyCompiler struct {
	Engine *expr.Engine
	// App 非 nil 时是 content 对应的已校验 DSL（草稿第 8 步，ADR-512）：按 content 的资源顺序直接编译，
	// 不再从 content 还原（大应用还原一次要重新解析、校验整份 content）。只用于键为 App.Key 的调用。
	App *dsl.App

	mu    sync.Mutex
	cache map[string]*authz.Policy
	order []string
	// 最近一次 content 的哈希（大应用，ADR-504）：一次迁移对同一份 content 的每个对象各调用一次，
	// 每次都对整份 content 求 SHA-256 会随 "对象数 × 应用大小" 增长。按底层数组与长度识别同一份 content
	// （调用方在编译期间不修改 content）。
	lastData *byte
	lastLen  int
	lastSum  [sha256.Size]byte
}

// contentSum 返回 content 的 SHA-256；与上一次是同一份 content 时直接复用。
func (c *PolicyCompiler) contentSum(content []byte) [sha256.Size]byte {
	var p *byte
	if len(content) > 0 {
		p = unsafe.SliceData(content)
	}
	c.mu.Lock()
	if p != nil && p == c.lastData && len(content) == c.lastLen {
		sum := c.lastSum
		c.mu.Unlock()
		return sum
	}
	c.mu.Unlock()
	sum := sha256.Sum256(content)
	c.mu.Lock()
	c.lastData, c.lastLen, c.lastSum = p, len(content), sum
	c.mu.Unlock()
	return sum
}

// RowPolicyUsing 实现 physical.PolicyCompiler。
func (c *PolicyCompiler) RowPolicyUsing(appKey string, content json.RawMessage, objectName string) (string, error) {
	if c.Engine == nil {
		return "", errors.New("未配置 CEL 引擎")
	}
	p, err := c.policy(appKey, content)
	if err != nil {
		return "", err
	}
	tp, err := p.TablePolicy(objectName)
	if err != nil {
		return "", err
	}
	return tp.Using, nil
}

func (c *PolicyCompiler) policy(appKey string, content []byte) (*authz.Policy, error) {
	sum := c.contentSum(content)
	key := appKey + "|" + string(sum[:])
	c.mu.Lock()
	p, ok := c.cache[key]
	c.mu.Unlock()
	if ok {
		return p, nil
	}
	// appKey 可以是测试环境的应用引用 "<key>@test"（第 3.9 节）：策略引用测试环境的 schema 与角色。
	k, env := store.SplitAppRef(appKey)
	var app *dsl.App
	var err error
	if c.App != nil && c.App.Key == k {
		app = c.App.ContentOrder()
	} else {
		if app, err = AppFromContent(k, content); err != nil {
			return nil, err
		}
	}
	in := AuthzInput(app)
	in.Env = env
	p, err = authz.Compile(authz.CompileInput{App: in, Engine: c.Engine})
	if err != nil {
		return nil, fmt.Errorf("编译应用 %s 的权限: %w", appKey, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache == nil {
		c.cache = map[string]*authz.Policy{}
	}
	if _, ok := c.cache[key]; !ok {
		c.cache[key] = p
		c.order = append(c.order, key)
		if len(c.order) > policyCacheSize {
			delete(c.cache, c.order[0])
			c.order = c.order[1:]
		}
	}
	return p, nil
}

// AppFromContent 把 dsl_version.content（规范化 JSON，dsl.Content 的格式）还原为类型化 DSL：
// 每个资源的 JSON 作为一个 YAML 文档，以完整功能集合、任意 API 组名校验（content 已在发布时校验过）。
// 注意 jsonb 不保存键顺序，还原结果中的字段顺序不可靠（只用于与顺序无关的编译，如 RLS 策略）。
func AppFromContent(appKey string, content []byte) (*dsl.App, error) {
	var doc struct {
		Resources []json.RawMessage `json:"resources"`
	}
	if err := json.Unmarshal(content, &doc); err != nil {
		return nil, fmt.Errorf("解析 DSL content: %w", err)
	}
	parts := make([]string, len(doc.Resources))
	for i, r := range doc.Resources {
		parts[i] = string(r) + "\n"
	}
	r := dsl.ValidateSource([]byte(strings.Join(parts, "---\n")), dsl.Options{AppKey: appKey, Features: dsl.FeaturesAll})
	if r.App == nil {
		return nil, fmt.Errorf("DSL content 无法解析：%s", r.Diagnostics.Errors().Error())
	}
	return r.App, nil
}
