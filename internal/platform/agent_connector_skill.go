package platform

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 随连接器提供的技能进入平台技能体系（第 23.5.3.2 节，ADR-419、420）：
//
//   - 注入条件：连接器已导入、开放给本人（含所需企业应用已配置）、员工没有关掉（全局与本次对话），且连接状态可用
//     （available；上次出错 error 仍算已授权）。满足时系统提示【连接器技能】每个技能一行，用到时 load_skill("<连接器>/<名称>")。
//   - 未开放、关掉、未授权、授权过期都不注入；连接器卡片给出"授权后可用"的提示（skillsHint）。
//   - 连接器技能是平台随包提供的说明（与 guide.md 同等可信）：加载后不降级任务来源（不追加 skill_prompt），
//     不占任务的技能名额（MaxSkillsPerTask），全文直接作为 load_skill 的结果返回。
//   - connector_guide 并入 load_skill：不再下发；旧任务里的调用仍可执行，返回总览技能（<连接器>/overview）。

// connectorSkillActive 报告该状态下连接器技能是否生效。
func connectorSkillActive(status string) bool {
	return status == ConnectorStatusAvailable || status == ConnectorStatusError
}

// connectorSkillsHint 是卡片上"技能为什么还没生效"的提示（生效或看不到时为空）。
func connectorSkillsHint(title, status string, enabled bool) string {
	if !enabled {
		return "打开" + title + "后，助理会按这些技能帮你处理" + title + "里的事"
	}
	switch status {
	case ConnectorStatusNotConnected:
		return "授权" + title + "后，助理会按这些技能帮你处理" + title + "里的事"
	case ConnectorStatusExpired:
		return "重新授权" + title + "后，这些技能会重新生效"
	}
	return ""
}

// connectorSkillItems 是卡片 / 目录里的技能列表（不含正文）。
func connectorSkillItems(p ConnectorPackage) []map[string]any {
	out := []map[string]any{}
	for _, sk := range p.SkillIndex() {
		out = append(out, map[string]any{
			"key": ConnectorSkillKey(p.Manifest.Name, sk.Name), "name": sk.Name, "title": sk.Title, "description": sk.Description,
			"overview": sk.Name == connectorSkillOverview,
		})
	}
	return out
}

// decorateConnectorCardSkills 给员工卡片加上技能信息：未开通时员工看不到技能。
func decorateConnectorCardSkills(card map[string]any, p ConnectorPackage) {
	status, _ := card["status"].(string)
	enabled, _ := card["enabled"].(bool)
	if status == ConnectorStatusNotEnabled {
		card["skills"] = []map[string]any{}
		card["skillsActive"] = false
		card["skillsHint"] = ""
		return
	}
	card["skills"] = connectorSkillItems(p)
	active := enabled && connectorSkillActive(status)
	card["skillsActive"] = active
	hint := ""
	if !active {
		hint = connectorSkillsHint(p.Manifest.Title, status, enabled)
	}
	card["skillsHint"] = hint
}

// agentConnectorSkillSection 生成【连接器技能】索引小节（只含技能生效的连接器）。
func agentConnectorSkillSection(entries []agentConnectorEntry) string {
	var items []agentIndexItem
	for _, en := range entries {
		if !connectorSkillActive(en.Status) {
			continue
		}
		for _, sk := range en.Skills {
			// 说明里常以"飞书消息：…"开头，与名称重复，去掉省出字数
			desc := sk.Description
			if head, rest, ok := strings.Cut(desc, "："); ok && utf8.RuneCountInString(head) <= 12 && rest != "" {
				desc = rest
			}
			items = append(items, agentIndexItem{Key: ConnectorSkillKey(en.Name, sk.Name), Name: sk.Title, Desc: desc})
		}
	}
	return agentIndexSection("连接器技能", "第一次用某个连接器先 load_skill(<连接器>/overview) 读总览，具体业务再按需 load_skill(<连接器>/<名称>)", items, 0)
}

// connectorSkillAccess 判定员工能否在这次对话里使用某连接器的技能；不能时返回业务化原因。
func (s *Service) connectorSkillAccess(ctx context.Context, userID uuid.UUID, conv *uuid.UUID, name string) (ConnectorPackage, string, error) {
	var pkg ConnectorPackage
	reason := ""
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		cc, err := s.loadConnectorUserCtx(ctx, tx, userID, conv)
		if err != nil {
			return err
		}
		p, ok := cc.pkgs[name]
		if !ok {
			reason = "没有这个技能，请看【连接器技能】小节里的名称"
			return nil
		}
		pkg = p
		card := cc.card(name, s.d.Now())
		title := p.Manifest.Title
		status, _ := card["status"].(string)
		enabled, _ := card["enabled"].(bool)
		sess, hasSess := card["sessionEnabled"].(bool)
		switch {
		case status == ConnectorStatusNotEnabled:
			reason = "公司还没有开通" + title + "，这个技能用不了"
		case !enabled:
			reason = "员工关掉了" + title + "，这个技能用不了"
		case hasSess && !sess:
			reason = "员工在这次对话里关掉了" + title + "，这个技能用不了"
		case !connectorSkillActive(status):
			reason = "员工还没有授权" + title + "（或授权已过期），授权后才能用这个技能；需要时直接用 connector_run，平台会请员工授权"
		}
		return nil
	})
	return pkg, reason, err
}

// connectorSkillToolTitle 是 load_skill 加载连接器技能时的步骤标题（"使用技能：飞书消息"）；不是连接器技能时 ok = false。
func (s *Service) connectorSkillToolTitle(call agentToolCall) (string, bool) {
	var in struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(call.Input, &in) != nil {
		return "", false
	}
	conn, name, ref, ok := ParseConnectorSkillRef(strings.TrimSpace(in.Name))
	if !ok {
		return "", false
	}
	p, found := s.connectorPackage(conn)
	if !found {
		return "使用技能", true
	}
	for _, sk := range p.SkillIndex() {
		if sk.Name == name {
			if ref != "" {
				return "查看技能资料：" + sk.Title, true
			}
			return "使用技能：" + sk.Title, true
		}
	}
	return "使用技能", true
}

// loadConnectorSkill 执行 load_skill("<连接器>/<名称>")：校验注入条件后把技能全文作为结果返回。
func (s *Service) loadConnectorSkill(ctx context.Context, task *Task, key string) (json.RawMessage, bool) {
	conn, name, ref, _ := ParseConnectorSkillRef(key)
	var conv *uuid.UUID
	if task.ConversationID != uuid.Nil {
		c := task.ConversationID
		conv = &c
	}
	fail := func(code, msg string) (json.RawMessage, bool) {
		raw, _ := json.Marshal(map[string]any{"error": map[string]any{"code": code, "message": msg}})
		return raw, true
	}
	pkg, reason, err := s.connectorSkillAccess(ctx, task.UserID, conv, conn)
	if err != nil {
		return fail("internal", "暂时读不到这个技能，请稍后再试")
	}
	if reason != "" {
		return fail("skill_unavailable", reason)
	}
	body, sk, rerr := pkg.ReadSkillRef(name, ref)
	if rerr != nil {
		if ref != "" {
			return fail("not_found", "这个技能里没有 "+ref+"，请按技能正文里写的相对路径读取")
		}
		return fail("not_found", "没有这个技能，请看【连接器技能】小节里的名称")
	}
	raw, _ := json.Marshal(map[string]any{
		"name": key, "title": sk.Title, "connector": conn, "connectorTitle": pkg.Manifest.Title,
		"source": "connector", "content": body, "license": sk.License,
	})
	return raw, false
}

// ---- 能力：查看连接器技能全文（员工看开放给自己的；管理员看全部）----

func (s *Service) connectorSkillSpecs() []contract.CapabilitySpec {
	get := querySpec("platform.connector.skill.get", "查看连接器技能",
		"读取随连接器提供的一个技能的全文（只读）：员工只能看开放给自己的连接器的技能，管理员可以看全部。",
		prop("key", `{"type":"string","minLength":3,"maxLength":80}`),
		outSchema(`"key":{"type":"string"},"title":{"type":"string"},"description":{"type":"string"},"connector":{"type":"string"},"connectorTitle":{"type":"string"},`+
			`"content":{"type":"string"},"source":{"type":"string"},"license":{"type":"string"}`, "key", "title", "connector", "connectorTitle", "content"),
		s.connectorSkillGet, ex("查看演示连接器的使用总览", `{"key":"demo/overview"}`, ""))
	get.Input = json.RawMessage(objSchema(prop("key", `{"type":"string","minLength":3,"maxLength":80}`), "key"))
	uiOnly(&get)
	return []contract.CapabilitySpec{get}
}

func (s *Service) connectorSkillGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := requireUser(c); err != nil {
		return nil, err
	}
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	conn, name, ok := ParseConnectorSkillKey(strings.TrimSpace(in.Key))
	if !ok {
		return nil, notFound("技能")
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	var pkg ConnectorPackage
	if admin {
		p, found := s.connectorPackage(conn)
		if !found {
			return nil, notFound("技能")
		}
		pkg = p
	} else {
		var visible bool
		err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
			cc, err := s.loadConnectorUserCtx(ctx, tx, c.Principal.UserID, nil)
			if err != nil {
				return err
			}
			if p, found := cc.pkgs[conn]; found && cc.isOpen(conn) {
				pkg, visible = p, true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if !visible {
			return nil, notFound("技能")
		}
	}
	body, sk, err := pkg.ReadSkill(name)
	if err != nil {
		return nil, notFound("技能")
	}
	return result(map[string]any{
		"key": ConnectorSkillKey(conn, name), "title": sk.Title, "description": sk.Description,
		"connector": conn, "connectorTitle": pkg.Manifest.Title, "content": body, "source": sk.Source, "license": sk.License,
	}), nil
}
