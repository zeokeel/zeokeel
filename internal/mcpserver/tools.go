package mcpserver

import (
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 目录工具名（规格第 10.9.1 节）。
const (
	toolCatalogSearch   = "catalog_search"
	toolCatalogDescribe = "catalog_describe"
	toolCatalogInvoke   = "catalog_invoke"
)

// toolset 是一次请求在某端点上的工具集合。
type toolset struct {
	// direct 是 tools/list 列出、可直接调用的能力（core；exposure=full 时另含 extended）。
	direct map[string]*ToolSpec
	// catalog 是目录工具可检索、可调用的能力（core + extended；不含 hidden 与阶段不允许的能力）。
	catalog map[string]*ToolSpec
	// order 是 catalog 中工具名的稳定顺序。
	order []string
	// byCap 按能力 ID 索引 catalog。
	byCap map[string]*ToolSpec
	// objects 是提供资源的对象（get 能力在 catalog 中）。
	objects     map[string]*ObjectSpec
	progressive bool
	baseScope   string
	app         string
	// origins 只在聚合端点使用：目录名称（能力 ID）→ 所属应用与该应用视图的快照号（第 10.10.2 节）。
	origins map[string]toolOrigin
}

// toolOrigin 是聚合目录中一个能力所属的端点。
type toolOrigin struct {
	app      string // 平台能力为空
	snapshot int64
}

// origin 返回结果 _meta 中快照信息使用的应用与快照号：聚合端点取能力所属应用，其他端点取本端点。
func (rc *requestCtx) origin(t *ToolSpec) (string, int64) {
	if o, ok := rc.tools.origins[t.Name]; ok {
		return o.app, o.snapshot
	}
	return rc.app, rc.view.SnapshotNo
}

// buildToolset 按层级（10.9.1）、暴露方式与 MCP 接入阶段（10.9.3）过滤视图中的能力。
// 能力被复制（不修改注册表的视图）；对象有 Schema 资源的能力在描述末尾加上资源 URI（10.9.2）。
func buildToolset(v *EndpointView, app, baseScope string) *toolset {
	ts := &toolset{
		direct:      map[string]*ToolSpec{},
		catalog:     map[string]*ToolSpec{},
		byCap:       map[string]*ToolSpec{},
		progressive: v.Exposure != ExposureFull,
		baseScope:   baseScope,
		app:         app,
	}
	for i := range v.Tools {
		src := &v.Tools[i]
		if src.Tier == contract.TierHidden || src.Name == "" || isCatalogName(src.Name) {
			continue
		}
		if v.Stage == StageReadonly && src.Kind != contract.KindQuery {
			continue
		}
		if v.Stage == StageOff {
			continue
		}
		if !validInputSchema(src.Input) {
			continue
		}
		if _, dup := ts.catalog[src.Name]; dup {
			continue
		}
		t := *src
		if t.CapabilityID == ConfirmationGetID {
			// 第 10.6.3 节第 5 步：本端点的基础读 scope；结果轮询不应藏在目录后面。
			t.Scopes, t.Tier = []string{baseScope}, contract.TierCore
		}
		ts.catalog[t.Name] = &t
		ts.byCap[t.CapabilityID] = &t
		ts.order = append(ts.order, t.Name)
		if t.Tier == contract.TierCore || !ts.progressive {
			ts.direct[t.Name] = &t
		}
	}
	ts.objects = map[string]*ObjectSpec{}
	if app != "" {
		for i := range v.Objects {
			o := &v.Objects[i]
			if _, ok := ts.byCap[app+"."+o.Name+".get"]; ok && o.Name != "" {
				ts.objects[o.Name] = o
			}
		}
	}
	for _, t := range ts.catalog {
		if _, ok := ts.objects[t.Object]; ok && t.Object != "" {
			t.Description = withSchemaRef(t.Description, schemaURI(app, t.Object))
		}
	}
	return ts
}

func isCatalogName(n string) bool {
	return n == toolCatalogSearch || n == toolCatalogDescribe || n == toolCatalogInvoke
}

// validInputSchema 检查 inputSchema 是 type=object 的 JSON 对象（go-sdk AddTool 的要求，不满足会 panic）。
func validInputSchema(s json.RawMessage) bool {
	var m map[string]any
	return json.Unmarshal(s, &m) == nil && m["type"] == "object"
}

// requiredScopes 返回 tools/call 某工具在中间件中检查的 scope；未知工具返回 nil。
func (ts *toolset) requiredScopes(name string) ([]string, bool) {
	if isCatalogName(name) && ts.progressive {
		// 目录工具本身只需端点的基础读 scope；catalog_invoke 的目标能力在 handler 中检查（10.5）。
		return []string{ts.baseScope}, true
	}
	t, ok := ts.direct[name]
	if !ok {
		return nil, false
	}
	return scopesOf(t, ts.baseScope), true
}

func scopesOf(t *ToolSpec, base string) []string {
	if len(t.Scopes) == 0 {
		return []string{base}
	}
	return t.Scopes
}

func boolPtr(b bool) *bool { return &b }

// annotationsOf 显式输出全部四个注解（规格第 10.1.3 节）。
func annotationsOf(a contract.Annotations, title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    a.ReadOnly,
		DestructiveHint: boolPtr(a.Destructive),
		IdempotentHint:  a.Idempotent,
		OpenWorldHint:   boolPtr(a.OpenWorld),
	}
}

// mcpTool 把能力映射为 MCP 工具定义。
func mcpTool(t *ToolSpec) *mcp.Tool {
	mt := &mcp.Tool{
		Name:        t.Name,
		Title:       t.Title,
		Description: t.Description,
		InputSchema: t.Input,
		Annotations: annotationsOf(t.Annotations, t.Title),
	}
	if len(t.Output) > 0 {
		mt.OutputSchema = t.Output
	}
	return mt
}

// 目录工具定义。catalog_search / describe 为查询类注解；catalog_invoke 按最坏情况声明且不声明 outputSchema。
var (
	queryAnnotations  = contract.Annotations{ReadOnly: true, Idempotent: true}
	invokeAnnotations = contract.Annotations{Destructive: true, OpenWorld: true}
)

func catalogTools() []*mcp.Tool {
	listOut := func(item string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"tools":{"type":"array","items":%s}},"required":["tools"]}`, item))
	}
	return []*mcp.Tool{
		{
			Name:        toolCatalogSearch,
			Title:       "搜索能力目录",
			Description: "按关键词搜索当前端点上未直接列出的能力，返回名称、标题、摘要、类别与风险。找到后用 catalog_describe 取得完整定义，再用 catalog_invoke 调用。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"搜索关键词"},"limit":{"type":"integer","minimum":1,"maximum":20,"description":"返回数量，默认 10"}},"required":["query"]}`),
			OutputSchema: listOut(`{"type":"object","properties":{"name":{"type":"string"},"title":{"type":"string"},"summary":{"type":"string"},` +
				`"kind":{"type":"string"},"risk":{"type":"string"}}}`),
			Annotations: annotationsOf(queryAnnotations, "搜索能力目录"),
		},
		{
			Name:         toolCatalogDescribe,
			Title:        "查看能力定义",
			Description:  "返回能力的完整定义：说明、输入输出 Schema、注解、风险、确认策略与字段详情。",
			InputSchema:  json.RawMessage(`{"type":"object","properties":{"names":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":10}},"required":["names"]}`),
			OutputSchema: listOut(`{"type":"object"}`),
			Annotations:  annotationsOf(queryAnnotations, "查看能力定义"),
		},
		{
			Name:        toolCatalogInvoke,
			Title:       "调用能力",
			Description: "按名称调用目录中的能力，参数为该能力的输入。效果与直接调用该能力相同。",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"arguments":{"type":"object"}},"required":["name"]}`),
			Annotations: annotationsOf(invokeAnnotations, "调用能力"),
		},
	}
}
