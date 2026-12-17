package platform

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 能力清单 ----

func (s *Service) skillSpecs() []contract.CapabilitySpec {
	itemProps := prop("id", uuidType) + "," +
		prop("name", `{"type":"string","description":"Skill 名称"}`) + "," +
		prop("version", `{"type":"integer","minimum":1,"description":"版本号；update 生成新版本并递增"}`) + "," +
		prop("title", `{"type":"string","description":"显示名（取自 spec.metadata.title）"}`) + "," +
		prop("scopeLevel", `{"type":"string","enum":["builtin","org","department","personal"],"description":"归属层级（personal 仅出现在管理员预览已申请分享的个人技能时）"}`) + "," +
		prop("ownerDeptId", `{"type":["string","null"],"format":"uuid","description":"归属部门；仅 department 级非空"}`) + "," +
		prop("enabled", `{"type":"boolean","description":"是否启用；同名只允许一个版本启用"}`) + "," +
		prop("createdBy", uuidType) + "," + prop("updatedAt", dateTime)
	itemOut := outSchema(itemProps, "id", "name", "version", "title", "scopeLevel", "enabled", "createdBy", "updatedAt")
	grantProps := prop("subjectType", `{"type":"string","enum":["user","group","department"]}`) + "," +
		prop("subjectId", uuidType) + "," + prop("includeSubDepartments", `{"type":"boolean"}`)
	grantSchema := `{"type":"object","properties":{` + grantProps + `},"required":["subjectType","subjectId","includeSubDepartments"]}`
	getOut := outSchema(itemProps+","+
		prop("spec", `{"type":"string","description":"Skill YAML 原文（apiVersion 为本部署 dsl.api_group + /v1）"}`)+","+
		prop("grants", `{"type":"array","items":`+grantSchema+`,"description":"当前有效分发（不含已撤回）"}`),
		"id", "name", "version", "title", "scopeLevel", "enabled", "createdBy", "updatedAt", "spec", "grants")

	nameIn := `{"type":"string","minLength":1,"maxLength":64,"description":"Skill 名称：小写字母、数字、- 与 _，以字母开头，须与 spec.metadata.name 一致"}`
	specIn := `{"type":"string","minLength":1,"description":"Skill YAML 原文：kind=Skill；apiVersion=<本部署 dsl.api_group>/v1；metadata.name/title、spec.when/capabilities/prompt 必填"}`
	scopeIn := `{"type":"object","properties":{"level":{"type":"string","enum":["builtin","org","department"],"description":"归属层级；省略时按 ownerDeptId 推导（有部门即 department，否则 org）"},"ownerDeptId":{"type":["string","null"],"format":"uuid","description":"归属部门；department 级必填"}},"additionalProperties":false}`
	subjectTypeIn := `{"type":"string","enum":["user","group","department"],"description":"分发对象类型"}`
	includeSubIn := `{"type":"boolean","description":"仅 department 主体：是否包含下级部门成员（user / group 为 true 时 validation_failed）"}`

	list := querySpec("platform.skill.list", "Skill 列表",
		"列出 Skill（不含 spec 原文与分发明细）。平台管理员看到全部未删除版本；分级管理员看到范围内部门级 Skill 及已分发给自己的启用 Skill；其他用户只看到已分发给自己的启用 Skill。",
		prop("name", `{"type":"string","maxLength":64,"description":"按名称精确过滤"}`)+","+
			prop("scopeLevel", `{"type":"string","enum":["builtin","org","department"]}`)+","+
			prop("ownerDeptId", uuidType)+","+prop("enabled", `{"type":"boolean"}`)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":500,"default":200}`),
		outSchema(`"items":{"type":"array","items":`+itemOut+`}`, "items"), s.skillList,
		ex("全部 Skill", `{}`, `{"items":[]}`))
	get := querySpec("platform.skill.get", "Skill 详情",
		"读取一个 Skill 的元数据、YAML 原文与当前有效分发。越权读取返回 forbidden。",
		prop("id", uuidType), getOut, s.skillGet,
		ex("读取合同审核 Skill", `{"id":"`+skillExContractID+`"}`, string(skillExampleOut(skillExContractID, "contract-review", 1, "合同审核", skillScopeOrg, "", true, skillExSpecContract, nil))))
	get.Input = json.RawMessage(objSchema(prop("id", uuidType), "id"))

	create := mutationSpec("platform.skill.create", "新建 Skill",
		"创建一个 Skill（version 1，启用）。name 在当前没有启用中同名 Skill 时可用（若有同名启用版本返回 validation_failed，请用 update 建新版本）。capabilities 必须是创建者当前可调能力的子集（否则 forbidden）。平台管理员默认 scope=org；分级管理员默认归属其管理范围根部门，且只能创建 department 级 Skill。",
		contract.RiskHigh, false, prop("name", nameIn)+","+prop("spec", specIn)+","+prop("scope", scopeIn), getOut,
		[]string{"name", "spec"}, s.skillCreate,
		ex("新建示例 Skill", string(skillExIn(map[string]any{"name": "example-created", "spec": skillExSpecCreated})),
			string(skillExampleOut("0193a5c0-0000-7000-8000-00000000e010", "example-created", 1, "示例新建技能", skillScopeOrg, "", true, skillExSpecCreated, nil))))
	update := mutationSpec("platform.skill.update", "更新 Skill（生成新版本）",
		"按 name 更新 Skill：生成新版本（version = 最大版本 + 1，新 id），停用原启用版本，并把原启用版本的有效分发复制到新版本；可同时修改 scope（省略则沿用）。capabilities 必须是操作者当前可调能力的子集。",
		contract.RiskHigh, true, prop("name", nameIn)+","+prop("spec", specIn)+","+prop("scope", scopeIn), getOut,
		[]string{"name", "spec"}, s.skillUpdate,
		ex("更新合同审核副本", string(skillExIn(map[string]any{
			"name": "contract-review-copy", "spec": skillExSpecCopy,
			"scope": map[string]any{"level": "department", "ownerDeptId": exDeptSales},
		})), string(skillExampleOut("0193a5c0-0000-7000-8000-00000000e011", "contract-review-copy", 2, "合同审核副本", skillScopeDepartment, exDeptSales, true, skillExSpecCopy, nil))))
	enable := mutationSpec("platform.skill.enable", "启用 Skill 版本",
		"启用一个 Skill 版本。同名只允许一个版本处于启用状态：已有其他启用版本时返回 conflict（需先停用）。已启用时幂等。",
		contract.RiskHigh, false, prop("id", uuidType), getOut, []string{"id"}, s.skillEnable,
		ex("启用示例 Skill", `{"id":"`+skillExEnableID+`"}`, string(skillExampleOut(skillExEnableID, "example-enable", 1, "示例启用技能", skillScopeOrg, "", true, skillExSpecEnable, nil))))
	disable := mutationSpec("platform.skill.disable", "停用 Skill 版本",
		"停用一个 Skill 版本（已停用时幂等）。停用后不再出现在任何用户的懒加载索引中；任务中途停用不打断进行中的任务，下一回合起从工具集移除。",
		contract.RiskHigh, false, prop("id", uuidType), getOut, []string{"id"}, s.skillDisable,
		ex("停用示例 Skill", `{"id":"`+skillExDisableID+`"}`, string(skillExampleOut(skillExDisableID, "example-disable", 1, "示例停用技能", skillScopeOrg, "", false, skillExSpecDisable, nil))))
	del := mutationSpec("platform.skill.delete", "删除 Skill 版本",
		"软删除一个 Skill 版本（deleted_at，同时停用）；历史版本行保留，名称可在无启用版本后重新创建。输出为该版本删除后的形态（enabled=false）。",
		contract.RiskHigh, true, prop("id", uuidType), getOut, []string{"id"}, s.skillDelete,
		ex("删除示例 Skill", `{"id":"`+skillExDeleteID+`"}`, string(skillExampleOut(skillExDeleteID, "example-temp", 1, "示例临时技能", skillScopeOrg, "", false, skillExSpecTemp, nil))))

	grantIn := prop("skillId", uuidType) + "," + prop("subjectType", subjectTypeIn) + "," + prop("subjectId", uuidType) + "," + prop("includeSubDepartments", includeSubIn)
	grant := mutationSpec("platform.skill.grant", "分发 Skill",
		"把 Skill 分发给用户 / 用户组 / 部门（部门可含下级）。同一主体重复分发幂等（更新 includeSubDepartments）；已撤回的授权再次分发即恢复。分级管理员只能分发本部门及下级范围内的 Skill 与对象（用户、部门、归属与全部成员都在范围内的用户组），越界返回 forbidden。输出同 get。",
		contract.RiskHigh, false, grantIn, getOut, []string{"skillId", "subjectType", "subjectId"}, s.skillGrant,
		ex("分发给张三", `{"skillId":"`+skillExContractID+`","subjectType":"user","subjectId":"`+exUserZhang+`"}`,
			string(skillExampleOut(skillExContractID, "contract-review", 1, "合同审核", skillScopeOrg, "", true, skillExSpecContract, []skillGrantOut{{SubjectType: "user", SubjectID: uuid.MustParse(exUserZhang)}}))))
	revoke := mutationSpec("platform.skill.revoke", "撤回 Skill 分发",
		"撤回一条分发（按 skillId + subjectType + subjectId 定位；includeSubDepartments 不参与定位）。不存在或已撤回的授权按幂等空操作处理。分级管理员只能撤回管理范围内的主体，越界返回 forbidden。输出同 get。",
		contract.RiskHigh, false, grantIn, getOut, []string{"skillId", "subjectType", "subjectId"}, s.skillRevoke,
		ex("撤回张三的分发", `{"skillId":"`+skillExContractID+`","subjectType":"user","subjectId":"`+exUserZhang+`"}`,
			string(skillExampleOut(skillExContractID, "contract-review", 1, "合同审核", skillScopeOrg, "", true, skillExSpecContract, nil))))

	return []contract.CapabilitySpec{list, get, create, update, enable, disable, del, grant, revoke}
}

// ---- 示例契约数据 ----

const (
	skillExSpecContract = `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: contract-review
  title:
    zh: 合同审核
    en: Contract Review
spec:
  when: 用户要求审核合同、检查条款、对比版本
  capabilities: [crm.contract.get, crm.contract.update, file.read]
  prompt: |
    你是合同审核专家。检查：金额与付款条件是否匹配、违约责任是否对等。
    发现问题时列出条款编号，不要自行修改，先报告。
  resources: [checklist.pdf, clause-templates.md]
  scope: {departments: [法务部], roles: [contract_reviewer]}
`
	skillExSpecCopy = `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: contract-review-copy
  title:
    zh: 合同审核副本
    en: Contract Review Copy
spec:
  when: 用户要求复核合同
  capabilities: [crm.contract.get, file.read]
  prompt: |
    你是合同复核专家。复核前先列出待核对条款。
  resources: [checklist.pdf]
`
	skillExSpecTemp = `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: example-temp
  title:
    zh: 示例临时技能
    en: Example Temp
spec:
  when: 示例临时任务
  capabilities: [platform.user.me]
  prompt: |
    这是一个示例临时技能。
`
	skillExSpecDisable = `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: example-disable
  title:
    zh: 示例停用技能
    en: Example Disable
spec:
  when: 示例停用
  capabilities: [platform.user.me]
  prompt: |
    这是一个示例停用技能。
`
	skillExSpecEnable = `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: example-enable
  title:
    zh: 示例启用技能
    en: Example Enable
spec:
  when: 示例启用
  capabilities: [platform.user.me]
  prompt: |
    这是一个示例启用技能。
`
	skillExSpecCreated = `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: example-created
  title:
    zh: 示例新建技能
    en: Example Created
spec:
  when: 用户要求使用示例技能
  capabilities: [platform.user.me, platform.org.search]
  prompt: |
    这是一个示例新建技能。
`
)

// skillExIn 构造示例输入 JSON。
func skillExIn(fields map[string]any) json.RawMessage {
	b, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return b
}

// skillExampleOut 构造 Skill 输出示例（平台管理员创建、固定 updatedAt；仅用于文档与契约测试的 schema 校验）。
func skillExampleOut(id, name string, version int, title, level, owner string, enabled bool, spec string, grants []skillGrantOut) json.RawMessage {
	item := skillItemOut{
		ID: uuid.MustParse(id), Name: name, Version: version, Title: title, ScopeLevel: level,
		Enabled: enabled, CreatedBy: uuid.MustParse(exAdminUser),
		UpdatedAt: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),
	}
	if owner != "" {
		o := uuid.MustParse(owner)
		item.OwnerDeptID = &o
	}
	if grants == nil {
		grants = []skillGrantOut{}
	}
	b, err := json.Marshal(skillOut{skillItemOut: item, Spec: spec, Grants: grants})
	if err != nil {
		panic(err)
	}
	return b
}
