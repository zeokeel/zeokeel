package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 员工助理查阅知识库（第 22.5 节，ADR-358）：渐进式引入——系统提示只放已授权知识库的名称、简介与顶层目录，
// 模型按需调用 kb_list / kb_search / kb_read_page 读取；回答引用页面时给出站内链接（对话中可点击打开）。
// 知识库是管理员维护的企业内部资料：只读，不视为外部内容（不触发「读过外部内容后写操作需确认」）。

const (
	AgentToolKBList     = "kb_list"
	AgentToolKBSearch   = "kb_search"
	AgentToolKBReadPage = "kb_read_page"

	kbAgentInjectMax = 20 // 系统提示最多列出的知识库
	kbAgentTopMax    = 8  // 每个库最多列出的顶层目录
	kbAgentPageMax   = 30_000
)

func isAgentKBTool(name string) bool {
	switch name {
	case AgentToolKBList, AgentToolKBSearch, AgentToolKBReadPage:
		return true
	}
	return false
}

const (
	kbAgentListSchema   = `{"type":"object","properties":{"kb":{"type":"string","maxLength":100,"description":"知识库名称；省略时列出全部可查阅的知识库"},"prefix":{"type":"string","maxLength":200,"description":"只列出该目录下的页面"}},"additionalProperties":false}`
	kbAgentSearchSchema = `{"type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":200,"description":"关键词"},"kb":{"type":"string","maxLength":100,"description":"只在该知识库中搜索（名称）"},"limit":{"type":"integer","minimum":1,"maximum":20}},"required":["query"],"additionalProperties":false}`
	kbAgentReadSchema   = `{"type":"object","properties":{"kb":{"type":"string","minLength":1,"maxLength":100,"description":"知识库名称"},"path":{"type":"string","minLength":1,"maxLength":200,"description":"页面路径（来自 kb_list / kb_search）"}},"required":["kb","path"],"additionalProperties":false}`
)

func kbAgentToolDefs() []AgentToolDef {
	return []AgentToolDef{
		{Name: AgentToolKBSearch, Title: "查阅知识库", Description: "在员工可查阅的企业知识库中按关键词搜索，返回页面标题、所在知识库、摘要片段与链接。", InputSchema: json.RawMessage(kbAgentSearchSchema)},
		{Name: AgentToolKBReadPage, Title: "阅读知识库页面", Description: "读取知识库中一页的完整内容（Markdown）、引用的资料与页面链接。", InputSchema: json.RawMessage(kbAgentReadSchema)},
		{Name: AgentToolKBList, Title: "知识库目录", Description: "列出可查阅的知识库，或某个知识库的页面目录（路径、标题、一句话摘要）。", InputSchema: json.RawMessage(kbAgentListSchema)},
	}
}

// kbAgentEntry 是系统提示中的一个知识库。
type kbAgentEntry struct {
	ID          uuid.UUID
	Name        string
	Description string
	Pages       int
	Top         []string
}

// buildKBAgentPrompt 生成系统提示的知识库段（与 Skill 索引、记忆索引同一风格：一个小节，每项一行「名称：一句描述」）。
func buildKBAgentPrompt(kbs []kbAgentEntry) string {
	if len(kbs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n【可查阅的知识库】（企业内部资料，只读；需要时用 kb_search 搜索、kb_read_page 阅读、kb_list 查看目录；" +
		"回答用到知识库内容时以知识库为准，并附上页面链接，格式 [页面标题](链接)，链接取工具结果中的 link）\n")
	for _, k := range kbs {
		b.WriteString("- " + k.Name + "：" + strings.TrimSpace(k.Description))
		if k.Pages == 0 {
			b.WriteString("（暂无内容）\n")
			continue
		}
		fmt.Fprintf(&b, "（%d 页", k.Pages)
		if len(k.Top) > 0 {
			top := k.Top
			more := ""
			if len(top) > kbAgentTopMax {
				top, more = top[:kbAgentTopMax], " 等"
			}
			b.WriteString("；目录：" + strings.Join(top, "、") + more)
		}
		b.WriteString("）\n")
	}
	return b.String()
}

// agentKBToolTitle 是时间线上的业务化标题。
func agentKBToolTitle(call agentToolCall) string {
	var in struct {
		Query string `json:"query"`
		KB    string `json:"kb"`
		Path  string `json:"path"`
	}
	_ = json.Unmarshal(call.Input, &in)
	switch call.Name {
	case AgentToolKBSearch:
		if q := strings.TrimSpace(in.Query); q != "" {
			return "查阅知识库：" + truncateAgentRunes(q, 40)
		}
		return "查阅知识库"
	case AgentToolKBReadPage:
		if p := strings.TrimSpace(in.Path); p != "" {
			return "阅读知识库页面：" + truncateAgentRunes(p, 60)
		}
		return "阅读知识库页面"
	case AgentToolKBList:
		return "查看知识库目录"
	}
	return call.Name
}

// agentKBTurn 返回本回合的知识库系统提示段与工具定义；员工没有可查阅的知识库时都为空。读取失败降级（只记日志）。
func (s *Service) agentKBTurn(ctx context.Context, task *Task) (string, []AgentToolDef) {
	if task == nil || task.UserID == uuid.Nil || s.d.DB == nil {
		return "", nil
	}
	var entries []kbAgentEntry
	admin := s.agentKBPlatformAdmin(ctx, task.UserID)
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		items, err := kbAccessibleTx(ctx, tx, task.UserID, admin)
		if err != nil {
			return err
		}
		for i, k := range items {
			if i >= kbAgentInjectMax {
				break
			}
			e := kbAgentEntry{ID: k.ID, Name: k.Name, Description: k.Description, Pages: k.Pages}
			if k.Pages > 0 {
				pages, err := loadKBPagesBriefTx(ctx, tx, k.ID)
				if err != nil {
					return err
				}
				e.Top = kbTopSegments(pages)
			}
			entries = append(entries, e)
		}
		return nil
	})
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "读取知识库失败（本回合不提供知识库）", "taskId", task.ID.String(), "err", err)
		}
		return "", nil
	}
	if len(entries) == 0 {
		return "", nil
	}
	return buildKBAgentPrompt(entries), kbAgentToolDefs()
}

// kbAgentOutcome 是一次知识库工具调用的结果。
type kbAgentOutcome struct {
	Raw     json.RawMessage
	IsError bool
	Extra   map[string]any
}

func kbAgentErr(msg string) kbAgentOutcome {
	raw, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg}})
	return kbAgentOutcome{Raw: raw, IsError: true, Extra: map[string]any{"error": true}}
}

// kbResolve 按名称（或 id）在可查阅的库中找到一个库；kb 为空且只有一个库时取它。
func kbResolve(items []kbItem, kb string) (kbItem, error) {
	kb = strings.TrimSpace(kb)
	if kb == "" {
		if len(items) == 1 {
			return items[0], nil
		}
		return kbItem{}, errors.New("请指定知识库名称（kb）")
	}
	if id, err := uuid.Parse(kb); err == nil {
		for _, k := range items {
			if k.ID == id {
				return k, nil
			}
		}
	}
	for _, k := range items {
		if strings.EqualFold(k.Name, kb) {
			return k, nil
		}
	}
	var hit []kbItem
	for _, k := range items {
		if strings.Contains(strings.ToLower(k.Name), strings.ToLower(kb)) {
			hit = append(hit, k)
		}
	}
	if len(hit) == 1 {
		return hit[0], nil
	}
	names := make([]string, 0, len(items))
	for _, k := range items {
		names = append(names, k.Name)
	}
	return kbItem{}, fmt.Errorf("没有找到知识库「%s」；可查阅的知识库：%s", kb, strings.Join(names, "、"))
}

// runAgentKBTool 执行员工侧知识库工具：只读，权限按 task.UserID 现查（授权撤销后立即失效）。
func (s *Service) runAgentKBTool(ctx context.Context, task *Task, call agentToolCall) kbAgentOutcome {
	if task == nil || task.UserID == uuid.Nil {
		return kbAgentErr("知识库不可用")
	}
	if call.InputError != "" {
		return kbAgentErr("参数不合法：" + call.InputError)
	}
	var in struct {
		KB     string `json:"kb"`
		Query  string `json:"query"`
		Path   string `json:"path"`
		Prefix string `json:"prefix"`
		Limit  int    `json:"limit"`
	}
	if json.Unmarshal(call.Input, &in) != nil {
		return kbAgentErr("参数不合法")
	}
	var out map[string]any
	var extra map[string]any
	var userErr string
	admin := s.agentKBPlatformAdmin(ctx, task.UserID)
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		items, err := kbAccessibleTx(ctx, tx, task.UserID, admin)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			userErr = "你目前没有可以查阅的知识库"
			return nil
		}
		switch call.Name {
		case AgentToolKBList:
			if strings.TrimSpace(in.KB) == "" && len(items) > 1 {
				list := make([]map[string]any, 0, len(items))
				for _, k := range items {
					list = append(list, map[string]any{"kb": k.Name, "description": k.Description, "pages": k.Pages, "link": "/assistant/knowledge/" + k.ID.String()})
				}
				out = map[string]any{"knowledgeBases": list}
				extra = map[string]any{"kb": map[string]any{"op": "list", "count": len(list)}}
				return nil
			}
			k, err := kbResolve(items, in.KB)
			if err != nil {
				userErr = err.Error()
				return nil
			}
			pages, err := loadKBPagesBriefTx(ctx, tx, k.ID)
			if err != nil {
				return err
			}
			prefix := strings.Trim(strings.TrimSpace(in.Prefix), "/")
			list := []map[string]any{}
			for _, p := range pages {
				if prefix != "" && p.Path != prefix && !strings.HasPrefix(p.Path, prefix+"/") {
					continue
				}
				if len(list) >= 300 {
					break
				}
				list = append(list, map[string]any{"path": p.Path, "title": p.Title, "summary": p.Summary})
			}
			out = map[string]any{"kb": k.Name, "description": k.Description, "pages": list, "total": len(pages)}
			extra = map[string]any{"kb": map[string]any{"op": "list", "kbId": k.ID.String(), "kbName": k.Name, "count": len(list)}}
		case AgentToolKBSearch:
			if strings.TrimSpace(in.Query) == "" {
				userErr = "query 必填（要查找的关键词）"
				return nil
			}
			ids := make([]uuid.UUID, 0, len(items))
			if strings.TrimSpace(in.KB) != "" {
				k, err := kbResolve(items, in.KB)
				if err != nil {
					userErr = err.Error()
					return nil
				}
				ids = append(ids, k.ID)
			} else {
				for _, k := range items {
					ids = append(ids, k.ID)
				}
			}
			limit := in.Limit
			if limit <= 0 || limit > 20 {
				limit = 8
			}
			hits, err := searchKBPagesTx(ctx, tx, ids, in.Query, limit)
			if err != nil {
				return err
			}
			res := make([]map[string]any, 0, len(hits))
			refs := make([]map[string]any, 0, len(hits))
			for _, h := range hits {
				link := kbPageLink(h.KBID, h.Path)
				res = append(res, map[string]any{"kb": h.KBName, "path": h.Path, "title": h.Title, "summary": h.Summary, "snippet": h.Snippet, "link": link})
				refs = append(refs, map[string]any{"kbId": h.KBID.String(), "kbName": h.KBName, "path": h.Path, "title": h.Title, "link": link})
			}
			out = map[string]any{"results": res}
			if len(res) == 0 {
				out["note"] = "没有找到相关页面，可以换个关键词，或用 kb_list 查看目录"
			}
			extra = map[string]any{"kb": map[string]any{"op": "search", "count": len(res), "pages": refs}}
		case AgentToolKBReadPage:
			k, err := kbResolve(items, in.KB)
			if err != nil {
				userErr = err.Error()
				return nil
			}
			path, perr := normalizeKBPath(in.Path)
			if perr != nil {
				userErr = "path 不合法"
				return nil
			}
			p, err := loadKBPageTx(ctx, tx, k.ID, path)
			if errors.Is(err, pgx.ErrNoRows) {
				userErr = "知识库「" + k.Name + "」中没有页面 " + path + "，请先用 kb_search 或 kb_list 查找"
				return nil
			}
			if err != nil {
				return err
			}
			content := p.Content
			truncated := false
			if rs := []rune(content); len(rs) > kbAgentPageMax {
				content, truncated = string(rs[:kbAgentPageMax]), true
			}
			srcs := make([]string, 0, len(p.Sources))
			for _, sr := range p.Sources {
				srcs = append(srcs, sr.Title)
			}
			link := kbPageLink(k.ID, p.Path)
			out = map[string]any{"kb": k.Name, "path": p.Path, "title": p.Title, "summary": p.Summary, "content": content, "sources": srcs,
				"link": link, "updatedAt": p.UpdatedAt.In(s.billingLoc()).Format("2006-01-02")}
			if truncated {
				out["truncated"] = true
			}
			extra = map[string]any{"kb": map[string]any{"op": "read", "kbId": k.ID.String(), "kbName": k.Name, "path": p.Path, "title": p.Title, "link": link}}
		default:
			userErr = "没有这个工具"
		}
		return nil
	})
	if err != nil {
		return kbAgentErr("读取知识库失败，请稍后再试")
	}
	if userErr != "" {
		return kbAgentErr(userErr)
	}
	raw, _ := json.Marshal(out)
	return kbAgentOutcome{Raw: raw, Extra: extra}
}

// agentKBPlatformAdmin 判断员工是否平台管理员：平台管理员能在界面浏览全部知识库，其助理也能查阅全部（ADR-366）。
// 读取失败时按普通员工处理（只看库管理员身份与授权）。
func (s *Service) agentKBPlatformAdmin(ctx context.Context, userID uuid.UUID) bool {
	admin, err := s.isPlatformAdmin(ctx, userID)
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.WarnContext(ctx, "判断平台管理员身份失败，按普通员工查阅知识库", "userId", userID.String(), "err", err)
		}
		return false
	}
	return admin
}
