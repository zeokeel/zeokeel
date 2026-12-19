package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 知识库整理（LLM Wiki 编译，第 22.4 节，ADR-356、357）：每次导入（或管理员手动重建）排队一次整理，由后台任务
// platform.kb_compile 执行。AI 读本次的新资料 + 当前整个 wiki（目录 + 按需读页面），整体更新：新建页面、修订已有页面、
// 合并重复、维护总览页与页面间链接、标注来源、冲突处标「待核实」。人工编辑过的内容优先，锁定页不改。
// 模型使用管理端配置的默认模型；计费走现有预扣 / 结算（用途 knowledge，计到发起整理的管理员）。

// JobKindKBCompile 是整理任务的处理器名（queue = default）。
const JobKindKBCompile = "platform.kb_compile"

// ErrKBCompileFailed 表示整理本身失败（整理已标记为 failed）：任务不再重试。其他错误（如认领事务失败）是暂时错误，
// 由队列重试；重试用尽后由维护任务对账把整理行改为失败（ADR-474）。
var ErrKBCompileFailed = errors.New("知识库整理失败")

const (
	kbCompileMaxCalls     = 80     // 单次整理最多模型调用次数
	kbCompileMaxTokens    = 8000   // 单次调用输出上限
	kbCompileContextLimit = 90_000 // 估算 token 超过时清理较早的工具结果
	kbSourceReadChunk     = 12_000 // kb_read_source 每次返回的字数
	kbDirInlineMax        = 300    // 首条消息直接给出目录的页数上限
	kbCompileStaleAfter   = 2 * time.Hour
	kbLogMax              = 400
)

const (
	kbToolListPages  = "kb_list_pages"
	kbToolReadPage   = "kb_read_page"
	kbToolSearch     = "kb_search"
	kbToolReadSource = "kb_read_source"
	kbToolWritePage  = "kb_write_page"
	kbToolDeletePage = "kb_delete_page"
)

// kbCompileSystemPrompt 是整理任务的系统提示（LLM Wiki 约定）。
func kbCompileSystemPrompt(name, desc string) string {
	var b strings.Builder
	b.WriteString("你是企业知识库「" + name + "」的维护者，用 LLM Wiki 的方式把导入的原始资料整理成一套结构清晰、互相链接的 wiki 页面。")
	if strings.TrimSpace(desc) != "" {
		b.WriteString("这个知识库的定位：" + desc + "。")
	}
	b.WriteString(`

【页面约定】
- 每页有路径（用 / 分层，如「报价/标准报价」，最多 6 级）、标题、一句话摘要（会出现在目录和员工助理的索引里，写清这页回答什么问题）和 Markdown 正文。
- 按主题组织，而不是按资料组织：一份资料的内容可能分布到多个主题页，多份资料讲同一主题时合并到同一页。
- 路径 index 是总览页：说明本库涵盖什么、各主题入口（用链接），每次整理后都要更新。
- 页面之间用 [[路径]] 或 [[路径|显示文字]] 互相链接；相关主题要互链，不要留下孤立页面。
- 标注来源：正文中关键事实后写「（来源：资料标题）」，并在 kb_write_page 的 sources 里列出本页引用的全部资料 id（保留原有来源，追加新来源）。
- 资料之间或资料与现有页面矛盾时，不要擅自取舍：两种说法都保留，并用一行「> 待核实：……」标出差异与各自来源。
- 不编造资料里没有的内容；数字、日期、名称照原文。中文书写，简洁、条理清楚，善用标题、列表和表格。

【人工编辑优先】
- kb_read_page / kb_list_pages 中 humanEdited=true 的页面有管理员人工编辑过的内容：以人工内容为准，保留其原有段落与措辞，只在合适位置补充新信息；与新资料冲突时加「待核实」说明，不要改写或删除人工写的内容。
- locked=true 的页面已被管理员锁定，不能修改（工具会拒绝）；需要补充的信息写到其他页面并链接过去。
- 人工编辑过的页面不能删除。

【工作步骤】
1. 用 kb_read_source 完整读完本次的每份新资料（长资料按 nextOffset 分段读完）。
2. 对照目录，用 kb_search / kb_read_page 读出与新资料相关的现有页面（修改前必须先读出原文）。
3. 用 kb_write_page 新建或修订页面：修订时提交整页新内容（保留原有仍然有效的内容）。发现重复页面时合并到一页，再用 kb_delete_page 删除多余的页面（mergedInto 填合并后的路径），并修正指向它的链接。
4. 最后更新总览页 index。
5. 全部完成后，不再调用工具，直接用三五句话总结本次整理：新增了哪些主题、修订了哪些页面、有哪些待核实的问题。
`)
	return b.String()
}

const (
	kbListPagesSchema  = `{"type":"object","properties":{"prefix":{"type":"string","maxLength":200,"description":"只列出该路径下的页面"},"offset":{"type":"integer","minimum":0}},"additionalProperties":false}`
	kbReadPageSchema   = `{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":200}},"required":["path"],"additionalProperties":false}`
	kbSearchSchema     = `{"type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":200}},"required":["query"],"additionalProperties":false}`
	kbReadSourceSchema = `{"type":"object","properties":{"sourceId":{"type":"string","format":"uuid"},"offset":{"type":"integer","minimum":0}},"required":["sourceId"],"additionalProperties":false}`
	kbWritePageSchema  = `{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":200},"title":{"type":"string","maxLength":200},` +
		`"summary":{"type":"string","maxLength":300,"description":"一句话摘要"},"content":{"type":"string","description":"整页 Markdown 正文"},` +
		`"sources":{"type":"array","items":{"type":"string","format":"uuid"},"description":"本页引用的全部资料 id"},` +
		`"note":{"type":"string","maxLength":200,"description":"本次修改说明"}},"required":["path","title","summary","content"],"additionalProperties":false}`
	kbDeletePageSchema = `{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":200},"mergedInto":{"type":"string","maxLength":200}},"required":["path"],"additionalProperties":false}`
)

func kbCompileToolDefs() []AgentToolDef {
	return []AgentToolDef{
		{Name: kbToolListPages, Title: "查看目录", Description: "列出知识库页面目录：路径、标题、摘要、是否人工编辑过、是否锁定（每次最多 300 条，按 offset 翻页）。", InputSchema: json.RawMessage(kbListPagesSchema)},
		{Name: kbToolReadPage, Title: "读取页面", Description: "读取一页的完整 Markdown 正文、来源资料与编辑状态。", InputSchema: json.RawMessage(kbReadPageSchema)},
		{Name: kbToolSearch, Title: "搜索页面", Description: "按关键词搜索现有页面（标题与正文），找出与新资料相关的页面。", InputSchema: json.RawMessage(kbSearchSchema)},
		{Name: kbToolReadSource, Title: "读取资料", Description: "分段读取一份原始资料的文字（每段约 1.2 万字），按返回的 nextOffset 继续读，直到 done=true。", InputSchema: json.RawMessage(kbReadSourceSchema)},
		{Name: kbToolWritePage, Title: "写入页面", Description: "新建或修订一页（提交整页内容）。锁定页会被拒绝；人工编辑过的页面必须保留人工内容。", InputSchema: json.RawMessage(kbWritePageSchema)},
		{Name: kbToolDeletePage, Title: "删除页面", Description: "删除合并后多余的页面（mergedInto 填合并到的页面路径）。总览页、锁定页、人工编辑过的页面不能删除。", InputSchema: json.RawMessage(kbDeletePageSchema)},
	}
}

// ---- 数据 ----

type kbChange struct {
	Path        string `json:"path"`
	Title       string `json:"title"`
	Op          string `json:"op"` // create | update | delete
	HumanEdited bool   `json:"humanEdited,omitempty"`
	MergedInto  string `json:"mergedInto,omitempty"`
}

type kbLogEntry struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

type kbCompile struct {
	ID            uuid.UUID       `json:"id"`
	KBID          uuid.UUID       `json:"kbId"`
	Mode          string          `json:"mode"`
	Status        string          `json:"status"`
	RequestedBy   *uuid.UUID      `json:"requestedBy,omitempty"`
	RequesterName string          `json:"requesterName,omitempty"`
	SourceIDs     []uuid.UUID     `json:"sourceIds"`
	Summary       string          `json:"summary"`
	Error         string          `json:"error,omitempty"`
	Changes       json.RawMessage `json:"changes"`
	Log           json.RawMessage `json:"log"`
	ModelCalls    int             `json:"modelCalls"`
	InputTokens   int64           `json:"inputTokens"`
	OutputTokens  int64           `json:"outputTokens"`
	CreatedAt     time.Time       `json:"createdAt"`
	StartedAt     *time.Time      `json:"startedAt,omitempty"`
	FinishedAt    *time.Time      `json:"finishedAt,omitempty"`
}

func scanKBCompile(r pgx.Row) (kbCompile, error) {
	var c kbCompile
	var changes, log []byte
	err := r.Scan(&c.ID, &c.KBID, &c.Mode, &c.Status, &c.RequestedBy, &c.RequesterName, &c.SourceIDs, &c.Summary, &c.Error, &changes, &log,
		&c.ModelCalls, &c.InputTokens, &c.OutputTokens, &c.CreatedAt, &c.StartedAt, &c.FinishedAt)
	c.Changes, c.Log = rawOrNull(changes), rawOrNull(log)
	if c.SourceIDs == nil {
		c.SourceIDs = []uuid.UUID{}
	}
	return c, err
}

func loadKBCompilesTx(ctx context.Context, tx pgx.Tx, kbID uuid.UUID, limit int) ([]kbCompile, error) {
	rows, err := tx.Query(ctx, kbQ("kb_compile_list"), kbID, limit)
	if err != nil {
		return nil, fmt.Errorf("读取整理记录: %w", err)
	}
	defer rows.Close()
	out := []kbCompile{}
	for rows.Next() {
		c, err := scanKBCompile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// kbEnqueueCompileTx 排队一次整理：同一库已有排队中（未开始）的整理时合并到它（重建优先），否则新建整理与后台任务。
func (s *Service) kbEnqueueCompileTx(ctx context.Context, tx pgx.Tx, kbID uuid.UUID, mode string, by uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	var cur string
	err := tx.QueryRow(ctx, kbQ("kb_compile_queued"), kbID).Scan(&id, &cur)
	if err == nil {
		if mode == "rebuild" && cur != "rebuild" {
			if _, err := tx.Exec(ctx, kbQ("kb_compile_set_mode"), id, mode); err != nil {
				return uuid.Nil, fmt.Errorf("合并整理: %w", err)
			}
		}
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fmt.Errorf("读取排队中的整理: %w", err)
	}
	id, jobID, now := s.d.NewID(), s.d.NewID(), s.d.Now()
	if _, err := tx.Exec(ctx, kbQ("kb_compile_insert"), id, kbID, mode, by, jobID, now); err != nil {
		return uuid.Nil, fmt.Errorf("排队整理: %w", err)
	}
	payload, _ := json.Marshal(map[string]any{"compileId": id, "kbId": kbID})
	if _, err := tx.Exec(ctx, enqueueJobSQL, jobID, "default", JobKindKBCompile, nil, payload, 0, now, 2, "kb_compile:"+id.String(), by); err != nil {
		return uuid.Nil, fmt.Errorf("排队整理任务: %w", err)
	}
	return id, nil
}

// ---- 能力 ----

const kbCompileSchema = `{"type":"object","properties":{"id":` + uuidType + `,"kbId":` + uuidType + `,"mode":{"type":"string","enum":["incremental","rebuild"]},` +
	`"status":{"type":"string","enum":["queued","running","done","failed"]},"requestedBy":` + uuidType + `,"requesterName":{"type":"string"},` +
	`"sourceIds":{"type":"array","items":` + uuidType + `},"summary":{"type":"string"},"error":{"type":"string"},"changes":{"type":"array"},"log":{"type":"array"},` +
	`"modelCalls":{"type":"integer"},"inputTokens":{"type":"integer"},"outputTokens":{"type":"integer"},"createdAt":` + dateTime + `,` +
	`"startedAt":` + dateTime + `,"finishedAt":` + dateTime + `},"required":["id","kbId","mode","status","createdAt"]}`

func (s *Service) kbCompileSpecs() []contract.CapabilitySpec {
	kbIn := prop("kbId", uuidType)
	start := mutationSpec("platform.kb.compile.start", "重新整理知识库",
		"知识库管理员手动排队一次整理：incremental 只整理待整理的资料；rebuild 让 AI 重新通读全部资料并整体修订 wiki（人工编辑的内容仍然优先）。已有排队中的整理时合并为一次。",
		contract.RiskLow, false, kbIn+","+prop("mode", `{"type":"string","enum":["incremental","rebuild"],"default":"rebuild"}`),
		kbCompileSchema, []string{"kbId"}, s.kbCompileStart, ex("重新整理", `{"kbId":"`+exKBID+`","mode":"rebuild"}`, ""))
	list := querySpec("platform.kb.compile.list", "整理记录",
		"列出知识库的整理记录（新的在前）：状态（排队中 / 进行中 / 完成 / 失败）、处理的资料、改了哪些页面、步骤日志与用量。只有知识库管理员可以查看。",
		kbIn+","+prop("limit", `{"type":"integer","minimum":1,"maximum":100}`), outSchema(`"items":{"type":"array","items":`+kbCompileSchema+`}`, "items"),
		s.kbCompileList, ex("整理记录", `{"kbId":"`+exKBID+`"}`, ""))
	list.Input = json.RawMessage(objSchema(kbIn+","+prop("limit", `{"type":"integer","minimum":1,"maximum":100}`), "kbId"))
	return []contract.CapabilitySpec{start, list}
}

func (s *Service) kbCompileStart(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID uuid.UUID `json:"kbId"`
		Mode string    `json:"mode"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Mode == "" {
		in.Mode = "rebuild"
	}
	if in.Mode != "incremental" && in.Mode != "rebuild" {
		return nil, validation("mode", reasonInvalid, "mode 只能是 incremental 或 rebuild")
	}
	return s.kbMutate(ctx, c, in.KBID, func(ctx context.Context, tx pgx.Tx, _ kbAccess) (*outcome, error) {
		id, err := s.kbEnqueueCompileTx(ctx, tx, in.KBID, in.Mode, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		cp, err := scanKBCompile(tx.QueryRow(ctx, kbQ("kb_compile_get"), id))
		if err != nil {
			return nil, fmt.Errorf("读取整理: %w", err)
		}
		return &outcome{Value: cp, Ident: map[string]any{"id": id}}, nil
	})
}

func (s *Service) kbCompileList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID  uuid.UUID `json:"kbId"`
		Limit int       `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 || in.Limit > 100 {
		in.Limit = 20
	}
	var items []kbCompile
	err := s.kbRead(ctx, c, in.KBID, true, func(ctx context.Context, tx pgx.Tx, _ kbAccess) error {
		var err error
		items, err = loadKBCompilesTx(ctx, tx, in.KBID, in.Limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

// ---- 后台任务 ----

// HandleKBCompileJob 执行一次整理（cmd 登记为 platform.kb_compile 的处理器）。返回 retryAfter > 0 表示同一库已有
// 进行中的整理，稍后再试（不计失败次数）；返回包含 ErrKBCompileFailed 的错误时整理已标记为失败（调用方按永久失败处理），
// 其他错误为暂时错误。
func (s *Service) HandleKBCompileJob(ctx context.Context, payload json.RawMessage) (json.RawMessage, time.Duration, error) {
	var p struct {
		CompileID uuid.UUID `json:"compileId"`
	}
	if err := json.Unmarshal(payload, &p); err != nil || p.CompileID == uuid.Nil {
		return nil, 0, fmt.Errorf("%w: platform.kb_compile 参数无效: %v", ErrKBCompileFailed, err)
	}
	var kbID uuid.UUID
	var mode string
	var by *uuid.UUID
	claimed := false
	var status string
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.d.Now()
		err := tx.QueryRow(ctx, kbQ("kb_compile_claim"), p.CompileID, now, now.Add(-kbCompileStaleAfter)).Scan(&kbID, &mode, &by)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `SELECT status FROM platform.kb_compile WHERE id = $1`, p.CompileID).Scan(&status)
			if errors.Is(err, pgx.ErrNoRows) {
				status = "gone"
				return nil
			}
			return err
		}
		if err != nil {
			return err
		}
		claimed = true
		ids, err := pgxCollectUUIDs(tx.Query(ctx, kbQ("kb_compile_take_sources"), kbID, p.CompileID, mode == "rebuild"))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, kbQ("kb_compile_set_sources"), p.CompileID, ids)
		return err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("开始整理: %w", err)
	}
	if !claimed {
		if status == "queued" || status == "running" {
			return nil, 15 * time.Second, nil // 同一库另一次整理进行中
		}
		res, _ := json.Marshal(map[string]any{"status": status})
		return res, 0, nil // 已结束或库已删除
	}
	userID := uuid.Nil
	if by != nil {
		userID = *by
	}
	summary, runErr := s.runKBCompile(ctx, p.CompileID, kbID, userID)
	if runErr != nil {
		if ctx.Err() != nil {
			// worker 退出或租约丢失：整理保持进行中，由队列重试时重新认领（同一整理可重入）。
			return nil, 0, ctx.Err()
		}
		msg := kbCompileErrorText(runErr)
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = s.platformWrite(bg, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, kbQ("kb_compile_finish"), p.CompileID, "failed", "", msg, s.d.Now())
			return err
		})
		return nil, 0, fmt.Errorf("%w: %w", ErrKBCompileFailed, runErr)
	}
	res, _ := json.Marshal(map[string]any{"status": "done", "summary": summary})
	return res, 0, nil
}

func pgxCollectUUIDs(rows pgx.Rows, err error) ([]uuid.UUID, error) {
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if ids == nil {
		ids = []uuid.UUID{}
	}
	return ids, err
}

// kbCompileErrorText 把失败原因换成管理员看得懂的说明。
func kbCompileErrorText(err error) string {
	if ce := contract.AsError(err); ce != nil && ce.Message != "" {
		switch ce.Code {
		case contract.CodeBudgetExceeded:
			return "AI 用量额度不足，整理已停止：" + ce.Message
		}
		return ce.Message
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "整理被中断（服务重启或超时），请重新整理"
	}
	return "整理时出错，请稍后重新整理；如果反复失败请联系平台管理员查看日志"
}

// kbCompileRun 是一次整理的运行状态。
type kbCompileRun struct {
	s         *Service
	id, kbID  uuid.UUID
	userID    uuid.UUID
	sources   []uuid.UUID
	changes   []kbChange
	log       []kbLogEntry
	calls     int
	in, out   int64
	readPages map[string]bool
}

func (r *kbCompileRun) logf(format string, a ...any) {
	if len(r.log) >= kbLogMax {
		return
	}
	r.log = append(r.log, kbLogEntry{At: r.s.d.Now(), Text: fmt.Sprintf(format, a...)})
}

func (r *kbCompileRun) change(ch kbChange) {
	for i, c := range r.changes {
		if c.Path == ch.Path {
			if c.Op == "create" && ch.Op == "update" {
				ch.Op = "create"
			}
			r.changes[i] = ch
			return
		}
	}
	r.changes = append(r.changes, ch)
}

func (r *kbCompileRun) persist(ctx context.Context) {
	changes, _ := json.Marshal(r.changes)
	log, _ := json.Marshal(r.log)
	if r.changes == nil {
		changes = []byte("[]")
	}
	err := r.s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, kbQ("kb_compile_progress"), r.id, changes, log, r.calls, r.in, r.out)
		return err
	})
	if err != nil && r.s.d.Logger != nil {
		r.s.d.Logger.WarnContext(ctx, "保存知识库整理进度失败", "compileId", r.id.String(), "err", err)
	}
}

// runKBCompile 执行整理主循环；成功时把资料标为已整理、整理标为完成，返回总结。
func (s *Service) runKBCompile(ctx context.Context, compileID, kbID, userID uuid.UUID) (string, error) {
	opts := s.agentRuntimeOptions()
	if opts.Model == nil {
		return "", contract.Errorf(contract.CodeUnavailable, "AI 模型尚未配置或未启用，请平台管理员在「AI 模型」中配置后重新整理")
	}
	if userID == uuid.Nil {
		return "", contract.Errorf(contract.CodeUnavailable, "发起整理的管理员已不存在，请重新整理")
	}
	var name, desc string
	var sources []uuid.UUID
	type srcBrief struct {
		ID     uuid.UUID
		Title  string
		Chars  int
		Status string
	}
	var briefs []srcBrief
	var pages []kbPageBrief
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var icon string
		var ca, ua time.Time
		var id uuid.UUID
		if err := tx.QueryRow(ctx, kbQ("kb_get"), kbID).Scan(&id, &name, &desc, &icon, &ca, &ua); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT source_ids FROM platform.kb_compile WHERE id = $1`, compileID).Scan(&sources); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, kbQ("kb_source_brief"), sources)
		if err != nil {
			return err
		}
		for rows.Next() {
			var b srcBrief
			if err := rows.Scan(&b.ID, &b.Title, &b.Chars, &b.Status); err != nil {
				rows.Close()
				return err
			}
			briefs = append(briefs, b)
		}
		rows.Close()
		pages, err = loadKBPagesBriefTx(ctx, tx, kbID)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("读取知识库: %w", err)
	}
	run := &kbCompileRun{s: s, id: compileID, kbID: kbID, userID: userID, sources: sources, readPages: map[string]bool{}}
	if len(briefs) == 0 {
		run.logf("没有需要整理的新资料")
		return s.finishKBCompile(ctx, run, "没有需要整理的新资料，知识库保持不变。")
	}
	run.logf("开始整理：%d 份资料，现有 %d 个页面", len(briefs), len(pages))
	run.persist(ctx)

	var first strings.Builder
	first.WriteString("本次需要整理进知识库的资料：\n")
	for _, b := range briefs {
		fmt.Fprintf(&first, "- sourceId=%s 《%s》（%d 字）\n", b.ID, b.Title, b.Chars)
	}
	if len(pages) == 0 {
		first.WriteString("\n知识库目前是空的：请根据资料设计主题结构，创建各主题页面和总览页 index。\n")
	} else {
		fmt.Fprintf(&first, "\n现有 %d 个页面", len(pages))
		if len(pages) <= kbDirInlineMax {
			first.WriteString("（路径｜标题｜摘要｜状态）：\n")
			for _, p := range pages {
				first.WriteString(kbDirLine(p))
			}
		} else {
			first.WriteString("，目录较大，请用 kb_list_pages 分页查看、用 kb_search 查找相关页面。\n")
		}
	}
	first.WriteString("\n请按工作步骤开始整理。")
	msgs := []AgentMessage{{Role: AgentRoleUser, Content: []AgentContentBlock{{Type: AgentBlockText, Text: first.String()}}}}
	system := kbCompileSystemPrompt(name, desc)
	tools := kbCompileToolDefs()
	summary := ""
	for {
		if run.calls >= kbCompileMaxCalls {
			run.logf("已达到单次整理的步数上限（%d 步），剩余内容可再次整理", kbCompileMaxCalls)
			summary = "本次整理步数较多，已在上限处停止；已写入的页面已保存，可以点「重新整理」继续完善。"
			break
		}
		if agentEstimatePromptTokens(system, msgs, tools) > kbCompileContextLimit {
			msgs, _ = agentClearOldToolResults(msgs, 6, 400)
		}
		req := AgentModelRequest{System: system, Messages: msgs, Tools: tools, MaxTokens: kbCompileMaxTokens}
		resp, err := s.kbModelCall(ctx, opts, run, &req)
		if err != nil {
			run.persist(ctx)
			return "", err
		}
		blocks, calls, text := normalizeAgentModelResponse(resp, run.calls)
		if len(blocks) > 0 {
			msgs = append(msgs, AgentMessage{Role: AgentRoleAssistant, Content: blocks})
		}
		if len(calls) == 0 {
			summary = strings.TrimSpace(text)
			break
		}
		var results []AgentContentBlock
		for _, call := range calls {
			raw, isErr := s.runKBCompileTool(ctx, run, call)
			results = append(results, agentToolResultBlock(call.ID, string(raw), isErr))
		}
		msgs = append(msgs, AgentMessage{Role: AgentRoleUser, Content: results})
		run.persist(ctx)
	}
	if err := s.ensureKBIndex(ctx, run); err != nil {
		return "", err
	}
	if summary == "" {
		summary = fmt.Sprintf("已整理 %d 份资料，改动 %d 个页面。", len(briefs), len(run.changes))
	}
	return s.finishKBCompile(ctx, run, summary)
}

func kbDirLine(p kbPageBrief) string {
	st := ""
	if p.HumanEdited {
		st += " 人工编辑过"
	}
	if p.Locked {
		st += " 已锁定"
	}
	return "- " + p.Path + "｜" + p.Title + "｜" + p.Summary + "｜" + strings.TrimSpace(st) + "\n"
}

func (s *Service) finishKBCompile(ctx context.Context, run *kbCompileRun, summary string) (string, error) {
	run.logf("整理完成")
	run.persist(ctx)
	now := s.d.Now()
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, kbQ("kb_compile_sources_done"), run.sources, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, kbQ("kb_compile_finish"), run.id, "done", summary, "", now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, kbQ("kb_touch"), run.kbID, now)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("保存整理结果: %w", err)
	}
	return summary, nil
}

// ensureKBIndex 在 AI 没有写总览页时生成一个目录式总览（保证每个库都有 index）。
func (s *Service) ensureKBIndex(ctx context.Context, run *kbCompileRun) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		pages, err := loadKBPagesBriefTx(ctx, tx, run.kbID)
		if err != nil {
			return err
		}
		var b strings.Builder
		b.WriteString("# 总览\n\n")
		n := 0
		for _, p := range pages {
			if p.Path == KBIndexPath {
				return nil
			}
			fmt.Fprintf(&b, "- [[%s|%s]]", p.Path, p.Title)
			if p.Summary != "" {
				b.WriteString("：" + p.Summary)
			}
			b.WriteString("\n")
			n++
		}
		if n == 0 {
			return nil
		}
		summary := "知识库目录"
		cid := run.id
		if _, err := s.writeKBPageTx(ctx, tx, kbPageWrite{KBID: run.kbID, Path: KBIndexPath, Title: "总览", Summary: &summary, Content: b.String(),
			Editor: kbEditorAI, CompileID: &cid, Note: "自动生成目录"}); err != nil {
			return err
		}
		run.change(kbChange{Path: KBIndexPath, Title: "总览", Op: "create"})
		return nil
	})
}

// kbModelCall 调用模型并计费（用途 knowledge，计到发起整理的管理员）。
func (s *Service) kbModelCall(ctx context.Context, opts AgentRuntimeOptions, run *kbCompileRun, req *AgentModelRequest) (*AgentModelResponse, error) {
	prompt := agentEstimatePromptTokens(req.System, req.Messages, req.Tools)
	var billRes *BillingReservation
	if opts.Billing != nil {
		var modelID string
		var binding any
		var err error
		if bf, ok := opts.Billing.(AgentBillingBindingFor); ok {
			modelID, binding, err = bf.BillingBindingFor(ctx, "")
		} else if bb, ok := opts.Billing.(AgentBillingBinding); ok {
			modelID, binding, err = bb.BillingBinding(ctx)
		} else {
			modelID, err = opts.Billing.BillingModel(ctx)
		}
		if err != nil {
			return nil, contract.Wrap(contract.CodeUnavailable, err, "AI 模型配置不可用，请平台管理员检查「AI 模型」设置")
		}
		req.Model, req.Binding = modelID, binding
		if modelID != "" {
			res, err := s.BillingReserveCall(ctx, BillingCallInput{UserID: run.userID, Purpose: "knowledge", ModelID: modelID,
				PromptTokens: prompt, MaxTokens: int64(req.MaxTokens), RequestID: fmt.Sprintf("kb:%s:%d", run.id, run.calls)})
			if err != nil {
				return nil, err
			}
			billRes = res
		}
	}
	run.calls++
	resp, err := opts.Model.Stream(ctx, *req, nil)
	if err != nil {
		if billRes != nil {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = s.BillingReleaseCall(bg, billRes)
			cancel()
		}
		return nil, fmt.Errorf("调用 AI 模型: %w", err)
	}
	u := agentUsageOrEstimate(resp, prompt)
	run.in += u.InputTokens
	run.out += u.OutputTokens
	if billRes != nil {
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		_ = s.BillingSettleUsage(bg, billRes, BillingUsage(u))
		cancel()
	}
	return resp, nil
}

func kbToolErr(msg string) (json.RawMessage, bool) {
	raw, _ := json.Marshal(map[string]any{"error": msg})
	return raw, true
}

func kbToolOK(v any) (json.RawMessage, bool) {
	raw, _ := json.Marshal(v)
	return raw, false
}

// runKBCompileTool 执行整理工具（只作用于本库）。
func (s *Service) runKBCompileTool(ctx context.Context, run *kbCompileRun, call agentToolCall) (json.RawMessage, bool) {
	if call.InputError != "" {
		return kbToolErr("参数不合法：" + call.InputError)
	}
	switch call.Name {
	case kbToolListPages:
		var in struct {
			Prefix string `json:"prefix"`
			Offset int    `json:"offset"`
		}
		_ = json.Unmarshal(call.Input, &in)
		var pages []kbPageBrief
		if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			pages, err = loadKBPagesBriefTx(ctx, tx, run.kbID)
			return err
		}); err != nil {
			return kbToolErr("读取目录失败")
		}
		prefix := strings.Trim(strings.TrimSpace(in.Prefix), "/")
		var sel []map[string]any
		for _, p := range pages {
			if prefix != "" && p.Path != prefix && !strings.HasPrefix(p.Path, prefix+"/") {
				continue
			}
			sel = append(sel, map[string]any{"path": p.Path, "title": p.Title, "summary": p.Summary, "humanEdited": p.HumanEdited, "locked": p.Locked})
		}
		total := len(sel)
		off := min(max(in.Offset, 0), total)
		end := min(off+kbDirInlineMax, total)
		out := map[string]any{"pages": sel[off:end], "total": total}
		if end < total {
			out["nextOffset"] = end
		}
		run.logf("查看目录")
		return kbToolOK(out)

	case kbToolReadPage:
		var in struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(call.Input, &in)
		path, err := normalizeKBPath(in.Path)
		if err != nil {
			return kbToolErr("path 不合法")
		}
		var p *kbPage
		err = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			p, err = loadKBPageTx(ctx, tx, run.kbID, path)
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return kbToolErr("没有这个页面：" + path)
		}
		if err != nil {
			return kbToolErr("读取页面失败")
		}
		run.readPages[path] = true
		run.logf("阅读页面「%s」", p.Title)
		out := map[string]any{"path": p.Path, "title": p.Title, "summary": p.Summary, "content": p.Content, "sources": p.Sources,
			"humanEdited": p.HumanEditedAt != nil, "locked": p.Locked, "lastEditor": p.EditedBy}
		if p.HumanEditedAt != nil {
			out["note"] = "本页有管理员人工编辑的内容：以人工内容为准，保留原有段落，只补充新信息；冲突处加「待核实」。"
		}
		if p.Locked {
			out["note"] = "本页已被管理员锁定，不能修改。"
		}
		return kbToolOK(out)

	case kbToolSearch:
		var in struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(call.Input, &in)
		var hits []kbSearchHit
		if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			hits, err = searchKBPagesTx(ctx, tx, []uuid.UUID{run.kbID}, in.Query, 15)
			return err
		}); err != nil {
			return kbToolErr("搜索失败")
		}
		res := make([]map[string]any, 0, len(hits))
		for _, h := range hits {
			res = append(res, map[string]any{"path": h.Path, "title": h.Title, "summary": h.Summary, "snippet": h.Snippet})
		}
		run.logf("搜索页面：%s", truncateAgentRunes(in.Query, 40))
		return kbToolOK(map[string]any{"results": res})

	case kbToolReadSource:
		var in struct {
			SourceID string `json:"sourceId"`
			Offset   int    `json:"offset"`
		}
		_ = json.Unmarshal(call.Input, &in)
		id, err := uuid.Parse(strings.TrimSpace(in.SourceID))
		if err != nil {
			return kbToolErr("sourceId 不合法")
		}
		var title, text string
		err = s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, kbQ("kb_source_text"), id, run.kbID).Scan(&title, &text)
		})
		if err != nil {
			return kbToolErr("没有这份资料")
		}
		rs := []rune(text)
		off := min(max(in.Offset, 0), len(rs))
		end := min(off+kbSourceReadChunk, len(rs))
		out := map[string]any{"sourceId": id, "title": title, "text": string(rs[off:end]), "offset": off, "total": len(rs), "done": end >= len(rs)}
		if end < len(rs) {
			out["nextOffset"] = end
		}
		if off == 0 {
			run.logf("阅读资料《%s》", title)
		}
		return kbToolOK(out)

	case kbToolWritePage:
		var in struct {
			Path    string   `json:"path"`
			Title   string   `json:"title"`
			Summary string   `json:"summary"`
			Content string   `json:"content"`
			Sources []string `json:"sources"`
			Note    string   `json:"note"`
		}
		if json.Unmarshal(call.Input, &in) != nil {
			return kbToolErr("参数不合法")
		}
		path, err := normalizeKBPath(in.Path)
		if err != nil {
			return kbToolErr(contract.AsError(err).Message)
		}
		if strings.TrimSpace(in.Content) == "" {
			return kbToolErr("content 不能为空")
		}
		var srcs []uuid.UUID
		for _, x := range in.Sources {
			if id, err := uuid.Parse(strings.TrimSpace(x)); err == nil && !containsUUID(srcs, id) {
				srcs = append(srcs, id)
			}
		}
		if srcs == nil {
			srcs = []uuid.UUID{}
		}
		summary := in.Summary
		cid := run.id
		var r kbPageWriteResult
		var existed bool
		err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.kb_page WHERE kb_id = $1 AND path = $2)`, run.kbID, path).Scan(&existed); err != nil {
				return err
			}
			if existed {
				// 只保留本库存在的资料 id，并保留原有来源（AI 漏写时不丢引用）。
				var cur []uuid.UUID
				if err := tx.QueryRow(ctx, `SELECT sources FROM platform.kb_page WHERE kb_id = $1 AND path = $2`, run.kbID, path).Scan(&cur); err != nil {
					return err
				}
				for _, id := range cur {
					if !containsUUID(srcs, id) {
						srcs = append(srcs, id)
					}
				}
			}
			valid, err := pgxCollectUUIDs(tx.Query(ctx, `SELECT id FROM platform.kb_source WHERE kb_id = $1 AND id = ANY ($2::uuid[])`, run.kbID, srcs))
			if err != nil {
				return err
			}
			kept := []uuid.UUID{}
			for _, id := range srcs {
				if containsUUID(valid, id) {
					kept = append(kept, id)
				}
			}
			r, err = s.writeKBPageTx(ctx, tx, kbPageWrite{KBID: run.kbID, Path: path, Title: in.Title, Summary: &summary, Content: in.Content,
				Sources: kept, Editor: kbEditorAI, CompileID: &cid, Note: kbClampRunes(strings.TrimSpace(in.Note), 200), RespectLock: true})
			return err
		})
		if err != nil {
			if ce := contract.AsError(err); ce != nil && ce.Message != "" {
				return kbToolErr(ce.Message)
			}
			return kbToolErr("保存页面失败")
		}
		op := "update"
		if r.Created {
			op = "create"
			run.logf("新建页面「%s」", r.Title)
		} else if r.HumanEdited {
			run.logf("修订页面「%s」（含人工编辑内容，请复核）", r.Title)
		} else {
			run.logf("修订页面「%s」", r.Title)
		}
		run.change(kbChange{Path: path, Title: r.Title, Op: op, HumanEdited: r.HumanEdited && !r.Created})
		out := map[string]any{"status": "saved", "path": path, "version": r.Version, "created": r.Created}
		if existed && !run.readPages[path] {
			out["warning"] = "修改已有页面前应先用 kb_read_page 读出原文，确认没有丢失原有内容"
		}
		return kbToolOK(out)

	case kbToolDeletePage:
		var in struct {
			Path       string `json:"path"`
			MergedInto string `json:"mergedInto"`
		}
		_ = json.Unmarshal(call.Input, &in)
		path, err := normalizeKBPath(in.Path)
		if err != nil {
			return kbToolErr("path 不合法")
		}
		if path == KBIndexPath {
			return kbToolErr("总览页不能删除")
		}
		var title string
		err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var locked, human bool
			err := tx.QueryRow(ctx, `SELECT title, locked, human_edited_at IS NOT NULL FROM platform.kb_page WHERE kb_id = $1 AND path = $2 FOR UPDATE`,
				run.kbID, path).Scan(&title, &locked, &human)
			if err != nil {
				return err
			}
			if locked {
				return contract.Errorf(contract.CodeConflict, "这个页面已被管理员锁定，不能删除")
			}
			if human {
				return contract.Errorf(contract.CodeConflict, "这个页面有管理员人工编辑的内容，AI 不能删除；请保留它，或把新内容合并进来")
			}
			_, err = tx.Exec(ctx, `DELETE FROM platform.kb_page WHERE kb_id = $1 AND path = $2`, run.kbID, path)
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return kbToolErr("没有这个页面：" + path)
		}
		if err != nil {
			if ce := contract.AsError(err); ce != nil && ce.Message != "" {
				return kbToolErr(ce.Message)
			}
			return kbToolErr("删除页面失败")
		}
		merged := strings.TrimSpace(in.MergedInto)
		if merged != "" {
			run.logf("合并页面「%s」到 %s", title, merged)
		} else {
			run.logf("删除页面「%s」", title)
		}
		run.change(kbChange{Path: path, Title: title, Op: "delete", MergedInto: merged})
		return kbToolOK(map[string]any{"status": "deleted", "path": path})
	}
	return kbToolErr("没有这个工具：" + call.Name)
}

func containsUUID(ids []uuid.UUID, id uuid.UUID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}
