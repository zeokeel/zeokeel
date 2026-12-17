package adapt

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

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

	mu    sync.Mutex
	cache map[string]*authz.Policy
	order []string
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
	sum := sha256.Sum256(content)
	key := appKey + "|" + string(sum[:])
	c.mu.Lock()
	p, ok := c.cache[key]
	c.mu.Unlock()
	if ok {
		return p, nil
	}
	// appKey 可以是测试环境的应用引用 "<key>@test"（第 3.9 节）：策略引用测试环境的 schema 与角色。
	k, env := store.SplitAppRef(appKey)
	app, err := AppFromContent(k, content)
	if err != nil {
		return nil, err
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
