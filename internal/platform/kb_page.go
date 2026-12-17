package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 知识库页面（第 22.3 节，ADR-356、357）：浏览、人工编辑、版本历史与回滚、全文检索。

type kbSourceRef struct {
	ID    uuid.UUID `json:"id"`
	Title string    `json:"title"`
}

type kbPage struct {
	KBID          uuid.UUID     `json:"kbId"`
	Path          string        `json:"path"`
	Title         string        `json:"title"`
	Summary       string        `json:"summary"`
	Content       string        `json:"content"`
	Sources       []kbSourceRef `json:"sources"`
	Locked        bool          `json:"locked"`
	Version       int           `json:"version"`
	EditedBy      string        `json:"editedBy"`
	EditorName    string        `json:"editorName,omitempty"`
	HumanEditedAt *time.Time    `json:"humanEditedAt,omitempty"`
	CreatedAt     time.Time     `json:"createdAt"`
	UpdatedAt     time.Time     `json:"updatedAt"`
	id            uuid.UUID
	sourceIDs     []uuid.UUID
}

// loadKBPageTx 读取一页（含来源标题）；不存在返回 pgx.ErrNoRows。
func loadKBPageTx(ctx context.Context, tx pgx.Tx, kbID uuid.UUID, path string) (*kbPage, error) {
	p := &kbPage{KBID: kbID}
	var editor *uuid.UUID
	err := tx.QueryRow(ctx, kbQ("kb_page_get"), kbID, path).Scan(&p.id, &p.Path, &p.Title, &p.Summary, &p.Content, &p.sourceIDs, &p.Locked,
		&p.Version, &p.EditedBy, &editor, &p.EditorName, &p.HumanEditedAt, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if p.EditedBy == kbEditorAI {
		p.EditorName = ""
	}
	p.Sources, err = kbSourceRefsTx(ctx, tx, kbID, p.sourceIDs)
	return p, err
}

func kbSourceRefsTx(ctx context.Context, tx pgx.Tx, kbID uuid.UUID, ids []uuid.UUID) ([]kbSourceRef, error) {
	out := []kbSourceRef{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, kbQ("kb_source_titles"), kbID, ids)
	if err != nil {
		return nil, fmt.Errorf("读取页面来源: %w", err)
	}
	defer rows.Close()
	byID := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var t string
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		byID[id] = t
	}
	for _, id := range ids { // 保持页面中的引用顺序；已删除的资料不再列出
		if t, ok := byID[id]; ok {
			out = append(out, kbSourceRef{ID: id, Title: t})
		}
	}
	return out, rows.Err()
}

// kbPageWrite 是一次页面保存（人工或 AI）。
type kbPageWrite struct {
	KBID      uuid.UUID
	Path      string // 已规范化
	NewPath   string // 改路径（空 = 不改）
	Title     string
	Summary   *string
	Content   string
	Sources   []uuid.UUID // nil = 保留原来源
	Locked    *bool
	Editor    string // ai | human
	EditorID  *uuid.UUID
	CompileID *uuid.UUID
	Note      string
	// BaseVersion 非零时做乐观锁：页面版本已变则返回 conflict（人工编辑防覆盖）。
	BaseVersion int
	// RespectLock 为 true 时（AI 写入）锁定页拒绝修改。
	RespectLock bool
}

// kbPageWriteResult 是保存结果。
type kbPageWriteResult struct {
	Created     bool
	Version     int
	HumanEdited bool // 保存前页面有人工编辑（AI 修订时记入整理记录供复核）
	Title       string
}

var errKBPageLocked = contract.Errorf(contract.CodeConflict, "这个页面已被管理员锁定，AI 不能修改；需要补充的内容请写到其他页面，或在总览中标注待核实")

// writeKBPageTx 新建或修改一页并写版本行（同一事务）。
func (s *Service) writeKBPageTx(ctx context.Context, tx pgx.Tx, w kbPageWrite) (kbPageWriteResult, error) {
	title := strings.TrimSpace(w.Title)
	if title == "" {
		title = kbDefaultTitle(w.Path)
	}
	if utf8.RuneCountInString(title) > kbTitleMaxRunes {
		return kbPageWriteResult{}, validation("title", reasonInvalid, "页面标题不能超过 200 字")
	}
	if utf8.RuneCountInString(w.Content) > kbContentMaxRunes {
		return kbPageWriteResult{}, validation("content", reasonInvalid, "页面内容不能超过 10 万字，请拆成多个页面")
	}
	now := s.d.Now()
	var humanAt *time.Time
	if w.Editor == kbEditorHuman {
		humanAt = &now
	}
	var (
		id         uuid.UUID
		version    int
		locked     bool
		prevHuman  *time.Time
		curTitle   string
		curSummary string
		curContent string
		curSources []uuid.UUID
	)
	err := tx.QueryRow(ctx, kbQ("kb_page_lock_row"), w.KBID, w.Path).Scan(&id, &version, &locked, &prevHuman, &curTitle, &curSummary, &curContent, &curSources)
	if errors.Is(err, pgx.ErrNoRows) {
		if w.BaseVersion > 0 {
			return kbPageWriteResult{}, contract.Errorf(contract.CodeConflict, "这个页面已被删除或改名，请刷新后再编辑")
		}
		path := w.Path
		if w.NewPath != "" {
			path = w.NewPath
		}
		summary := ""
		if w.Summary != nil {
			summary = kbClampRunes(strings.TrimSpace(*w.Summary), kbSummaryMaxRunes)
		}
		srcs := w.Sources
		if srcs == nil {
			srcs = []uuid.UUID{}
		}
		lock := w.Locked != nil && *w.Locked
		id = s.d.NewID()
		if _, err := tx.Exec(ctx, kbQ("kb_page_insert"), id, w.KBID, path, title, summary, w.Content, srcs, lock, w.Editor, w.EditorID, humanAt,
			agentMemoryTSText(title+" "+summary+" "+w.Content), now); err != nil {
			if isUniqueViolation(err) {
				return kbPageWriteResult{}, validation("path", reasonDuplicate, "已有相同路径的页面")
			}
			return kbPageWriteResult{}, fmt.Errorf("新建页面: %w", err)
		}
		if _, err := tx.Exec(ctx, kbQ("kb_page_version_insert"), id, 1, path, title, summary, w.Content, srcs, w.Editor, w.EditorID, w.CompileID, w.Note, now); err != nil {
			return kbPageWriteResult{}, fmt.Errorf("写页面版本: %w", err)
		}
		return kbPageWriteResult{Created: true, Version: 1, Title: title}, nil
	}
	if err != nil {
		return kbPageWriteResult{}, fmt.Errorf("读取页面: %w", err)
	}
	if w.RespectLock && locked {
		return kbPageWriteResult{}, errKBPageLocked
	}
	if w.BaseVersion > 0 && w.BaseVersion != version {
		return kbPageWriteResult{}, contract.Errorf(contract.CodeConflict, "页面已被其他人或 AI 修改（当前第 %d 版），请刷新后再编辑", version)
	}
	path := w.Path
	if w.NewPath != "" && w.NewPath != w.Path {
		if w.Path == KBIndexPath {
			return kbPageWriteResult{}, validation("newPath", reasonInvalid, "总览页不能改路径")
		}
		path = w.NewPath
	}
	summary := curSummary
	if w.Summary != nil {
		summary = kbClampRunes(strings.TrimSpace(*w.Summary), kbSummaryMaxRunes)
	}
	srcs := curSources
	if w.Sources != nil {
		srcs = w.Sources
	}
	lock := locked
	if w.Locked != nil {
		lock = *w.Locked
	}
	if path == w.Path && title == curTitle && summary == curSummary && w.Content == curContent && lock == locked && sameUUIDs(srcs, curSources) {
		return kbPageWriteResult{Version: version, HumanEdited: prevHuman != nil, Title: title}, nil // 没有变化：不新增版本
	}
	if err := tx.QueryRow(ctx, kbQ("kb_page_update"), id, path, title, summary, w.Content, srcs, lock, w.Editor, w.EditorID, humanAt,
		agentMemoryTSText(title+" "+summary+" "+w.Content), now).Scan(&version); err != nil {
		if isUniqueViolation(err) {
			return kbPageWriteResult{}, validation("newPath", reasonDuplicate, "已有相同路径的页面")
		}
		return kbPageWriteResult{}, fmt.Errorf("保存页面: %w", err)
	}
	if _, err := tx.Exec(ctx, kbQ("kb_page_version_insert"), id, version, path, title, summary, w.Content, srcs, w.Editor, w.EditorID, w.CompileID, w.Note, now); err != nil {
		return kbPageWriteResult{}, fmt.Errorf("写页面版本: %w", err)
	}
	return kbPageWriteResult{Version: version, HumanEdited: prevHuman != nil, Title: title}, nil
}

func sameUUIDs(a, b []uuid.UUID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func kbClampRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ---- 检索 ----

type kbSearchHit struct {
	KBID    uuid.UUID `json:"kbId"`
	KBName  string    `json:"kbName"`
	Path    string    `json:"path"`
	Title   string    `json:"title"`
	Summary string    `json:"summary"`
	Snippet string    `json:"snippet"`
}

// searchKBPagesTx 在给定库中检索页面（二字切分全文 + 标题 / 路径 / 正文子串）。
func searchKBPagesTx(ctx context.Context, tx pgx.Tx, kbIDs []uuid.UUID, query string, limit int) ([]kbSearchHit, error) {
	query = strings.TrimSpace(query)
	out := []kbSearchHit{}
	if query == "" || len(kbIDs) == 0 {
		return out, nil
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query) + "%"
	rows, err := tx.Query(ctx, kbQ("kb_page_search"), kbIDs, agentMemoryTSQuery(query), pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("检索知识库: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h kbSearchHit
		var content string
		var rank float64
		if err := rows.Scan(&h.KBID, &h.KBName, &h.Path, &h.Title, &h.Summary, &content, &rank); err != nil {
			return nil, fmt.Errorf("检索知识库: %w", err)
		}
		h.Snippet = kbSnippet(content, query, 120)
		out = append(out, h)
	}
	return out, rows.Err()
}

// ---- 能力 ----

const kbPageSchema = `{"type":"object","properties":{"kbId":` + uuidType + `,"path":{"type":"string"},"title":{"type":"string"},"summary":{"type":"string"},` +
	`"content":{"type":"string"},"sources":{"type":"array","items":{"type":"object","properties":{"id":` + uuidType + `,"title":{"type":"string"}}}},` +
	`"locked":{"type":"boolean"},"version":{"type":"integer"},"editedBy":{"type":"string","enum":["ai","human"]},"editorName":{"type":"string"},` +
	`"humanEditedAt":` + dateTime + `,"createdAt":` + dateTime + `,"updatedAt":` + dateTime + `},"required":["kbId","path","title","content","version","editedBy"]}`

const kbPathProp = `{"type":"string","minLength":1,"maxLength":400}`

func (s *Service) kbPageSpecs() []contract.CapabilitySpec {
	kbIn := prop("kbId", uuidType)
	pathIn := prop("path", kbPathProp)
	get := querySpec("platform.kb.page.get", "阅读知识库页面",
		"读取知识库中的一页：Markdown 正文、引用的资料、最后编辑者与版本。被授权的员工都可以阅读。",
		kbIn+","+pathIn, kbPageSchema, s.kbPageGet, ex("阅读总览", `{"kbId":"`+exKBID+`","path":"index"}`, ""))
	get.Input = json.RawMessage(objSchema(kbIn+","+pathIn, "kbId", "path"))

	save := mutationSpec("platform.kb.page.save", "保存知识库页面",
		"知识库管理员新建或修改一页（人工编辑优先：之后 AI 整理时以人工内容为准）；baseVersion 为编辑开始时的版本，期间被修改会提示冲突。"+
			"newPath 改路径；locked=true 时 AI 整理不再修改这一页。",
		contract.RiskLow, false,
		kbIn+","+pathIn+","+prop("newPath", kbPathProp)+","+prop("title", `{"type":"string","maxLength":200}`)+","+
			prop("summary", `{"type":"string","maxLength":300}`)+","+prop("content", `{"type":"string","maxLength":100000}`)+","+
			prop("locked", `{"type":"boolean"}`)+","+prop("baseVersion", `{"type":"integer","minimum":0}`),
		kbPageSchema, []string{"kbId", "path", "content"}, s.kbPageSave,
		ex("修改总览", `{"kbId":"`+exKBID+`","path":"index","title":"总览","content":"# 总览\n\n本库收录产品与报价资料。"}`, ""))

	del := mutationSpec("platform.kb.page.delete", "删除知识库页面", "知识库管理员删除一页（含版本历史）；总览页不能删除。",
		contract.RiskMedium, true, kbIn+","+pathIn, outSchema(`"path":{"type":"string"},"deleted":{"type":"boolean"}`, "path", "deleted"),
		[]string{"kbId", "path"}, s.kbPageDelete,
		ex("删除页面", `{"kbId":"`+exKBID+`","path":"示例/待删除"}`, `{"path":"示例/待删除","deleted":true}`))

	verSchema := `{"type":"object","properties":{"version":{"type":"integer"},"path":{"type":"string"},"title":{"type":"string"},` +
		`"editedBy":{"type":"string","enum":["ai","human"]},"editorName":{"type":"string"},"compileId":` + uuidType + `,"note":{"type":"string"},` +
		`"chars":{"type":"integer"},"createdAt":` + dateTime + `},"required":["version","title","editedBy","createdAt"]}`
	versions := querySpec("platform.kb.page.versions", "页面版本历史",
		"列出一页的版本历史（新的在前）：版本号、编辑者（AI 整理或某位管理员）、说明；指定 version 时另外返回该版本的正文。只有知识库管理员可以查看。",
		kbIn+","+pathIn+","+prop("version", `{"type":"integer","minimum":1}`),
		outSchema(`"items":{"type":"array","items":`+verSchema+`},"content":{"type":"string"},"version":{}`, "items"),
		s.kbPageVersions, ex("版本历史", `{"kbId":"`+exKBID+`","path":"index"}`, ""))
	versions.Input = json.RawMessage(objSchema(kbIn+","+pathIn+","+prop("version", `{"type":"integer","minimum":1}`), "kbId", "path"))

	rollback := mutationSpec("platform.kb.page.rollback", "回滚页面", "知识库管理员把一页恢复到某个历史版本（以旧版本内容新建一个版本，记为人工编辑）。",
		contract.RiskLow, false, kbIn+","+pathIn+","+prop("version", `{"type":"integer","minimum":1}`), kbPageSchema,
		[]string{"kbId", "path", "version"}, s.kbPageRollback, ex("回滚到第 1 版", `{"kbId":"`+exKBID+`","path":"index","version":1}`, ""))

	hitSchema := `{"type":"object","properties":{"kbId":` + uuidType + `,"kbName":{"type":"string"},"path":{"type":"string"},"title":{"type":"string"},` +
		`"summary":{"type":"string"},"snippet":{"type":"string"}},"required":["kbId","path","title"]}`
	search := querySpec("platform.kb.search", "搜索知识库",
		"按关键词搜索调用者可以查看的知识库页面（指定 kbId 时只搜该库），返回页面标题、所在知识库与命中片段。",
		kbIn+","+prop("query", `{"type":"string","minLength":1,"maxLength":200}`)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":50}`),
		outSchema(`"items":{"type":"array","items":`+hitSchema+`}`, "items"), s.kbSearch, ex("搜索报价", `{"query":"报价"}`, ""))
	search.Input = json.RawMessage(objSchema(kbIn+","+prop("query", `{"type":"string","minLength":1,"maxLength":200}`)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":50}`), "query"))
	return []contract.CapabilitySpec{get, save, del, versions, rollback, search}
}

func (s *Service) kbPageGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID uuid.UUID `json:"kbId"`
		Path string    `json:"path"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	path, err := normalizeKBPath(in.Path)
	if err != nil {
		return nil, err
	}
	var p *kbPage
	err = s.kbRead(ctx, c, in.KBID, false, func(ctx context.Context, tx pgx.Tx, _ kbAccess) error {
		var err error
		p, err = loadKBPageTx(ctx, tx, in.KBID, path)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("页面")
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(p), nil
}

func (s *Service) kbPageSave(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID        uuid.UUID `json:"kbId"`
		Path        string    `json:"path"`
		NewPath     string    `json:"newPath"`
		Title       string    `json:"title"`
		Summary     *string   `json:"summary"`
		Content     string    `json:"content"`
		Locked      *bool     `json:"locked"`
		BaseVersion int       `json:"baseVersion"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	path, err := normalizeKBPath(in.Path)
	if err != nil {
		return nil, err
	}
	newPath := ""
	if strings.TrimSpace(in.NewPath) != "" {
		if newPath, err = normalizeKBPath(in.NewPath); err != nil {
			return nil, err
		}
	}
	uid := c.Principal.UserID
	return s.kbMutate(ctx, c, in.KBID, func(ctx context.Context, tx pgx.Tx, _ kbAccess) (*outcome, error) {
		r, err := s.writeKBPageTx(ctx, tx, kbPageWrite{KBID: in.KBID, Path: path, NewPath: newPath, Title: in.Title, Summary: in.Summary,
			Content: in.Content, Locked: in.Locked, Editor: kbEditorHuman, EditorID: &uid, BaseVersion: in.BaseVersion, Note: "人工编辑"})
		if err != nil {
			return nil, err
		}
		final := path
		if newPath != "" {
			final = newPath
		}
		if _, err := tx.Exec(ctx, kbQ("kb_touch"), in.KBID, s.d.Now()); err != nil {
			return nil, err
		}
		p, err := loadKBPageTx(ctx, tx, in.KBID, final)
		if err != nil {
			return nil, fmt.Errorf("读取页面: %w", err)
		}
		args, _ := json.Marshal(map[string]any{"kbId": in.KBID, "path": final, "version": r.Version, "chars": utf8.RuneCountInString(in.Content)})
		return &outcome{Value: p, Ident: map[string]any{"kbId": in.KBID, "path": final, "version": r.Version}, AuditArgs: args}, nil
	})
}

func (s *Service) kbPageDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID uuid.UUID `json:"kbId"`
		Path string    `json:"path"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	path, err := normalizeKBPath(in.Path)
	if err != nil {
		return nil, err
	}
	if path == KBIndexPath {
		return nil, validation("path", reasonInvalid, "总览页不能删除")
	}
	return s.kbMutate(ctx, c, in.KBID, func(ctx context.Context, tx pgx.Tx, _ kbAccess) (*outcome, error) {
		var id uuid.UUID
		var title string
		var locked, human bool
		err := tx.QueryRow(ctx, kbQ("kb_page_delete"), in.KBID, path).Scan(&id, &title, &locked, &human)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("页面")
		}
		if err != nil {
			return nil, fmt.Errorf("删除页面: %w", err)
		}
		return &outcome{Value: map[string]any{"path": path, "deleted": true}}, nil
	})
}

func (s *Service) kbPageVersions(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID    uuid.UUID `json:"kbId"`
		Path    string    `json:"path"`
		Version int       `json:"version"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	path, err := normalizeKBPath(in.Path)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	err = s.kbRead(ctx, c, in.KBID, true, func(ctx context.Context, tx pgx.Tx, _ kbAccess) error {
		p, err := loadKBPageTx(ctx, tx, in.KBID, path)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("页面")
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, kbQ("kb_page_versions"), p.id, 200)
		if err != nil {
			return fmt.Errorf("读取版本历史: %w", err)
		}
		items := []map[string]any{}
		for rows.Next() {
			var v int
			var vpath, title, kind, editor, note string
			var editorID, compileID *uuid.UUID
			var chars int
			var at time.Time
			if err := rows.Scan(&v, &vpath, &title, &kind, &editorID, &editor, &compileID, &note, &chars, &at); err != nil {
				rows.Close()
				return err
			}
			it := map[string]any{"version": v, "path": vpath, "title": title, "editedBy": kind, "note": note, "chars": chars, "createdAt": at}
			if kind == kbEditorHuman {
				it["editorName"] = editor
			}
			if compileID != nil {
				it["compileId"] = *compileID
			}
			items = append(items, it)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		out["items"] = items
		if in.Version > 0 {
			v, err := loadKBPageVersionTx(ctx, tx, p.id, in.Version)
			if err != nil {
				return err
			}
			out["content"] = v.Content
			out["version"] = map[string]any{"version": v.Version, "title": v.Title, "summary": v.Summary, "path": v.Path}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

type kbPageVersion struct {
	Version int
	Path    string
	Title   string
	Summary string
	Content string
	Sources []uuid.UUID
}

func loadKBPageVersionTx(ctx context.Context, tx pgx.Tx, pageID uuid.UUID, version int) (kbPageVersion, error) {
	var v kbPageVersion
	var kind, editor string
	var at time.Time
	err := tx.QueryRow(ctx, kbQ("kb_page_version_get"), pageID, version).Scan(&v.Version, &v.Path, &v.Title, &v.Summary, &v.Content, &v.Sources, &kind, &editor, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, notFound("版本")
	}
	return v, err
}

func (s *Service) kbPageRollback(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID    uuid.UUID `json:"kbId"`
		Path    string    `json:"path"`
		Version int       `json:"version"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	path, err := normalizeKBPath(in.Path)
	if err != nil {
		return nil, err
	}
	uid := c.Principal.UserID
	return s.kbMutate(ctx, c, in.KBID, func(ctx context.Context, tx pgx.Tx, _ kbAccess) (*outcome, error) {
		p, err := loadKBPageTx(ctx, tx, in.KBID, path)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("页面")
		}
		if err != nil {
			return nil, err
		}
		v, err := loadKBPageVersionTx(ctx, tx, p.id, in.Version)
		if err != nil {
			return nil, err
		}
		summary := v.Summary
		r, err := s.writeKBPageTx(ctx, tx, kbPageWrite{KBID: in.KBID, Path: path, Title: v.Title, Summary: &summary, Content: v.Content,
			Sources: v.Sources, Editor: kbEditorHuman, EditorID: &uid, Note: fmt.Sprintf("回滚到第 %d 版", in.Version)})
		if err != nil {
			return nil, err
		}
		np, err := loadKBPageTx(ctx, tx, in.KBID, path)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: np, Ident: map[string]any{"kbId": in.KBID, "path": path, "version": r.Version}}, nil
	})
}

func (s *Service) kbSearch(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		KBID  *uuid.UUID `json:"kbId"`
		Query string     `json:"query"`
		Limit int        `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 || in.Limit > 50 {
		in.Limit = 20
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	var hits []kbSearchHit
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		ids, err := s.kbReadableIDsTx(ctx, tx, c.Principal.UserID, admin, in.KBID)
		if err != nil {
			return err
		}
		hits, err = searchKBPagesTx(ctx, tx, ids, in.Query, in.Limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": hits}), nil
}

// kbReadableIDsTx 返回可检索的库：only 非空时只取该库（无权时 not_found）。
func (s *Service) kbReadableIDsTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, admin bool, only *uuid.UUID) ([]uuid.UUID, error) {
	if only != nil {
		if _, err := s.kbAccessTx(ctx, tx, *only, userID, admin); err != nil {
			return nil, err
		}
		return []uuid.UUID{*only}, nil
	}
	items, err := kbAccessibleTx(ctx, tx, userID, admin)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(items))
	for _, k := range items {
		ids = append(ids, k.ID)
	}
	return ids, nil
}
