package platform

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Skill 体系（第 20.4.4 节、第 8.11.1 节、第 10.13 节、ADR-161）。
//
// 设计要点：
//   - 定义：platform.skill 每行是一个版本（name + version 唯一）；同名只允许一个版本启用（ux_skill_enabled）。
//     create 新建一个名称（已有同名启用版本时拒绝）；update 按 name 生成新版本（新 id，旧启用版本停用，
//     有效分发复制到新版本）；enable / disable / delete 按 id 操作版本。delete 是软删除（deleted_at）。
//   - 作用域：scope_level ∈ {builtin, org, department}；department 级必须有 owner_dept_id（ck_skill_scope）。
//     scope 输入为 {level?, ownerDeptId?}；省略 level 时按 ownerDeptId 推导（有部门即 department，否则 org）。
//     平台管理员可创建 / 管理任意级别；分级管理员（org_admin）只能创建 / 管理 / 分发归属在其管理范围
//     （adminScope，本部门及下级）内的 department 级 Skill。
//   - 分发：platform.skill_grant 按 user / group / department（可含下级）授予；用户匹配取并集（多部门、多组、
//     直接授予都算）。org_admin 只能把 Skill 授予范围内的用户、部门、用户组（组的归属部门与全部成员都在范围内）。
//   - 创建约束：spec.capabilities 必须是创建者（update 时为操作者）当前可调能力的子集（否则 forbidden）。平台层
//     无法直接读取 registry 能力目录，故通过 CapabilityCatalog 的可选扩展接口 SkillCapabilityCatalog 注入
//     （见 checkSkillCapabilities）；未实现该接口时跳过子集校验（降级，cmd/zeokeel 接入后生效）。
//   - 懒加载：SkillsForUser 返回任务开始时下发的索引（name/title/when，≤ MaxSkillIndex 条）；SkillForUser 按名
//     加载完整定义；加载时实际工具集 = IntersectSkillCaps(Skill.capabilities, 接收者可调能力, 任务卡 allowedCaps)。
//     接收者能力目录不可得时由调用方把可调能力集合传给该纯函数（空集合表示无能力，不是不限制）。
//   - spec 存储：platform.skill.spec 是 jsonb，按 05-dsl.md「保存原文」的要求把 YAML 原文作为 JSON 字符串
//     存入（写入 to_jsonb($text)，读取 spec #>> '{}'）；get 返回的 spec 与提交的 YAML 文本逐字节一致。
//   - apiVersion 校验：必须等于本部署 dsl.api_group + "/v1"（不硬编码组名）；metadata.id 由平台生成
//     （记录 id），spec 中不得提供。
const (
	// MaxSkillIndex 是任务开始前下发给模型的 Skill 索引上限（20.4.4：上限 50 条）。
	MaxSkillIndex = 50
	// MaxSkillsPerTask 是单任务最多同时加载的 Skill 数（20.4.4）。
	MaxSkillsPerTask = 3

	skillScopeBuiltin    = "builtin"
	skillScopeOrg        = "org"
	skillScopeDepartment = "department"

	// 示例契约（platform.skill.* 的 Examples）使用的固定 Skill ID。
	skillExContractID = "0193a5c0-0000-7000-8000-00000000e001"
	skillExCopyID     = "0193a5c0-0000-7000-8000-00000000e002"
	skillExDeleteID   = "0193a5c0-0000-7000-8000-00000000e003"
	skillExDisableID  = "0193a5c0-0000-7000-8000-00000000e004"
	skillExEnableID   = "0193a5c0-0000-7000-8000-00000000e005"
)

// SkillIndex 是任务开始时下发给模型的 Skill 索引项（20.4.4：只含 name / title / when，上限 50 条）。
type SkillIndex struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	When  string `json:"when"`
	// Personal / Trial：本人的个人技能、试用中（索引尾注用，ADR-336）。
	Personal bool `json:"personal,omitempty"`
	Trial    bool `json:"trial,omitempty"`
}

// SkillDefinition 是按名加载（load_skill）所需的完整 Skill 定义：已启用且已分发给该用户（20.4.4）。
type SkillDefinition struct {
	ID           uuid.UUID
	Name         string
	Version      int
	Title        string
	When         string
	Capabilities []string
	Prompt       string
	Resources    []string
	UpdatedAt    time.Time
	// 个人技能与结构化字段（ADR-335～338）：Personal 表示本人的个人技能（作者即任务所有者）。
	Personal bool
	Trial    bool
	Steps    []skillStep
	Inputs   []skillInput
	Outputs  []skillOutput
	Notes    []skillNote
	Files    []skillFile
}

// SkillCapabilityCatalog 是 CapabilityCatalog 的可选扩展：platform 在 create / update Skill 时用它校验
// spec.capabilities ⊆ 操作者当前可调能力（第 8.11.1 节）。由 cmd/zeokeel 的 Catalog 适配器实现
// （例如以 registry.ListFor(ctx, p, "") 返回的能力 ID）。未实现时 platform 无法得知能力目录，跳过子集校验
// （降级；平台其余行为不受影响）。
type SkillCapabilityCatalog interface {
	CallableCapabilities(ctx context.Context, p *contract.Principal) ([]string, error)
}

// IntersectSkillCaps 计算加载 Skill 时的实际生效能力（20.4.4、8.11.1）：
//
//	Skill.capabilities ∩ 接收者当前可调能力 ∩ 任务卡 allowedCaps
//
// 输入：skillCaps 为 Skill 声明顺序的能力 ID；receiverCaps 为接收者当前可调能力（能力级授权后的集合）；
// allowedCaps 为任务卡 allowedCaps。输出：按 skillCaps 顺序、去重后的能力 ID；任一方为空则结果为空
// （空 allowedCaps 表示任务卡没有授权任何能力，不是「不限制」）。纯函数，接收者能力目录不可得时由调用方
// 提供集合；每次加载都应重算，不复用上一次结果。
func IntersectSkillCaps(skillCaps, receiverCaps, allowedCaps []string) []string {
	receiver := make(map[string]bool, len(receiverCaps))
	for _, c := range receiverCaps {
		receiver[c] = true
	}
	allowed := make(map[string]bool, len(allowedCaps))
	all := false
	for _, c := range allowedCaps {
		allowed[c] = true
		all = all || c == contract.AgentAllCaps
	}
	out := make([]string, 0, len(skillCaps))
	seen := make(map[string]bool, len(skillCaps))
	for _, c := range skillCaps {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] || !receiver[c] || (!all && !allowed[c]) {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

// ---- YAML 解析与校验 ----

var skillNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// validateSkillName 校验 Skill 名称（同时用于 spec.metadata.name 与输入 name）。
func validateSkillName(name string) *contract.Error {
	if name == "" {
		return validation("name", reasonRequired, "name 不能为空")
	}
	if !skillNameRe.MatchString(name) {
		return validation("name", reasonInvalid, "name 只能包含小写字母、数字、- 与 _，以字母开头，长度 1–64")
	}
	return nil
}

// validateAdminSkillName 在 validateSkillName 之外保留 personal- 前缀给个人技能（ADR-335）。
func validateAdminSkillName(name string) *contract.Error {
	if cerr := validateSkillName(name); cerr != nil {
		return cerr
	}
	if strings.HasPrefix(name, personalSkillNamePrefix) {
		return validation("name", reasonInvalid, "名称不能以 personal- 开头（保留给员工的个人技能）")
	}
	return nil
}

type skillYAML struct {
	APIVersion string        `yaml:"apiVersion"`
	Kind       string        `yaml:"kind"`
	Metadata   skillMetaYAML `yaml:"metadata"`
	Spec       skillSpecYAML `yaml:"spec"`
}

type skillMetaYAML struct {
	Name        string            `yaml:"name"`
	ID          string            `yaml:"id"`
	Title       any               `yaml:"title"`
	Titles      map[string]string `yaml:"titles"`
	Description string            `yaml:"description"`
	Labels      map[string]string `yaml:"labels"`
	Annotations map[string]string `yaml:"annotations"`
}

type skillSpecYAML struct {
	When         string              `yaml:"when"`
	Capabilities []string            `yaml:"capabilities"`
	Prompt       string              `yaml:"prompt"`
	Resources    []string            `yaml:"resources"`
	Scope        *skillSpecScopeYAML `yaml:"scope"`
	// 可选的结构化字段（ADR-335，参考 SOP.md 思路）：步骤与门控、输入、产出。
	Steps   []skillStep   `yaml:"steps"`
	Inputs  []skillInput  `yaml:"inputs"`
	Outputs []skillOutput `yaml:"outputs"`
}

type skillSpecScopeYAML struct {
	Departments []string `yaml:"departments"`
	Roles       []string `yaml:"roles"`
}

// parsedSkill 是通过校验的 Skill 定义（YAML 的结构化视图，供输出、能力子集校验与懒加载使用）。
type parsedSkill struct {
	Name             string
	Title            string
	When             string
	Capabilities     []string
	Prompt           string
	Resources        []string
	ScopeDepartments []string
	ScopeRoles       []string
	Steps            []skillStep
	Inputs           []skillInput
	Outputs          []skillOutput
}

// skillDisplayTitle 从 metadata.title（字符串或多语言映射）取出用于列表 / 索引的显示名。
// 多语言映射按 zh → zh-CN/zh-Hans → en → 其余按键排序 的顺序选择。
func skillDisplayTitle(title any) (string, *contract.Error) {
	switch t := title.(type) {
	case nil:
		return "", validation("spec", reasonRequired, "spec.metadata.title 不能为空")
	case string:
		v := strings.TrimSpace(t)
		if v == "" {
			return "", validation("spec", reasonRequired, "spec.metadata.title 不能为空")
		}
		return v, nil
	case map[string]any:
		m := make(map[string]string, len(t))
		for k, v := range t {
			s, ok := v.(string)
			if !ok || strings.TrimSpace(k) == "" || strings.TrimSpace(s) == "" {
				return "", validation("spec", reasonInvalid, "spec.metadata.title 的语言标记与每个语言值都必须是非空字符串")
			}
			m[k] = s
		}
		v, ok := pickSkillTitle(m)
		if !ok {
			return "", validation("spec", reasonRequired, "spec.metadata.title 不能为空")
		}
		return v, nil
	case map[string]string:
		v, ok := pickSkillTitle(t)
		if !ok {
			return "", validation("spec", reasonRequired, "spec.metadata.title 不能为空")
		}
		return v, nil
	default:
		return "", validation("spec", reasonInvalid, "spec.metadata.title 必须是字符串或多语言映射（如 {zh: 合同审核, en: Contract Review}）")
	}
}

func pickSkillTitle(m map[string]string) (string, bool) {
	if len(m) == 0 {
		return "", false
	}
	rank := func(k string) int {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "zh":
			return 0
		case "zh-cn", "zh-hans":
			return 1
		case "en":
			return 2
		}
		return 3
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ri, rj := rank(keys[i]), rank(keys[j])
		if ri != rj {
			return ri < rj
		}
		return keys[i] < keys[j]
	})
	v := strings.TrimSpace(m[keys[0]])
	if v == "" {
		return "", false
	}
	return v, true
}

// parseAndValidateSkill 解析并校验 Skill YAML（第 20.4.4 节、5.3.2 节）：
// kind=Skill、apiVersion=<apiGroup>/v1、metadata.name 与输入 name 一致、metadata.title、
// spec.when / spec.capabilities / spec.prompt 必填、resources 与 scope 校验；未知字段一律拒绝（yaml.Strict）。
func parseAndValidateSkill(apiGroup, wantName, raw string) (*parsedSkill, *contract.Error) {
	if strings.TrimSpace(raw) == "" {
		return nil, validation("spec", reasonRequired, "spec 不能为空")
	}
	var doc skillYAML
	if err := yaml.UnmarshalWithOptions([]byte(raw), &doc, yaml.Strict()); err != nil {
		return nil, validation("spec", reasonInvalid, "spec 不是合法的 Skill YAML: "+err.Error())
	}
	if doc.Kind != "Skill" {
		return nil, validation("spec", reasonInvalid, fmt.Sprintf("spec.kind 必须是 Skill（实际为 %q）", doc.Kind))
	}
	expectAPI := apiGroup + "/v1"
	if doc.APIVersion != expectAPI {
		return nil, validation("spec", reasonInvalid, fmt.Sprintf("spec.apiVersion 必须是 %s（本部署的 dsl.api_group 为 %s；不得硬编码组名）", expectAPI, apiGroup))
	}
	name := strings.TrimSpace(doc.Metadata.Name)
	if name == "" {
		return nil, validation("spec", reasonRequired, "spec.metadata.name 不能为空")
	}
	if name != wantName {
		return nil, validation("spec", reasonInvalid, fmt.Sprintf("spec.metadata.name 必须与 name 一致（metadata.name=%q，name=%q）", name, wantName))
	}
	if strings.TrimSpace(doc.Metadata.ID) != "" {
		return nil, validation("spec", reasonInvalid, "spec.metadata.id 由平台生成，不要在 spec 中提供")
	}
	title, cerr := skillDisplayTitle(doc.Metadata.Title)
	if cerr != nil {
		return nil, cerr
	}
	for k, v := range doc.Metadata.Titles {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return nil, validation("spec", reasonInvalid, "spec.metadata.titles 的语言标记与显示名都必须是非空字符串")
		}
	}
	when := strings.TrimSpace(doc.Spec.When)
	if when == "" {
		return nil, validation("spec", reasonRequired, "spec.when 不能为空（用于任务开始时的 Skill 索引）")
	}
	prompt := strings.TrimSpace(doc.Spec.Prompt)
	steps, inputs, outputs, cerr := validateSkillStructure(doc.Spec.Steps, doc.Spec.Inputs, doc.Spec.Outputs)
	if cerr != nil {
		return nil, cerr
	}
	if prompt == "" && len(steps) == 0 {
		return nil, validation("spec", reasonRequired, "spec.prompt 与 spec.steps 至少需要一项（不能都为空）")
	}
	if len(doc.Spec.Capabilities) > 100 {
		return nil, validation("spec", reasonInvalid, "spec.capabilities 最多 100 项")
	}
	caps := make([]string, 0, len(doc.Spec.Capabilities))
	seenCaps := make(map[string]bool, len(doc.Spec.Capabilities))
	for _, c := range doc.Spec.Capabilities {
		c = strings.TrimSpace(c)
		if c == "" {
			return nil, validation("spec", reasonInvalid, "spec.capabilities 不能包含空字符串")
		}
		if strings.ContainsAny(c, " \t\r\n") || utf8.RuneCountInString(c) > 200 {
			return nil, validation("spec", reasonInvalid, fmt.Sprintf("spec.capabilities 项 %q 非法（不能含空白，长度 ≤ 200）", c))
		}
		if seenCaps[c] {
			return nil, validation("spec", reasonInvalid, fmt.Sprintf("spec.capabilities 不能重复（%q）", c))
		}
		seenCaps[c] = true
		caps = append(caps, c)
	}
	resources := make([]string, 0, len(doc.Spec.Resources))
	seenRes := make(map[string]bool, len(doc.Spec.Resources))
	for _, r := range doc.Spec.Resources {
		r = strings.TrimSpace(r)
		if r == "" {
			return nil, validation("spec", reasonInvalid, "spec.resources 不能包含空文件名")
		}
		if r == "." || r == ".." || strings.ContainsAny(r, `/\`) || strings.ContainsRune(r, 0) || utf8.RuneCountInString(r) > 255 {
			return nil, validation("spec", reasonInvalid, fmt.Sprintf("spec.resources 文件名 %q 非法（不能含路径分隔符或 ..）", r))
		}
		if seenRes[r] {
			return nil, validation("spec", reasonInvalid, fmt.Sprintf("spec.resources 不能重复（%q）", r))
		}
		seenRes[r] = true
		resources = append(resources, r)
	}
	var depts, roles []string
	if sc := doc.Spec.Scope; sc != nil {
		for _, d := range sc.Departments {
			d = strings.TrimSpace(d)
			if d == "" {
				return nil, validation("spec.scope", reasonInvalid, "spec.scope.departments 不能包含空字符串")
			}
			depts = append(depts, d)
		}
		for _, r := range sc.Roles {
			r = strings.TrimSpace(r)
			if r == "" {
				return nil, validation("spec.scope", reasonInvalid, "spec.scope.roles 不能包含空字符串")
			}
			roles = append(roles, r)
		}
	}
	return &parsedSkill{
		Name: name, Title: title, When: when, Capabilities: caps, Prompt: prompt, Resources: resources,
		ScopeDepartments: depts, ScopeRoles: roles, Steps: steps, Inputs: inputs, Outputs: outputs,
	}, nil
}

// skillIndexFromRaw 从已保存的 YAML 原文中提取索引 / 列表所需的 title 与 when。
// 读取路径宽容处理（写入时已严格校验）：解析失败时 title 回退为 name。
func skillIndexFromRaw(raw, fallbackName string) (title, when string) {
	var doc skillYAML
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return fallbackName, ""
	}
	title, cerr := skillDisplayTitle(doc.Metadata.Title)
	if cerr != nil || title == "" {
		title = fallbackName
	}
	return title, strings.TrimSpace(doc.Spec.When)
}

// ---- 存储行与输出结构 ----

type skillRow struct {
	ID          uuid.UUID
	Name        string
	Version     int
	ScopeLevel  string
	OwnerDeptID *uuid.UUID
	SpecRaw     string
	Enabled     bool
	CreatedBy   uuid.UUID
	UpdatedAt   time.Time
	DeletedAt   *time.Time
}

const skillCols = `s.id, s.name, s.version, s.scope_level, s.owner_dept_id, s.spec #>> '{}', s.enabled, s.created_by, s.updated_at, s.deleted_at`

func scanSkillRow(row pgx.Row) (*skillRow, error) {
	var r skillRow
	if err := row.Scan(&r.ID, &r.Name, &r.Version, &r.ScopeLevel, &r.OwnerDeptID, &r.SpecRaw, &r.Enabled, &r.CreatedBy, &r.UpdatedAt, &r.DeletedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("Skill")
		}
		return nil, err
	}
	return &r, nil
}

type skillItemOut struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	Version     int        `json:"version"`
	Title       string     `json:"title"`
	ScopeLevel  string     `json:"scopeLevel"`
	OwnerDeptID *uuid.UUID `json:"ownerDeptId"`
	Enabled     bool       `json:"enabled"`
	CreatedBy   uuid.UUID  `json:"createdBy"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

type skillGrantOut struct {
	SubjectType           string    `json:"subjectType"`
	SubjectID             uuid.UUID `json:"subjectId"`
	IncludeSubDepartments bool      `json:"includeSubDepartments"`
}

type skillOut struct {
	skillItemOut
	Spec   string          `json:"spec"`
	Grants []skillGrantOut `json:"grants"`
}

func (r *skillRow) item() skillItemOut {
	title, _ := skillIndexFromRaw(r.SpecRaw, r.Name)
	return skillItemOut{
		ID: r.ID, Name: r.Name, Version: r.Version, Title: title, ScopeLevel: r.ScopeLevel,
		OwnerDeptID: r.OwnerDeptID, Enabled: r.Enabled, CreatedBy: r.CreatedBy, UpdatedAt: r.UpdatedAt,
	}
}

func (r *skillRow) out(grants []skillGrantOut) skillOut {
	if grants == nil {
		grants = []skillGrantOut{}
	}
	return skillOut{skillItemOut: r.item(), Spec: r.SpecRaw, Grants: grants}
}

func loadSkillRow(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock, includeDeleted bool) (*skillRow, error) {
	q := `SELECT ` + skillCols + ` FROM platform.skill s WHERE s.id = $1`
	if !includeDeleted {
		q += ` AND s.deleted_at IS NULL`
	}
	if lock {
		q += ` FOR UPDATE`
	}
	return scanSkillRow(tx.QueryRow(ctx, q, id))
}

// lockSkillFamily 锁定某个 name 下的版本行（按 id 排序，避免并发操作互相死锁）。
// includeDeleted 为 true 时连软删除的历史行一并锁定（create 分配版本号时使用）。
func lockSkillFamily(ctx context.Context, tx pgx.Tx, name string, includeDeleted bool) ([]*skillRow, error) {
	q := `SELECT ` + skillCols + ` FROM platform.skill s WHERE s.name = $1`
	if !includeDeleted {
		q += ` AND s.deleted_at IS NULL`
	}
	q += ` ORDER BY s.id FOR UPDATE`
	rows, err := tx.Query(ctx, q, name)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*skillRow, error) { return scanSkillRow(r) })
}

// lockSkillFamilyByID 按 Skill id 找到其 name，并锁定该 name 下全部未删除版本（按 id 排序）。
func lockSkillFamilyByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]*skillRow, error) {
	rows, err := tx.Query(ctx, `SELECT `+skillCols+` FROM platform.skill s
WHERE s.deleted_at IS NULL AND s.name = (SELECT name FROM platform.skill WHERE id = $1 AND deleted_at IS NULL)
ORDER BY s.id FOR UPDATE`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*skillRow, error) { return scanSkillRow(r) })
}

func loadSkillGrants(ctx context.Context, tx pgx.Tx, skillID uuid.UUID) ([]skillGrantOut, error) {
	rows, err := tx.Query(ctx, `SELECT subject_type, subject_id, include_sub_departments
FROM platform.skill_grant WHERE skill_id = $1 AND revoked_at IS NULL ORDER BY subject_type, subject_id`, skillID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (skillGrantOut, error) {
		var g skillGrantOut
		err := r.Scan(&g.SubjectType, &g.SubjectID, &g.IncludeSubDepartments)
		return g, err
	})
}

func loadSkillOut(ctx context.Context, tx pgx.Tx, id uuid.UUID, includeDeleted bool) (skillOut, error) {
	r, err := loadSkillRow(ctx, tx, id, false, includeDeleted)
	if err != nil {
		return skillOut{}, err
	}
	grants, err := loadSkillGrants(ctx, tx, id)
	if err != nil {
		return skillOut{}, err
	}
	return r.out(grants), nil
}
