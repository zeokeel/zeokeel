package schema

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 示例中的固定稳定 ID（能力契约测试用 ExampleTemplate 创建应用，使示例可执行）。
const (
	ExampleAppID       = "app_01JG2K8M4N6P8R0T2V4X6Z8B00"
	ExampleMigrationID = "mig_01JG2K8M4N6P8R0T2V4X6Z8B1C"
	// ExampleAbortMigrationID 是 migration.abort 示例中止的迁移（已批准、未执行）。
	ExampleAbortMigrationID = "mig_01JG2K8M4N6P8R0T2V4X6Z8B1D"
	// ExampleTrashID 是 trash.restore 示例恢复的回收站登记。
	ExampleTrashID = "0193b3e0-0000-7000-8000-000000000001"
)

// ExampleTemplate 是示例使用的初始 DSL（Application 的稳定 ID 固定）。
func ExampleTemplate(key string) string {
	return fmt.Sprintf("apiVersion: %s/v1\nkind: Application\nmetadata:\n  name: %s\n  id: %s\n  title: 客户关系管理\nspec:\n  timezone: Asia/Shanghai\n",
		dsl.ExampleAPIGroup, key, ExampleAppID)
}

func exampleDraft(key string) string {
	return ExampleTemplate(key) + "---\n" + fmt.Sprintf(`apiVersion: %s/v1
kind: Object
metadata:
  name: customer
  id: obj_01JG2K8M4N6P8R0T2V4X6Z8B01
  title: 客户
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 客户名称, maxLength: 200, x-zeokeel-id: fld_01JG2K8M4N6P8R0T2V4X6Z8B02}
`, dsl.ExampleAPIGroup)
}

type handler func(ctx context.Context, c *contract.Call) (*contract.Result, error)

const idemProp = `"idempotency_key":{"type":"string","minLength":1,"maxLength":128,"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}`

func inSchema(idem bool, props string, required ...string) json.RawMessage {
	if idem {
		if props != "" {
			props += ","
		}
		props += idemProp
	}
	req := ""
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		req = `,"required":` + string(b)
	}
	return json.RawMessage(`{"type":"object","properties":{` + props + `}` + req + `,"additionalProperties":false}`)
}

func outSchema(props string, required ...string) json.RawMessage {
	req := ""
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		req = `,"required":` + string(b)
	}
	return json.RawMessage(`{"type":"object","properties":{` + props + `}` + req + `}`)
}

func ex(title, input string) contract.Example {
	return contract.Example{Title: title, Input: json.RawMessage(input)}
}

const (
	versionOut = `"id":{"type":"string"},"versionNo":{"type":["integer","null"]},"status":{"type":"string"},"contentHash":{"type":"string"},` +
		`"source":{"type":"string"},"sources":{"type":"object"},"content":{"type":"object"}`
	migrationOut = `"id":{"type":"string"},"status":{"type":"string"},"risk":{"type":"string"},"planText":{"type":"string"},` +
		`"phase":{"type":["string","null"]},"error":{"type":["string","null"]},"steps":{"type":"array","items":{"type":"object","properties":{` +
		`"seq":{"type":"integer"},"phase":{"type":"string"},"kind":{"type":"string"},"status":{"type":"string"},"attempts":{"type":"integer"},` +
		`"lastError":{"type":["string","null"]},"progress":{"type":["object","null"],"properties":{"rows":{"type":"integer"},"total":{"type":"integer"},` +
		`"done":{"type":"boolean"}}},"startedAt":{"type":["string","null"]},"finishedAt":{"type":["string","null"]}}}}`
	diagOut = `"diagnostics":{"type":"array","items":{"type":"object"}}`
	// releaseOut 是回滚（与升级导入）的输出：草稿保存结果、迁移计划（草稿有错误时省略）与回收站保留天数（ADR-097）。
	releaseOut = `{"type":"object","properties":{"draft":{"type":"object","properties":{"contentHash":{"type":"string"},"valid":{"type":"boolean"},` + diagOut + `}},` +
		`"plan":{"type":"object","properties":{"risk":{"type":"string"},"summary":{"type":"string"},"text":{"type":"string"},"executable":{"type":"boolean"},` +
		`"changes":{"type":"array"},"contentHash":{"type":"string"}}},"trashDays":{"type":"integer"},"replacesDraft":{"type":"boolean"}},"required":["draft","trashDays"]}`
)

func (s *Service) query(key, id, title, desc string, in, out json.RawMessage, h handler, exs ...contract.Example) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: key + "." + id, Scope: contract.ScopeApp, App: key, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: title, Description: desc, Input: in, Output: out, Examples: exs,
		Annotations: contract.Annotations{ReadOnly: true, Idempotent: true},
		Risk:        contract.RiskLow, Confirm: contract.ConfirmNone, Authorize: s.authorize(key),
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic, Handler: h,
	}
}

func (s *Service) mutation(key, id, title, desc string, risk contract.Risk, confirm contract.ConfirmPolicy, in, out json.RawMessage, h handler,
	exs ...contract.Example) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: key + "." + id, Scope: contract.ScopeApp, App: key, Kind: contract.KindMutation, Verb: contract.VerbOther,
		Title: title, Description: desc, Input: in, Output: out, Examples: exs,
		Annotations: contract.Annotations{Destructive: true},
		Risk:        risk, Confirm: confirm, Idempotent: true, Authorize: s.authorize(key),
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic, Handler: h,
	}
}

// authorize 要求调用者是应用负责人或应用开发者（修改应用结构，第 8.3.1 节）：按有效角色判定（直接、用户组、部门绑定）。
func (s *Service) authorize(key string) func(ctx context.Context, p *contract.Principal, _ json.RawMessage) error {
	return func(ctx context.Context, p *contract.Principal, _ json.RawMessage) error {
		if s.d.AuthorizeAdmin != nil {
			return s.d.AuthorizeAdmin(ctx, p, key)
		}
		if p == nil {
			return contract.Errorf(contract.CodeForbidden, "需要应用负责人或应用开发者")
		}
		if p.IsSystem() {
			return nil
		}
		var ok bool
		err := s.rw(ctx, key, p.UserID, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			return tx.QueryRow(ctx, strings.ReplaceAll(authorizeSQL, "{{sys}}", pgx.Identifier{n.SysSchema}.Sanitize()), p.UserID).Scan(&ok)
		})
		if err != nil {
			return err
		}
		if !ok {
			return contract.Errorf(contract.CodeForbidden, "修改应用 %s 的结构需要应用负责人或应用开发者", key)
		}
		return nil
	}
}

//go:embed authorize.sql
var authorizeSQL string

func decode[T any](c *contract.Call) (T, error) {
	var v T
	if err := json.Unmarshal(c.Args, &v); err != nil {
		return v, contract.Errorf(contract.CodeInvalidInput, "参数无效：%s", err.Error())
	}
	return v, nil
}

func actor(c *contract.Call) uuid.UUID {
	if c.Principal == nil {
		return uuid.Nil
	}
	return c.Principal.UserID
}

func value(v any, err error) (*contract.Result, error) {
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: v}, nil
}

// AppSpecs 返回应用 key 的 DSL 生命周期与迁移能力（第 5.16 节、第 10.4.2 节）。
func (s *Service) AppSpecs(key string) []contract.CapabilitySpec {
	limit := `"limit":{"type":"integer","minimum":1,"maximum":200,"description":"返回条数，默认 50"}`
	lim := func(n int) int {
		if n <= 0 {
			return 50
		}
		return n
	}
	draftJSON, _ := json.Marshal(map[string]string{"source": exampleDraft(key)})

	get := s.query(key, "dsl.get", "获取 DSL", "获取当前发布版本或指定版本的 DSL：content（规范化 JSON）与 sources（各资源的原始 YAML），source 为拼接后的多文档 YAML。",
		inSchema(false, `"version":{"type":"integer","minimum":1,"description":"版本号；省略时为当前发布版本"}`), outSchema(versionOut, "id", "status"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ Version int }](c)
			if err != nil {
				return nil, err
			}
			return value(s.GetDSL(ctx, key, in.Version))
		}, ex("当前发布版本", `{}`), ex("指定版本", `{"version":1}`))

	sch := s.query(key, "dsl.schema", "DSL JSON Schema", "获取各 kind 的 JSON Schema（按本部署的 API 组名生成），用于编辑器补全与离线校验。",
		inSchema(false, `"kind":{"type":"string","description":"只返回该 kind，例如 Object"}`), outSchema(`"schemas":{"type":"object"}`, "schemas"),
		func(_ context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ Kind string }](c)
			if err != nil {
				return nil, err
			}
			files, err := dsl.GenerateSchemaFiles(s.d.APIGroup)
			if err != nil {
				return nil, err
			}
			out := map[string]json.RawMessage{}
			for _, k := range dsl.AllKinds {
				if in.Kind == "" || strings.EqualFold(in.Kind, string(k)) {
					out[string(k)] = files[dsl.SchemaFileName(k)]
				}
			}
			if len(out) == 0 {
				return nil, contract.Errorf(contract.CodeNotFound, "kind %s 不存在", in.Kind)
			}
			return value(map[string]any{"schemas": out}, nil)
		}, ex("Object 的 Schema", `{"kind":"Object"}`))

	versions := s.query(key, "dsl.versions", "DSL 版本历史", "列出已发布的 DSL 版本（版本号、发布人、时间、迁移 ID、业务语言的变更摘要 summary），版本号降序。",
		inSchema(false, limit), outSchema(`"items":{"type":"array","items":{"type":"object"}}`, "items"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ Limit int }](c)
			if err != nil {
				return nil, err
			}
			vs, err := s.Versions(ctx, key, lim(in.Limit))
			if vs == nil {
				vs = []*Version{}
			}
			return value(map[string]any{"items": vs}, err)
		}, ex("最近 10 个版本", `{"limit":10}`))

	resourcesProp := `{"type":"array","maxItems":500,"items":{"type":"string","minLength":1,"maxLength":1048576},` +
		`"description":"资源文本（YAML 或 JSON，每项一个或多个资源）：与基线中稳定 ID（无 ID 时 kind 与 name）相同的资源被替换，其余追加；缺少的稳定 ID 沿用基线或新分配"}`
	removeProp := `{"type":"array","maxItems":500,"items":{"type":"string","minLength":1},"description":"要删除的资源：稳定 ID 或 <Kind>/<name>"}`
	// patches：按路径修改（ADR-511）。
	patchesProp := `{"type":"array","maxItems":500,"description":"按路径修改基线中的资源，只改动涉及的节点，保留其余文本与注释","items":{"type":"object","additionalProperties":false,"required":["resource","ops"],"properties":{` +
		`"resource":{"type":"string","minLength":1,"description":"稳定 ID 或 <Kind>/<name>"},` +
		`"ifHash":{"type":"string","description":"该资源当前文本的哈希（dsl.read 返回的 hash）；不一致时返回 conflict"},` +
		`"ops":{"type":"array","minItems":1,"maxItems":200,"items":{"type":"object","additionalProperties":false,"required":["op","path"],"properties":{` +
		`"op":{"type":"string","enum":["set","add","remove","rename"],"description":"set 设值（键不存在时新增，数组末段 - 为追加）；add 在数组下标前插入；remove 删除；rename 把映射键改名为 value（位置不变）"},` +
		`"path":{"type":"string","pattern":"^/","description":"JSON Pointer，相对资源根，例如 /spec/schema/properties/amount/title"},` +
		`"value":{"description":"新值（JSON），remove 时省略"}}}}}}}`
	// renames：重构操作（ADR-511）。
	renamesProp := `{"type":"array","maxItems":20,"description":"把资源或对象字段改名，并由平台按检查器找出并改写全部引用处；稳定 ID 不变，发布时为改名而不是删了重建","items":{"type":"object","additionalProperties":false,"required":["target","to"],"properties":{` +
		`"target":{"type":"string","minLength":1,"description":"<Kind>/<name> 或稳定 ID；对象字段写 Object/<对象>#<字段>"},` +
		`"to":{"type":"string","minLength":1,"maxLength":48,"description":"新名字"}}}}`
	saveOut := outSchema(`"id":{"type":"string"},"contentHash":{"type":"string"},"valid":{"type":"boolean"},`+diagOut+`,"assignedIds":{"type":"array"},"testEnvSyncQueued":{"type":"boolean"}`,
		"id", "contentHash", "valid", "diagnostics")
	saveResult := func(r *SaveResult, err error) (*contract.Result, error) {
		if r != nil && r.AssignedIDs == nil {
			r.AssignedIDs = []dsl.AssignedID{}
		}
		return value(r, err)
	}
	save := s.mutation(key, "dsl.draft.save", "保存 DSL 草稿",
		"保存草稿：整份（source，多文档 YAML）或按资源（resources 新增或替换、remove 删除、patches 按路径修改、renames 改名并改写引用，基线为当前草稿，无草稿时为发布版本）。"+
			"组名改写为本部署组名，为缺少稳定 ID 的元素分配 ID。ifContentHash 与当前草稿（无草稿时为发布版本）的 contentHash 不一致时返回 conflict 且不保存。"+
			"语法错误不保存；语义错误随结果返回（valid=false），草稿仍保存。",
		contract.RiskMedium, contract.ConfirmNone,
		inSchema(true, `"source":{"type":"string","minLength":1,"maxLength":4194304,"description":"完整的多文档 YAML（或 JSON）DSL"},`+
			`"resources":`+resourcesProp+`,"remove":`+removeProp+`,"patches":`+patchesProp+`,"renames":`+renamesProp+`,`+
			`"ifContentHash":{"type":"string","description":"期望的当前草稿（无草稿时为发布版本）contentHash","x-zeokeel-internal":true}`),
		saveOut,
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[SaveInput](c)
			if err != nil {
				return nil, err
			}
			return saveResult(s.SaveDraftWith(ctx, key, actor(c), in))
		}, contract.Example{Title: "保存包含客户对象的草稿", Input: draftJSON})

	revert := s.mutation(key, "dsl.draft.revert", "撤销草稿中的资源",
		"把草稿中的指定资源恢复为当前发布版本的内容（发布版本中不存在的资源从草稿中删除）。草稿因此与发布版本完全相同时草稿置为 discarded。"+
			"ifContentHash 与当前草稿的 contentHash 不一致时返回 conflict。输出同 dsl.draft.save。",
		contract.RiskMedium, contract.ConfirmNone,
		inSchema(true, `"resources":{"type":"array","minItems":1,"maxItems":500,"items":{"type":"string","minLength":1},"description":"资源稳定 ID 或 <Kind>/<name>"},`+
			`"ifContentHash":{"type":"string","description":"期望的当前草稿 contentHash","x-zeokeel-internal":true}`, "resources"),
		saveOut,
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct {
				Resources     []string `json:"resources"`
				IfContentHash string   `json:"ifContentHash"`
			}](c)
			if err != nil {
				return nil, err
			}
			return saveResult(s.RevertDraft(ctx, key, actor(c), in.Resources, in.IfContentHash))
		}, ex("把 Application 恢复为发布版本", `{"resources":["Application/`+key+`"]}`))

	draftGet := s.query(key, "dsl.draft.get", "获取 DSL 草稿", "获取当前草稿（content、sources 与拼接后的 source）；没有草稿时返回 not_found。",
		inSchema(false, ``), outSchema(versionOut, "id", "status"),
		func(ctx context.Context, _ *contract.Call) (*contract.Result, error) {
			return value(s.GetDraft(ctx, key))
		}, ex("当前草稿", `{}`))

	candidateIn := `"sources":` + resourcesProp + `,"remove":` + removeProp + `,"patches":` + patchesProp + `,"renames":` + renamesProp
	validate := s.query(key, "dsl.draft.validate", "校验 DSL 草稿",
		"对当前草稿执行完整校验（第 5.16 节第 1–6 步），返回全部诊断。给出 sources / remove 时校验候选（当前草稿——无草稿时为发布版本——"+
			"叠加 sources、去掉 remove），不保存；另返回 candidate：基线与候选的 contentHash、相对基线的资源级变更（before / after 完整文本、afterHash、requires）。",
		inSchema(false, candidateIn), outSchema(`"valid":{"type":"boolean"},`+diagOut+`,"candidate":{"type":"object","properties":{`+
			`"baseContentHash":{"type":"string"},"contentHash":{"type":"string"},"changes":{"type":"array","items":{"type":"object","properties":{`+
			`"change":{"type":"string","enum":["added","modified","removed"]},"kind":{"type":"string"},"name":{"type":"string"},"id":{"type":"string"},"title":{"type":"string"},`+
			`"before":{"type":"string"},"after":{"type":"string"},"afterHash":{"type":"string"},"requires":{"type":"array","items":{"type":"string"}}},`+
			`"required":["change","kind","name","id","requires"]}}},"required":["baseContentHash","contentHash","changes"]}`, "valid", "diagnostics"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[DraftEdit](c)
			if err != nil {
				return nil, err
			}
			if in.empty() {
				return value(s.Validate(ctx, key))
			}
			return value(s.ValidateCandidate(ctx, key, in))
		}, ex("校验草稿", `{}`))

	planSpec := s.query(key, "dsl.draft.plan", "生成迁移计划",
		"返回草稿与当前发布版本的资源级差异、迁移计划（步骤、阶段、风险等级）、面向业务用户的一句话摘要（summary，不含表名与 SQL）与技术说明（text）。草稿校验失败时返回 validation_failed。"+
			"给出 sources / remove 时对候选（同 dsl.draft.validate）生成差异与计划，不保存，contentHash 为候选的哈希；不能与 rehearse 同时使用。"+
			"rehearse 为 true 时另在临时 schema 中预演计划（抽样数据），返回每步耗时、锁与失败。",
		inSchema(false, `"rehearse":{"type":"boolean","description":"在临时 schema 中预演计划"},`+candidateIn),
		outSchema(`"risk":{"type":"string","enum":["low","medium","high","critical"]},"summary":{"type":"string"},"text":{"type":"string"},`+
			`"executable":{"type":"boolean"},"changes":{"type":"array"},"contentHash":{"type":"string"},"plan":{"type":"object"},`+
			`"rehearsal":{"type":"object"}`, "risk", "text", "executable"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct {
				PlanOptions
				DraftEdit
			}](c)
			if err != nil {
				return nil, err
			}
			if !in.DraftEdit.empty() {
				return value(s.PlanCandidate(ctx, key, in.DraftEdit, in.PlanOptions))
			}
			return value(s.PlanWith(ctx, key, in.PlanOptions))
		}, ex("预览迁移计划", `{}`))

	publish := s.mutation(key, "dsl.publish", "发布 DSL",
		"发布当前草稿：重新校验并生成迁移计划，写入迁移并在后台执行；用 migration.get 查询进度。contentHash 可选，指定时草稿内容必须未变。",
		contract.RiskMedium, contract.ConfirmHuman,
		inSchema(true, `"contentHash":{"type":"string","description":"dsl.draft.plan 返回的 contentHash","x-zeokeel-internal":true}`),
		outSchema(`"migrationId":{"type":"string"},"status":{"type":"string"},"risk":{"type":"string"},"planText":{"type":"string"},"summary":{"type":"string"}`, "migrationId", "status"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct {
				ContentHash string `json:"contentHash"`
			}](c)
			if err != nil {
				return nil, err
			}
			return value(s.Publish(ctx, key, actor(c), in.ContentHash))
		}, ex("发布草稿", `{}`))
	// 确认页展示迁移计划（风险按计划，第 6.15 节）。
	publish.DryRun = func(ctx context.Context, _ *contract.Call) (string, error) {
		p, err := s.Plan(ctx, key)
		if err != nil {
			return "", err
		}
		return confirmPreview(p), nil // 摘要 + 技术详情（含 "风险：…" 行）；实际风险由 EffectiveRisk 给出
	}

	rollback := s.mutation(key, "dsl.rollback", "回滚到历史版本",
		"把指定历史版本保存时的 DSL 原文存为草稿（保留稳定 ID）并返回迁移计划：该版本之后新增的字段与对象在发布时移入回收站（trashDays 天内可恢复），记录数据不回退。"+
			"不发布：确认计划后调用 dsl.publish。已有内容不同的草稿时返回 conflict，replaceDraft 为 true 时覆盖。"+
			"dryRun 为 true 时只预览计划、不写草稿（replacesDraft 表示确认后会覆盖已有草稿）。",
		contract.RiskMedium, contract.ConfirmNone,
		inSchema(true, `"toVersion":{"type":"integer","minimum":1,"description":"要回滚到的版本号（dsl.versions）"},`+
			`"replaceDraft":{"type":"boolean","default":false,"description":"已有未发布的草稿时是否覆盖"},`+
			`"dryRun":{"type":"boolean","default":false,"description":"只预览迁移计划，不写草稿"}`, "toVersion"),
		json.RawMessage(releaseOut),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct {
				ToVersion    int  `json:"toVersion"`
				ReplaceDraft bool `json:"replaceDraft"`
				DryRun       bool `json:"dryRun"`
			}](c)
			if err != nil {
				return nil, err
			}
			if in.DryRun {
				return value(s.RollbackPreview(ctx, key, in.ToVersion))
			}
			return value(s.Rollback(ctx, key, in.ToVersion, actor(c), in.ReplaceDraft))
		}, ex("回滚到版本 1", `{"toVersion":1,"replaceDraft":true}`))

	migList := s.query(key, "migration.list", "迁移列表", "按创建时间倒序列出迁移（状态、风险、阶段、错误）。",
		inSchema(false, limit), outSchema(`"items":{"type":"array","items":{"type":"object"}}`, "items"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ Limit int }](c)
			if err != nil {
				return nil, err
			}
			ms, err := s.ListMigrations(ctx, key, lim(in.Limit))
			if ms == nil {
				ms = []*Migration{}
			}
			return value(map[string]any{"items": ms}, err)
		}, ex("最近的迁移", `{"limit":20}`))

	migGet := s.query(key, "migration.get", "迁移详情", "读取迁移的状态、计划说明与各步骤的执行情况（状态、尝试次数、错误、开始与完成时间；备份与回填步骤的进度 rows / total）。",
		inSchema(false, `"id":{"type":"string","pattern":"^mig_[0-9A-HJKMNP-TV-Z]{26}$","description":"迁移 ID"}`, "id"),
		outSchema(migrationOut, "id", "status"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ ID string }](c)
			if err != nil {
				return nil, err
			}
			return value(s.GetMigration(ctx, key, in.ID))
		}, ex("查看迁移", `{"id":"`+ExampleMigrationID+`"}`))

	idIn := inSchema(true, `"id":{"type":"string","pattern":"^mig_[0-9A-HJKMNP-TV-Z]{26}$","description":"迁移 ID"}`, "id")
	resume := s.mutation(key, "migration.resume", "续跑迁移",
		"续跑暂停或失败的迁移：从未完成的步骤继续（已完成的步骤不重复执行）。已完成的迁移原样返回。实际风险取迁移计划的风险（最低 medium）。",
		contract.RiskMedium, contract.ConfirmHuman, idIn, outSchema(migrationOut, "id", "status"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ ID string }](c)
			if err != nil {
				return nil, err
			}
			return value(s.Resume(ctx, key, actor(c), in.ID))
		}, ex("续跑迁移", `{"id":"`+ExampleMigrationID+`"}`))
	abort := s.mutation(key, "migration.abort", "中止迁移",
		"中止尚未发布新版本的迁移（approved、paused、failed）：释放迁移权，草稿保持不变；已执行的扩展变更由 migration.drift_check 报告。实际风险取迁移计划的风险（最低 medium）。",
		contract.RiskMedium, contract.ConfirmHuman, idIn, outSchema(migrationOut, "id", "status"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ ID string }](c)
			if err != nil {
				return nil, err
			}
			return value(s.Abort(ctx, key, actor(c), in.ID))
		}, ex("中止迁移", `{"id":"`+ExampleAbortMigrationID+`"}`))
	driftOut := outSchema(`"snapshotNo":{"type":"integer"},"differences":{"type":"array","items":{"type":"object"}},"blocking":{"type":"boolean"},"text":{"type":"string"}`,
		"differences", "blocking")
	driftCheck := s.query(key, "migration.drift_check", "检测结构漂移",
		"比较当前快照的物理模型与数据库实际结构：缺失、定义不同、多出的表、列、索引、外键、策略。blocking=true 时阻止发布。",
		inSchema(false, ``), driftOut,
		func(ctx context.Context, _ *contract.Call) (*contract.Result, error) {
			return value(s.DriftCheck(ctx, key))
		}, ex("检测漂移", `{}`))
	driftAccept := s.mutation(key, "migration.drift_accept", "接受结构漂移",
		"以数据库实际结构为准写入新快照。只接受托管索引定义不同；其他阻止性差异请使用 migration.drift_repair。",
		contract.RiskHigh, contract.ConfirmHuman, inSchema(true, ``),
		outSchema(`"snapshotNo":{"type":"integer"},"accepted":{"type":"integer"}`, "snapshotNo", "accepted"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			return value(s.DriftAccept(ctx, key, actor(c)))
		}, ex("接受漂移", `{}`))
	pubOut := outSchema(`"migrationId":{"type":"string"},"status":{"type":"string"},"risk":{"type":"string"},"planText":{"type":"string"}`, "migrationId", "status")
	driftRepair := s.mutation(key, "migration.drift_repair", "修复结构漂移",
		"生成并执行修复迁移，使数据库结构恢复为当前快照的物理模型（创建缺失的对象、删除多出的托管索引与外键、恢复不同的定义；多出的列与表不删除）。没有阻止性差异时 status=nothing。",
		contract.RiskCritical, contract.ConfirmHuman, inSchema(true, ``), pubOut,
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			return value(s.DriftRepair(ctx, key, actor(c)))
		}, ex("修复漂移", `{}`))
	driftRepair.Reauth = true
	aliasExpire := s.mutation(key, "dsl.alias.expire", "立即清理期满别名",
		"立即执行别名期满清理（平时由每天 03:00 的定时任务执行）：去掉快照中已超过 retention.aliasDays 的旧表名与旧字段名，"+
			"写入新快照使旧名不再被接受。别名只是元数据，不改数据库结构；有迁移进行中时 skipped=true。",
		contract.RiskLow, contract.ConfirmNone, inSchema(true, ``),
		outSchema(`"removed":{"type":"integer"},"snapshotNo":{"type":"integer"},"skipped":{"type":"boolean"}`, "removed"),
		func(ctx context.Context, _ *contract.Call) (*contract.Result, error) {
			return value(s.ExpireAliases(ctx, key))
		}, ex("清理期满别名", `{}`))
	trashList := s.query(key, "trash.list", "回收站列表", "列出回收站中的字段、对象与备份表（原名、回收站中的名字、删除时间、到期时间）。",
		inSchema(false, `"status":{"type":"string","enum":["trashed","restored","purged"],"description":"默认 trashed"}`),
		outSchema(`"items":{"type":"array","items":{"type":"object"}}`, "items"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ Status string }](c)
			if err != nil {
				return nil, err
			}
			items, err := s.ListTrash(ctx, key, in.Status)
			return value(map[string]any{"items": items}, err)
		}, ex("回收站中的项", `{}`))
	trashRestore := s.mutation(key, "trash.restore", "从回收站恢复",
		"把回收站中的字段或对象恢复到原名（原名必须仍然可用）：生成恢复迁移并在后台执行，重建约束并发布含该字段或对象的新 DSL 版本。删除期间新增的行在恢复的列中为空（原来 notNull 时用默认值回填）。",
		contract.RiskMedium, contract.ConfirmNone,
		inSchema(true, `"id":{"type":"string","format":"uuid","description":"回收站登记 ID（trash.list 返回）"}`, "id"),
		pubOut,
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ ID uuid.UUID }](c)
			if err != nil {
				return nil, err
			}
			return value(s.RestoreTrash(ctx, key, actor(c), in.ID))
		}, ex("恢复回收站中的字段", `{"id":"`+ExampleTrashID+`"}`))
	trashPurge := s.mutation(key, "trash.purge", "清理回收站",
		"物理删除回收站中的项（不可恢复）：生成清理迁移并在后台执行。ids 省略时清理全部已到期的项；没有可清理的项时 status=nothing。",
		contract.RiskHigh, contract.ConfirmHuman,
		inSchema(true, `"ids":{"type":"array","items":{"type":"string","format":"uuid"},"maxItems":200,"description":"回收站登记 ID；省略时为全部已到期的项"}`),
		pubOut,
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct{ IDs []uuid.UUID }](c)
			if err != nil {
				return nil, err
			}
			return value(s.PurgeTrash(ctx, key, actor(c), in.IDs))
		}, ex("清理已到期的项", `{}`))
	outline, read, search, refs := s.readSpecs(key)
	return []contract.CapabilitySpec{get, sch, versions, save, revert, draftGet, validate, planSpec, publish, rollback, migList, migGet,
		outline, read, search, refs,
		resume, abort, driftCheck, driftAccept, driftRepair, aliasExpire, trashList, trashRestore, trashPurge, s.loadStatusSpec(key)}
}

// readSpecs 是大应用的按需读取能力（ADR-511）：读当前草稿，无草稿时为当前发布版本。
func (s *Service) readSpecs(key string) (outline, read, search, refs contract.CapabilitySpec) {
	outline = s.query(key, "dsl.outline", "DSL 大纲",
		"列出全部资源：kind、name、稳定 ID、标题、资源文本哈希（按路径修改时的 ifHash）、起始行、结束行与行数、一行摘要（对象的字段、视图的对象与类型等）。"+
			"大应用先看大纲，再用 dsl.read 只读要改的资源。单次结果不超过 16 KB，nextOffset 非空时用它取下一页。",
		inSchema(false, `"kind":{"type":"string","description":"只列该 kind，例如 Object"},`+
			`"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":1000}`),
		outSchema(`"source":{"type":"string","enum":["draft","published"]},"contentHash":{"type":"string"},"total":{"type":"integer"},`+
			`"items":{"type":"array","items":{"type":"object"}},"nextOffset":{"type":"integer"}`, "source", "total", "items"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[OutlineInput](c)
			if err != nil {
				return nil, err
			}
			return value(s.Outline(ctx, key, in))
		}, ex("全部资源", `{}`), ex("只看对象", `{"kind":"Object"}`))
	read = s.query(key, "dsl.read", "读取 DSL 资源",
		"读取一个资源的原文，或其中一个 JSON Pointer 路径的原文（含键所在行、缩进与注释），带资源哈希与在整份 DSL 中的行号。"+
			"deps 为 true 时附带它引用的其他资源的签名（对象的字段、类型、可选值、引用目标、状态机），不必再读那些资源。"+
			"资源文本超过 16 KB 时截断，用返回的 nextLine 作为 fromLine 继续读。",
		inSchema(false, `"resource":{"type":"string","minLength":1,"description":"<Kind>/<name> 或稳定 ID"},`+
			`"path":{"type":"string","description":"JSON Pointer，例如 /spec/stateMachine；省略时读整个资源"},`+
			`"deps":{"type":"boolean","description":"附带依赖资源的签名"},"fromLine":{"type":"integer","minimum":1}`, "resource"),
		outSchema(`"kind":{"type":"string"},"name":{"type":"string"},"id":{"type":"string"},"hash":{"type":"string"},"path":{"type":"string"},`+
			`"text":{"type":"string"},"startLine":{"type":"integer"},"endLine":{"type":"integer"},"nextLine":{"type":"integer"},"deps":{"type":"array"}`,
			"kind", "name", "hash", "text"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[ReadInput](c)
			if err != nil {
				return nil, err
			}
			return value(s.Read(ctx, key, in))
		}, ex("读应用的时区设置", `{"resource":"`+ExampleAppID+`","path":"/spec/timezone"}`))
	search = s.query(key, "dsl.search", "搜索 DSL",
		"在资源的字符串值（keys 为 true 时也匹配键名）中查找：默认不区分大小写的子串，regexp 为 true 时为 RE2 正则。返回资源、JSON Pointer 路径、行号与命中的值。",
		inSchema(false, `"query":{"type":"string","minLength":1},"kind":{"type":"string"},"regexp":{"type":"boolean"},"keys":{"type":"boolean"},`+
			`"limit":{"type":"integer","minimum":1,"maximum":200}`, "query"),
		outSchema(`"hits":{"type":"array","items":{"type":"object"}}`, "hits"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[SearchInput](c)
			if err != nil {
				return nil, err
			}
			hits, err := s.Search(ctx, key, in)
			return value(map[string]any{"hits": hits}, err)
		}, ex("搜索字段标题", `{"query":"客户名称"}`))
	refs = s.query(key, "dsl.refs", "查找引用",
		"找出引用某个资源或对象字段的全部位置（改名、删除前的影响分析）：由检查器判定——把目标换成不存在的名字后检查器报错的位置就是引用处，"+
			"覆盖字段列表、表达式、权限、流程参数、事件过滤、脚本 ctx.call 等全部引用。mentions 是文本中出现该名字但不是引用的位置（说明、提示词等），供人判断。",
		inSchema(false, `"target":{"type":"string","minLength":1,"description":"<Kind>/<name> 或稳定 ID；对象字段写 Object/<对象>#<字段>"}`, "target"),
		outSchema(`"target":{"type":"string"},"sites":{"type":"array","items":{"type":"object"}},"mentions":{"type":"array","items":{"type":"object"}}`, "target", "sites", "mentions"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			in, err := decode[struct {
				Target string `json:"target"`
			}](c)
			if err != nil {
				return nil, err
			}
			return value(s.References(ctx, key, in.Target))
		}, ex("字段被哪里用到", `{"target":"Object/customer#name"}`))
	return
}
