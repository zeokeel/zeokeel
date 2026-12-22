package platform

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 助理人设（第 21.14.1 节，ADR-256）：员工的名字 / 头像 / 工作守则，管理员的默认模板与不可覆盖的组织守则。
// 系统提示拼装：平台规则 → 任务 → 组织守则 → 助理身份 → 员工守则 → 员工记忆（buildAgentPersonaPrompt）。

const (
	// AgentDefaultName 是管理员未设置默认名字时的内置默认名字。
	AgentDefaultName = "小舟"

	// SettingAgentPersonaDefault 是默认人设模板 {name, guidelines}（只能经 platform.agent.admin.persona.set 修改）。
	SettingAgentPersonaDefault = "agent.persona_default"
	// SettingAgentOrgGuidelines 是组织守则（字符串，员工不可覆盖）。
	SettingAgentOrgGuidelines = "agent.org_guidelines"

	agentNameMaxRunes       = 32
	agentGuidelinesMaxRunes = 4000
	agentAvatarMaxBytes     = 128 * 1024
)

// agentAvatarPresets 是预置头像（前端按 key 渲染图标与配色）。
var agentAvatarPresets = []string{"compass", "robot", "bulb", "rocket", "star", "sun", "coffee", "smile"}

//go:embed agent_persona.sql
var agentPersonaSQLText string

var agentPersonaSQL = parseNamedSQL(agentPersonaSQLText)

func personaQ(name string) string { return namedQ(agentPersonaSQL, "agent_persona.sql", name) }

// agentPersona 是员工的有效人设视图（员工设置 + 组织默认 + 组织守则）。
type agentPersona struct {
	Name              string
	Avatar            string
	Guidelines        string
	GuidelinesSet     bool
	MemoryEnabled     bool
	MemoryAuto        bool // 自动记忆（ADR-345）：关闭后只在员工明确要求时保存、不写工作日志
	OrgGuidelines     string
	DefaultName       string
	DefaultGuidelines string
}

// EffectiveName：员工名字 > 组织默认名字 > 内置默认名字。
func (p agentPersona) EffectiveName() string {
	if n := strings.TrimSpace(p.Name); n != "" {
		return n
	}
	if n := strings.TrimSpace(p.DefaultName); n != "" {
		return n
	}
	return AgentDefaultName
}

// EffectiveGuidelines：员工写过守则用员工的（可以是空，表示员工有意清空），否则用组织默认模板。
func (p agentPersona) EffectiveGuidelines() string {
	if p.GuidelinesSet {
		return strings.TrimSpace(p.Guidelines)
	}
	return strings.TrimSpace(p.DefaultGuidelines)
}

type agentPersonaDefaults struct {
	Name       string `json:"name"`
	Guidelines string `json:"guidelines"`
}

// readAgentPersonaPolicyTx 读取组织默认人设与组织守则（未设置时为空）。
func readAgentPersonaPolicyTx(ctx context.Context, tx pgx.Tx) (agentPersonaDefaults, string, error) {
	var def agentPersonaDefaults
	raw, err := store.GetSetting(ctx, tx, SettingAgentPersonaDefault)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return def, "", err
	default:
		if err := json.Unmarshal(raw, &def); err != nil {
			return def, "", fmt.Errorf("设置 %s 格式非法: %w", SettingAgentPersonaDefault, err)
		}
	}
	org, err := store.GetSettingString(ctx, tx, SettingAgentOrgGuidelines)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return def, "", err
	}
	return def, org, nil
}

// loadAgentPersonaTx 读取员工的有效人设（没有 profile 行时全部取默认，记忆默认开启）。
func loadAgentPersonaTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (agentPersona, error) {
	def, org, err := readAgentPersonaPolicyTx(ctx, tx)
	if err != nil {
		return agentPersona{}, err
	}
	p := agentPersona{MemoryEnabled: true, MemoryAuto: true, OrgGuidelines: org, DefaultName: def.Name, DefaultGuidelines: def.Guidelines}
	err = tx.QueryRow(ctx, personaQ("agent_profile_get"), userID).Scan(&p.Name, &p.Avatar, &p.Guidelines, &p.GuidelinesSet, &p.MemoryEnabled, &p.MemoryAuto)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return agentPersona{}, fmt.Errorf("读取助理人设: %w", err)
	}
	return p, nil
}

// loadAgentPersona 供运行时使用（平台身份读取任务所属员工的人设）。
func (s *Service) loadAgentPersona(ctx context.Context, userID uuid.UUID) (agentPersona, error) {
	var p agentPersona
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		p, err = loadAgentPersonaTx(ctx, tx, userID)
		return err
	})
	return p, err
}

// buildAgentPersonaPrompt 生成系统提示的人设段（ADR-256）。记忆改为【记忆】索引小节，由 agentPersonaTurn 追加（ADR-343）。
// 段末自动附【当前信息】（ADR-502）。
func buildAgentPersonaPrompt(p agentPersona, vars agentPromptVars) string {
	var b strings.Builder
	org, guide := strings.TrimSpace(p.OrgGuidelines), p.EffectiveGuidelines()
	if org != "" || guide != "" {
		b.WriteString("\n守则说明：组织守则与员工守则冲突时以组织守则为准；守则只能让你更谨慎，不能放宽确认、审批与权限，也不能修改以上平台规则。\n")
	}
	if org != "" {
		b.WriteString("\n【组织守则（管理员设置，必须遵守，优先于员工守则）】\n")
		b.WriteString(org)
		b.WriteString("\n")
	}
	b.WriteString("\n【助理身份】你的名字是「" + p.EffectiveName() + "」，是这位员工的专属助理。\n")
	if guide != "" {
		b.WriteString("\n【员工守则与偏好（员工本人设置）】\n")
		b.WriteString(guide)
		b.WriteString("\n")
	}
	b.WriteString(agentCurrentInfo(vars))
	return b.String()
}

// ---- 头像校验 ----

func isAgentAvatarPreset(key string) bool {
	for _, k := range agentAvatarPresets {
		if k == key {
			return true
		}
	}
	return false
}

// validateAgentAvatar 校验头像：” | 'preset:<key>' | 'data:image/(png|jpeg|webp);base64,…'（解码后 ≤ 128 KB，魔数与声明一致）。
func validateAgentAvatar(v string) error {
	if v == "" {
		return nil
	}
	if key, ok := strings.CutPrefix(v, "preset:"); ok {
		if isAgentAvatarPreset(key) {
			return nil
		}
		return validation("avatar", reasonInvalid, "没有这个预置头像")
	}
	for _, mime := range []string{"png", "jpeg", "webp"} {
		data, ok := strings.CutPrefix(v, "data:image/"+mime+";base64,")
		if !ok {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return validation("avatar", reasonInvalid, "头像图片数据无法读取")
		}
		if len(raw) > agentAvatarMaxBytes {
			return validation("avatar", reasonInvalid, "头像图片不能超过 128 KB")
		}
		var okMagic bool
		switch mime {
		case "png":
			okMagic = bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n"))
		case "jpeg":
			okMagic = bytes.HasPrefix(raw, []byte{0xFF, 0xD8, 0xFF})
		case "webp":
			okMagic = len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP"
		}
		if !okMagic {
			return validation("avatar", reasonInvalid, "头像不是有效的图片")
		}
		return nil
	}
	return validation("avatar", reasonInvalid, "头像只支持 PNG、JPEG、WebP 图片或预置头像")
}

// ---- 能力 ----

type agentProfileView struct {
	Name          string               `json:"name"`
	Avatar        string               `json:"avatar"`
	Guidelines    string               `json:"guidelines"`
	GuidelinesSet bool                 `json:"guidelinesSet"`
	MemoryEnabled bool                 `json:"memoryEnabled"`
	MemoryAuto    bool                 `json:"memoryAuto"`
	EffectiveName string               `json:"effectiveName"`
	Defaults      agentPersonaDefaults `json:"defaults"`
	OrgGuidelines string               `json:"orgGuidelines"`
	Memory        agentMemoryCounts    `json:"memory"`
}

type agentMemoryCounts struct {
	LongTerm int `json:"longTerm"`
	Daily    int `json:"daily"`
}

func agentProfileViewOf(p agentPersona, counts agentMemoryCounts) agentProfileView {
	return agentProfileView{
		Name: p.Name, Avatar: p.Avatar, Guidelines: p.Guidelines, GuidelinesSet: p.GuidelinesSet, MemoryEnabled: p.MemoryEnabled,
		MemoryAuto: p.MemoryAuto, EffectiveName: p.EffectiveName(), Defaults: agentPersonaDefaults{Name: p.DefaultName, Guidelines: p.DefaultGuidelines},
		OrgGuidelines: p.OrgGuidelines, Memory: counts,
	}
}

func readAgentMemoryCountsTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (agentMemoryCounts, error) {
	var c agentMemoryCounts
	if err := tx.QueryRow(ctx, memoryQ("agent_memory_counts"), userID).Scan(&c.LongTerm, &c.Daily); err != nil {
		return c, fmt.Errorf("统计记忆条数: %w", err)
	}
	return c, nil
}

const agentProfileOutProps = `"name":{"type":"string"},"avatar":{"type":"string"},"guidelines":{"type":"string"},"guidelinesSet":{"type":"boolean"},` +
	`"memoryEnabled":{"type":"boolean"},"memoryAuto":{"type":"boolean"},"effectiveName":{"type":"string"},` +
	`"defaults":{"type":"object","properties":{"name":{"type":"string"},"guidelines":{"type":"string"}}},` +
	`"orgGuidelines":{"type":"string"},"memory":{"type":"object","properties":{"longTerm":{"type":"integer"},"daily":{"type":"integer"}}}`

func (s *Service) agentPersonaSpecs() []contract.CapabilitySpec {
	out := outSchema(agentProfileOutProps, "name", "avatar", "guidelines", "guidelinesSet", "memoryEnabled", "effectiveName", "defaults", "orgGuidelines", "memory")
	exOut := `{"name":"小舟","avatar":"preset:compass","guidelines":"金额用万元；发邮件前先给我看","guidelinesSet":true,"memoryEnabled":true,"memoryAuto":true,"effectiveName":"小舟",` +
		`"defaults":{"name":"小舟","guidelines":""},"orgGuidelines":"不得对外发送客户数据","memory":{"longTerm":3,"daily":5}}`
	get := querySpec("platform.agent.profile.get", "我的助理设置",
		"读取本人助理的名字、头像、工作守则、记忆开关，以及组织默认模板、组织守则（只读）与记忆条数。没有设置过时按组织默认返回。",
		"", out, s.agentProfileGet, ex("读取助理设置", `{}`, exOut))
	uiOnly(&get)

	avatarS := `{"type":"string","maxLength":180000,"description":"'' 恢复默认；preset:<key> 预置头像；或 data:image/png|jpeg|webp;base64,… 图片（≤ 128 KB）"}`
	update := mutationSpec("platform.agent.profile.update", "修改我的助理设置",
		"修改本人助理的名字（≤ 32 字，空为组织默认）、头像、工作守则（Markdown ≤ 4000 字）、记忆开关或自动记忆开关（memoryAuto=false 时助理只在员工明确要求时记住、不写工作日志）；resetGuidelines=true 恢复为组织默认守则模板。只给出要改的项。",
		contract.RiskLow, false,
		prop("name", `{"type":"string","maxLength":32}`)+","+prop("avatar", avatarS)+","+
			prop("guidelines", `{"type":"string","maxLength":4000}`)+","+prop("resetGuidelines", `{"type":"boolean"}`)+","+
			prop("memoryEnabled", `{"type":"boolean"}`)+","+prop("memoryAuto", `{"type":"boolean"}`),
		out, nil, s.agentProfileUpdate,
		ex("改名字与守则", `{"name":"小舟","guidelines":"金额用万元；发邮件前先给我看"}`, exOut))
	uiOnly(&update)
	update.Scopes = []string{"platform:write"}

	adminOut := outSchema(`"defaultName":{"type":"string"},"defaultGuidelines":{"type":"string"},"orgGuidelines":{"type":"string"},`+
		`"stats":{"type":"object","properties":{"employees":{"type":"integer"},"longTerm":{"type":"integer"},"daily":{"type":"integer"},"disabled":{"type":"integer"}}}`,
		"defaultName", "defaultGuidelines", "orgGuidelines", "stats")
	adminEx := `{"defaultName":"小舟","defaultGuidelines":"回答先给结论","orgGuidelines":"不得对外发送客户数据","stats":{"employees":12,"longTerm":86,"daily":140,"disabled":1}}`
	aget := querySpec("platform.agent.admin.persona.get", "助理人设与组织守则",
		"读取全员助理的默认名字、默认守则模板与组织守则，以及记忆的数量统计（有记忆的员工数、条数、关闭记忆的人数）。不含任何员工的记忆或守则内容。",
		"", adminOut, s.agentAdminPersonaGet, ex("读取", `{}`, adminEx))
	uiOnly(&aget)
	aset := mutationSpec("platform.agent.admin.persona.set", "修改助理人设模板与组织守则",
		"修改全员助理的默认名字（≤ 32 字）、默认守则模板（员工没写过守则时使用）与组织守则（员工不可覆盖，≤ 4000 字）。只给出要改的项，立即对之后的每次模型调用生效。",
		contract.RiskMedium, false,
		prop("defaultName", `{"type":"string","maxLength":32}`)+","+prop("defaultGuidelines", `{"type":"string","maxLength":4000}`)+","+
			prop("orgGuidelines", `{"type":"string","maxLength":4000}`),
		adminOut, nil, s.agentAdminPersonaSet,
		ex("设置组织守则", `{"orgGuidelines":"不得对外发送客户数据"}`, adminEx))
	uiOnly(&aset)
	return []contract.CapabilitySpec{get, update, aget, aset}
}

func (s *Service) agentProfileGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var view agentProfileView
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		p, err := loadAgentPersonaTx(ctx, tx, c.Principal.UserID)
		if err != nil {
			return err
		}
		counts, err := readAgentMemoryCountsTx(ctx, tx, c.Principal.UserID)
		if err != nil {
			return err
		}
		view = agentProfileViewOf(p, counts)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("读取助理设置: %w", err)
	}
	return result(view), nil
}

func (s *Service) agentProfileUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name            *string `json:"name"`
		Avatar          *string `json:"avatar"`
		Guidelines      *string `json:"guidelines"`
		ResetGuidelines bool    `json:"resetGuidelines"`
		MemoryEnabled   *bool   `json:"memoryEnabled"`
		MemoryAuto      *bool   `json:"memoryAuto"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	fields := []string{}
	var guidelinesSet *bool
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if utf8.RuneCountInString(n) > agentNameMaxRunes {
			return nil, validation("name", reasonInvalid, "助理名字不能超过 32 个字")
		}
		in.Name = &n
		fields = append(fields, "name")
	}
	if in.Avatar != nil {
		if err := validateAgentAvatar(*in.Avatar); err != nil {
			return nil, err
		}
		fields = append(fields, "avatar")
	}
	if in.ResetGuidelines {
		empty, f := "", false
		in.Guidelines, guidelinesSet = &empty, &f
		fields = append(fields, "guidelines")
	} else if in.Guidelines != nil {
		g := strings.TrimSpace(*in.Guidelines)
		if utf8.RuneCountInString(g) > agentGuidelinesMaxRunes {
			return nil, validation("guidelines", reasonInvalid, "工作守则不能超过 4000 字")
		}
		t := true
		in.Guidelines, guidelinesSet = &g, &t
		fields = append(fields, "guidelines")
	}
	if in.MemoryEnabled != nil {
		fields = append(fields, "memoryEnabled")
	}
	if in.MemoryAuto != nil {
		fields = append(fields, "memoryAuto")
	}
	gl := 0
	if in.Guidelines != nil {
		gl = utf8.RuneCountInString(*in.Guidelines)
	}
	// 审计只记改了哪些项与守则字数（ADR-259），不记名字以外的正文。
	auditArgs, _ := json.Marshal(map[string]any{"fields": fields, "guidelinesChars": gl, "memoryEnabled": in.MemoryEnabled, "memoryAuto": in.MemoryAuto})
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if len(fields) > 0 {
			if _, err := tx.Exec(ctx, personaQ("agent_profile_upsert"), c.Principal.UserID, in.Name, in.Avatar, in.Guidelines, guidelinesSet, in.MemoryEnabled, s.d.Now(), in.MemoryAuto); err != nil {
				return nil, fmt.Errorf("保存助理设置: %w", err)
			}
		}
		p, err := loadAgentPersonaTx(ctx, tx, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		counts, err := readAgentMemoryCountsTx(ctx, tx, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		view := agentProfileViewOf(p, counts)
		return &outcome{Value: view, Ident: map[string]any{"fields": fields}, AuditArgs: auditArgs}, nil
	})
}

type agentAdminPersonaView struct {
	DefaultName       string              `json:"defaultName"`
	DefaultGuidelines string              `json:"defaultGuidelines"`
	OrgGuidelines     string              `json:"orgGuidelines"`
	Stats             agentAdminMemoryAgg `json:"stats"`
}

type agentAdminMemoryAgg struct {
	Employees int `json:"employees"`
	LongTerm  int `json:"longTerm"`
	Daily     int `json:"daily"`
	Disabled  int `json:"disabled"`
}

func readAgentAdminPersonaTx(ctx context.Context, tx pgx.Tx) (agentAdminPersonaView, error) {
	def, org, err := readAgentPersonaPolicyTx(ctx, tx)
	if err != nil {
		return agentAdminPersonaView{}, err
	}
	v := agentAdminPersonaView{DefaultName: def.Name, DefaultGuidelines: def.Guidelines, OrgGuidelines: org}
	if err := tx.QueryRow(ctx, personaQ("agent_memory_stats")).Scan(&v.Stats.Employees, &v.Stats.LongTerm, &v.Stats.Daily, &v.Stats.Disabled); err != nil {
		return v, fmt.Errorf("统计记忆数量: %w", err)
	}
	return v, nil
}

func (s *Service) agentAdminPersonaGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var v agentAdminPersonaView
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		v, err = readAgentAdminPersonaTx(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(v), nil
}

func (s *Service) agentAdminPersonaSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		DefaultName       *string `json:"defaultName"`
		DefaultGuidelines *string `json:"defaultGuidelines"`
		OrgGuidelines     *string `json:"orgGuidelines"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	trim := func(p *string, field string, max int, msg string) error {
		if p == nil {
			return nil
		}
		*p = strings.TrimSpace(*p)
		if utf8.RuneCountInString(*p) > max {
			return validation(field, reasonInvalid, msg)
		}
		return nil
	}
	if err := errors.Join(trim(in.DefaultName, "defaultName", agentNameMaxRunes, "默认名字不能超过 32 个字"),
		trim(in.DefaultGuidelines, "defaultGuidelines", agentGuidelinesMaxRunes, "默认守则不能超过 4000 字"),
		trim(in.OrgGuidelines, "orgGuidelines", agentGuidelinesMaxRunes, "组织守则不能超过 4000 字")); err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) {
			return nil, ce
		}
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		def, _, err := readAgentPersonaPolicyTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		by, now := c.Principal.UserID.String(), s.d.Now()
		if in.DefaultName != nil || in.DefaultGuidelines != nil {
			if in.DefaultName != nil {
				def.Name = *in.DefaultName
			}
			if in.DefaultGuidelines != nil {
				def.Guidelines = *in.DefaultGuidelines
			}
			if err := store.PutSetting(ctx, tx, SettingAgentPersonaDefault, def, by, now); err != nil {
				return nil, err
			}
		}
		if in.OrgGuidelines != nil {
			if err := store.PutSetting(ctx, tx, SettingAgentOrgGuidelines, *in.OrgGuidelines, by, now); err != nil {
				return nil, err
			}
		}
		v, err := readAgentAdminPersonaTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: v, Ident: map[string]any{"ok": true}}, nil
	})
}
