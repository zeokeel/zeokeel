package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 企业知识库（第 22 章，ADR-355～358）：
//   - 平台管理员创建 / 删除知识库、指定库管理员；库管理员导入资料、触发整理、编辑页面、管理授权；
//   - 被授权的员工（个人 / 用户组 / 部门含下级 / 全员）只读浏览，其助理按需检索与阅读；
//   - 每次导入后台整理（kb_compile.go）：AI 读新资料 + 现有 wiki，整体更新页面（LLM Wiki）。
// 权限只在服务端按库校验（不做行级安全，ADR-027 内网不设防）。

const (
	KBIndexPath = "index" // 总览页（AI 每次整理时维护）

	kbRoleAdmin  = "admin"
	kbRoleReader = "reader"

	kbEditorAI    = "ai"
	kbEditorHuman = "human"

	kbNameMaxRunes    = 60
	kbDescMaxRunes    = 500
	kbPathMaxRunes    = 200
	kbSegmentMaxRunes = 80
	kbPathMaxDepth    = 6
	kbTitleMaxRunes   = 200
	kbSummaryMaxRunes = 300
	kbContentMaxRunes = 100000
	kbMaxGrants       = 200
	kbMaxAdmins       = 50
)

//go:embed kb.sql
var kbSQLText string

var kbSQL = parseNamedSQL(kbSQLText)

func kbQ(name string) string { return namedQ(kbSQL, "kb.sql", name) }

// normalizeKBPath 规范化页面路径：\ 视同 /，去掉空段与每段首尾空白；不允许 . / .. 段与控制字符；
// 每段 ≤ 80 字、总长 ≤ 200 字、最多 6 层。
func normalizeKBPath(raw string) (string, error) {
	raw = strings.ReplaceAll(raw, "\\", "/")
	var segs []string
	for seg := range strings.SplitSeq(raw, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return "", validation("path", reasonInvalid, "页面路径不能包含 . 或 ..")
		}
		for _, r := range seg {
			if unicode.IsControl(r) {
				return "", validation("path", reasonInvalid, "页面路径不能包含控制字符")
			}
		}
		if utf8.RuneCountInString(seg) > kbSegmentMaxRunes {
			return "", validation("path", reasonInvalid, "页面路径每一级不能超过 80 字")
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return "", validation("path", reasonRequired, "页面路径不能为空")
	}
	if len(segs) > kbPathMaxDepth {
		return "", validation("path", reasonInvalid, "页面路径最多 6 级")
	}
	p := strings.Join(segs, "/")
	if utf8.RuneCountInString(p) > kbPathMaxRunes {
		return "", validation("path", reasonInvalid, "页面路径不能超过 200 字")
	}
	return p, nil
}

// kbDefaultTitle 是页面没有标题时的默认标题：路径最后一段；总览页为「总览」。
func kbDefaultTitle(path string) string {
	if path == KBIndexPath {
		return "总览"
	}
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

// kbPageLink 是页面在员工界面的站内链接（助理回答中引用、对话里可点击打开）。
func kbPageLink(kbID uuid.UUID, path string) string {
	return "/assistant/knowledge/" + kbID.String() + "?page=" + url.QueryEscape(path)
}

// kbSnippet 取正文中包含查询词的一段（约 n 字）；没有命中时取开头。
func kbSnippet(content, query string, n int) string {
	flat := strings.Join(strings.Fields(content), " ")
	rs := []rune(flat)
	if len(rs) <= n {
		return flat
	}
	at := -1
	for _, term := range append([]string{strings.TrimSpace(query)}, agentMemoryTerms(query)...) {
		if term == "" {
			continue
		}
		if i := strings.Index(strings.ToLower(flat), strings.ToLower(term)); i >= 0 {
			at = utf8.RuneCountInString(flat[:i])
			break
		}
	}
	if at < 0 {
		return string(rs[:n]) + "…"
	}
	start := max(at-n/4, 0)
	end := min(start+n, len(rs))
	out := string(rs[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(rs) {
		out += "…"
	}
	return out
}

// kbPageBrief 是目录中的一页（不含正文）。
type kbPageBrief struct {
	Path        string    `json:"path"`
	Title       string    `json:"title"`
	Summary     string    `json:"summary"`
	EditedBy    string    `json:"editedBy"` // ai | human：最后编辑者
	HumanEdited bool      `json:"humanEdited"`
	Locked      bool      `json:"locked"`
	Version     int       `json:"version"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func loadKBPagesBriefTx(ctx context.Context, tx pgx.Tx, kbID uuid.UUID) ([]kbPageBrief, error) {
	rows, err := tx.Query(ctx, kbQ("kb_pages_brief"), kbID)
	if err != nil {
		return nil, fmt.Errorf("读取知识库目录: %w", err)
	}
	defer rows.Close()
	out := []kbPageBrief{}
	for rows.Next() {
		var p kbPageBrief
		if err := rows.Scan(&p.Path, &p.Title, &p.Summary, &p.EditedBy, &p.HumanEdited, &p.Locked, &p.Version, &p.UpdatedAt); err != nil {
			return nil, fmt.Errorf("读取知识库目录: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// kbTopSegments 返回顶层目录名（不含总览页）：顶层页面用标题，只有下级页面的目录用路径第一段。
func kbTopSegments(pages []kbPageBrief) []string {
	var out []string
	seen := map[string]bool{}
	titles := map[string]string{}
	for _, p := range pages {
		if !strings.Contains(p.Path, "/") && p.Title != "" {
			titles[p.Path] = p.Title
		}
	}
	for _, p := range pages {
		if p.Path == KBIndexPath {
			continue
		}
		top, _, _ := strings.Cut(p.Path, "/")
		if seen[top] {
			continue
		}
		seen[top] = true
		if t := titles[top]; t != "" {
			out = append(out, t)
		} else {
			out = append(out, top)
		}
	}
	return out
}

// ---- 访问判定 ----

// kbAccess 是调用者在某库中的身份。
type kbAccess struct {
	Role          string // admin | reader | ""
	PlatformAdmin bool
}

func (a kbAccess) canRead() bool   { return a.Role != "" }
func (a kbAccess) canManage() bool { return a.Role == kbRoleAdmin }

// kbAccessTx 读取调用者在库中的身份；库不存在时返回 not_found，无权时也返回 not_found（不暴露库是否存在）。
func (s *Service) kbAccessTx(ctx context.Context, tx pgx.Tx, kbID, userID uuid.UUID, platformAdmin bool) (kbAccess, error) {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.kb WHERE id = $1)`, kbID).Scan(&exists); err != nil {
		return kbAccess{}, fmt.Errorf("读取知识库: %w", err)
	}
	if !exists {
		return kbAccess{}, notFound("知识库")
	}
	if platformAdmin {
		return kbAccess{Role: kbRoleAdmin, PlatformAdmin: true}, nil
	}
	var role string
	if err := tx.QueryRow(ctx, kbQ("kb_role"), kbID, userID).Scan(&role); err != nil {
		return kbAccess{}, fmt.Errorf("判断知识库权限: %w", err)
	}
	if role == "" {
		return kbAccess{}, notFound("知识库")
	}
	return kbAccess{Role: role}, nil
}

// kbAccessForBotTx 是按机器人主体判定的入口（第 23 章 6.2，ADR-393）：只看 subject_type = 'bot' 的授权，
// 与提问人是谁无关；机器人只能只读（reader）。库不存在或未绑定时返回 not_found。
func kbAccessForBotTx(ctx context.Context, tx pgx.Tx, kbID, botID uuid.UUID) (kbAccess, error) {
	var ok bool
	if err := tx.QueryRow(ctx, kbQ("kb_bot_role"), kbID, botID).Scan(&ok); err != nil {
		return kbAccess{}, fmt.Errorf("判断机器人的知识库权限: %w", err)
	}
	if !ok {
		return kbAccess{}, notFound("知识库")
	}
	return kbAccess{Role: kbRoleReader}, nil
}

// kbAccessibleForBotTx 返回机器人可查阅的库（列表项形态，供检索工具按名称解析）。
func kbAccessibleForBotTx(ctx context.Context, tx pgx.Tx, botID uuid.UUID) ([]kbItem, error) {
	refs, err := loadBotKBsTx(ctx, tx, botID)
	if err != nil {
		return nil, err
	}
	out := make([]kbItem, 0, len(refs))
	for _, r := range refs {
		out = append(out, kbItem{ID: r.ID, Name: r.Name, Description: r.Description, Role: kbRoleReader, Pages: r.Pages})
	}
	return out, nil
}

func kbForbiddenManage() error {
	return contract.Errorf(contract.CodeForbidden, "只有这个知识库的管理员可以执行此操作")
}

func kbForbiddenPlatform() error {
	return contract.Errorf(contract.CodeForbidden, "只有平台管理员可以创建、删除知识库或指定知识库管理员")
}

// kbReadTx 在只读事务中校验可读并执行 fn。
func (s *Service) kbRead(ctx context.Context, c *contract.Call, kbID uuid.UUID, manage bool, fn func(ctx context.Context, tx pgx.Tx, a kbAccess) error) error {
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return err
	}
	return s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		a, err := s.kbAccessTx(ctx, tx, kbID, c.Principal.UserID, admin)
		if err != nil {
			return err
		}
		if manage && !a.canManage() {
			return kbForbiddenManage()
		}
		return fn(ctx, tx, a)
	})
}

// kbMutate 在写事务中校验库管理权并执行 fn（审计、幂等同其他平台写能力）。
func (s *Service) kbMutate(ctx context.Context, c *contract.Call, kbID uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, a kbAccess) (*outcome, error)) (*contract.Result, error) {
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		a, err := s.kbAccessTx(ctx, tx, kbID, c.Principal.UserID, admin)
		if err != nil {
			return nil, err
		}
		if !a.canManage() {
			return nil, kbForbiddenManage()
		}
		return fn(ctx, tx, a)
	})
}

// ---- 知识库本身 ----

type kbItem struct {
	ID            uuid.UUID `json:"id"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	Icon          string    `json:"icon"`
	Role          string    `json:"role"`
	Pages         int       `json:"pages"`
	Sources       int       `json:"sources"`
	CompileStatus string    `json:"compileStatus"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// kbAccessibleTx 返回用户可读的库（平台管理员为全部）。
func kbAccessibleTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, platformAdmin bool) ([]kbItem, error) {
	rows, err := tx.Query(ctx, kbQ("kb_accessible"), userID, platformAdmin)
	if err != nil {
		return nil, fmt.Errorf("读取知识库: %w", err)
	}
	defer rows.Close()
	out := []kbItem{}
	for rows.Next() {
		var k kbItem
		if err := rows.Scan(&k.ID, &k.Name, &k.Description, &k.Icon, &k.CreatedAt, &k.UpdatedAt, &k.Role, &k.Pages, &k.Sources, &k.CompileStatus); err != nil {
			return nil, fmt.Errorf("读取知识库: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func normalizeKBMeta(name, desc, icon string) (string, string, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", "", validation("name", reasonRequired, "知识库名称不能为空")
	}
	if utf8.RuneCountInString(name) > kbNameMaxRunes {
		return "", "", "", validation("name", reasonInvalid, "知识库名称不能超过 60 字")
	}
	desc = strings.TrimSpace(desc)
	if utf8.RuneCountInString(desc) > kbDescMaxRunes {
		return "", "", "", validation("description", reasonInvalid, "简介不能超过 500 字")
	}
	icon = strings.TrimSpace(icon)
	if utf8.RuneCountInString(icon) > 32 {
		return "", "", "", validation("icon", reasonInvalid, "图标不合法")
	}
	return name, desc, icon, nil
}

type kbPerson struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type kbGrant struct {
	Type string     `json:"type"` // user | group | department | all
	ID   *uuid.UUID `json:"id,omitempty"`
	Name string     `json:"name,omitempty"`
}

func loadKBAdminsTx(ctx context.Context, tx pgx.Tx, kbID uuid.UUID) ([]kbPerson, error) {
	rows, err := tx.Query(ctx, kbQ("kb_admins"), kbID)
	if err != nil {
		return nil, fmt.Errorf("读取知识库管理员: %w", err)
	}
	defer rows.Close()
	out := []kbPerson{}
	for rows.Next() {
		var p kbPerson
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func loadKBGrantsTx(ctx context.Context, tx pgx.Tx, kbID uuid.UUID) ([]kbGrant, error) {
	rows, err := tx.Query(ctx, kbQ("kb_grants"), kbID)
	if err != nil {
		return nil, fmt.Errorf("读取知识库授权: %w", err)
	}
	defer rows.Close()
	out := []kbGrant{}
	for rows.Next() {
		var g kbGrant
		if err := rows.Scan(&g.Type, &g.ID, &g.Name); err != nil {
			return nil, err
		}
		if g.Type == "all" {
			g.Name = "全体员工"
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// kbBotRef 是绑定了某库的企业机器人（知识库管理员只读查看，绑定在「企业机器人」中管理，ADR-393）。
type kbBotRef struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Enabled  bool      `json:"enabled"`
	Audience string    `json:"audience"`
}

func loadKBBotsTx(ctx context.Context, tx pgx.Tx, kbID uuid.UUID) ([]kbBotRef, error) {
	rows, err := tx.Query(ctx, kbQ("kb_bots"), kbID)
	if err != nil {
		return nil, fmt.Errorf("读取绑定的机器人: %w", err)
	}
	defer rows.Close()
	out := []kbBotRef{}
	for rows.Next() {
		var b kbBotRef
		if err := rows.Scan(&b.ID, &b.Name, &b.Enabled, &b.Audience); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ---- 能力 ----

const (
	exKBID       = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c6a01"
	exKBDeleteID = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c6a02"
	exKBSourceID = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c6b01"
	// 删除示例用另一份资料：契约测试按能力 ID 字母序执行，source.delete 先于 source.get
	exKBSourceDelID = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c6b02"
	exKBCompile     = "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c6c01"
)

const kbItemSchema = `{"type":"object","properties":{"id":` + uuidType + `,"name":{"type":"string"},"description":{"type":"string"},"icon":{"type":"string"},` +
	`"role":{"type":"string","enum":["admin","reader"]},"pages":{"type":"integer"},"sources":{"type":"integer"},` +
	`"compileStatus":{"type":"string","enum":["","queued","running","done","failed"]},"createdAt":` + dateTime + `,"updatedAt":` + dateTime + `},` +
	`"required":["id","name","role","pages"]}`

const kbPersonSchema = `{"type":"object","properties":{"id":` + uuidType + `,"name":{"type":"string"}},"required":["id"]}`
const kbGrantSchema = `{"type":"object","properties":{"type":{"type":"string","enum":["user","group","department","all"]},"id":` + uuidType + `,"name":{"type":"string"}},"required":["type"]}`
const kbPageBriefSchema = `{"type":"object","properties":{"path":{"type":"string"},"title":{"type":"string"},"summary":{"type":"string"},` +
	`"editedBy":{"type":"string","enum":["ai","human"]},"humanEdited":{"type":"boolean"},"locked":{"type":"boolean"},"version":{"type":"integer"},"updatedAt":` + dateTime + `},` +
	`"required":["path","title"]}`

func kbUIOnly(sp contract.CapabilitySpec) contract.CapabilitySpec {
	uiOnly(&sp)
	if sp.Kind == contract.KindMutation {
		sp.Scopes = []string{"platform:write"}
	}
	return sp
}

func (s *Service) kbSpecs() []contract.CapabilitySpec {
	kbIn := prop("id", uuidType)
	list := querySpec("platform.kb.list", "我的知识库",
		"列出调用者可以查看的知识库（平台管理员看到全部）：名称、简介、页数、资料数、最近一次整理状态与调用者的身份（admin 可管理 / reader 只读）。",
		"", outSchema(`"items":{"type":"array","items":`+kbItemSchema+`},"canCreate":{"type":"boolean"}`, "items", "canCreate"),
		s.kbList, ex("我的知识库", `{}`, ""))
	get := querySpec("platform.kb.get", "知识库详情",
		"读取一个知识库：基本信息、全部页面目录（路径、标题、摘要）、调用者身份；库管理员另外看到管理员名单、授权与最近一次整理。",
		kbIn, outSchema(`"kb":`+kbItemSchema+`,"pages":{"type":"array","items":`+kbPageBriefSchema+`},"admins":{"type":"array","items":`+kbPersonSchema+`},`+
			`"grants":{"type":"array","items":`+kbGrantSchema+`},"bots":{"type":"array"},"lastCompile":{}`, "kb", "pages"),
		s.kbGet, ex("查看知识库", `{"id":"`+exKBID+`"}`, ""))
	get.Input = json.RawMessage(objSchema(kbIn, "id"))

	metaProps := prop("name", `{"type":"string","minLength":1,"maxLength":60}`) + "," + prop("description", `{"type":"string","maxLength":500}`) + "," +
		prop("icon", `{"type":"string","maxLength":32}`)
	create := mutationSpec("platform.kb.create", "新建知识库",
		"平台管理员新建一个知识库（名称不可重复）。新建后指定知识库管理员、导入资料、设置哪些员工可以查看。",
		contract.RiskLow, false, metaProps+","+prop("adminIds", `{"type":"array","maxItems":50,"items":`+uuidType+`}`), kbItemSchema, []string{"name"}, s.kbCreate,
		ex("新建销售手册", `{"name":"示例：产品手册","description":"产品功能与报价"}`, ""))
	update := mutationSpec("platform.kb.update", "修改知识库信息", "知识库管理员修改名称、简介或图标。",
		contract.RiskLow, false, kbIn+","+metaProps, kbItemSchema, []string{"id"}, s.kbUpdate,
		ex("修改简介", `{"id":"`+exKBID+`","description":"报价、折扣与合同流程"}`, ""))
	del := mutationSpec("platform.kb.delete", "删除知识库",
		"平台管理员删除一个知识库及其全部页面、资料与授权（不可恢复）；员工的助理随即不能再查阅。",
		contract.RiskMedium, true, kbIn, outSchema(`"id":`+uuidType+`,"deleted":{"type":"boolean"}`, "id", "deleted"), []string{"id"}, s.kbDelete,
		ex("删除知识库", `{"id":"`+exKBDeleteID+`"}`, `{"id":"`+exKBDeleteID+`","deleted":true}`))
	admins := mutationSpec("platform.kb.admins.set", "指定知识库管理员",
		"平台管理员设置一个知识库的管理员名单（整体替换）；知识库管理员可以导入资料、整理、编辑页面与管理授权。",
		contract.RiskLow, false, kbIn+","+prop("userIds", `{"type":"array","maxItems":50,"items":`+uuidType+`}`),
		outSchema(`"admins":{"type":"array","items":`+kbPersonSchema+`}`, "admins"), []string{"id", "userIds"}, s.kbAdminsSet,
		ex("指定管理员", `{"id":"`+exKBID+`","userIds":["`+exUserZhang+`"]}`, ""))
	grants := mutationSpec("platform.kb.grants.set", "设置谁可以查看",
		"知识库管理员设置只读授权（整体替换）：员工个人、用户组、部门（含下级部门）或全体员工。被授权的员工可以浏览，其助理可以查阅。",
		contract.RiskLow, false, kbIn+","+prop("grants", `{"type":"array","maxItems":200,"items":{"type":"object","properties":{"type":{"type":"string","enum":["user","group","department","all"]},"id":`+uuidType+`},"required":["type"],"additionalProperties":false}}`),
		outSchema(`"grants":{"type":"array","items":`+kbGrantSchema+`}`, "grants"), []string{"id", "grants"}, s.kbGrantsSet,
		ex("授权销售部", `{"id":"`+exKBID+`","grants":[{"type":"department","id":"`+exDeptSales+`"},{"type":"user","id":"`+exUserWang+`"}]}`, ""))

	out := []contract.CapabilitySpec{list, get, create, update, del, admins, grants}
	out = append(out, s.kbPageSpecs()...)
	out = append(out, s.kbSourceSpecs()...)
	out = append(out, s.kbCompileSpecs()...)
	for i := range out {
		out[i] = kbUIOnly(out[i])
	}
	return out
}

func (s *Service) kbList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	var items []kbItem
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		items, err = kbAccessibleTx(ctx, tx, c.Principal.UserID, admin)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items, "canCreate": admin}), nil
}

func (s *Service) kbGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	out := map[string]any{}
	err := s.kbRead(ctx, c, in.ID, false, func(ctx context.Context, tx pgx.Tx, a kbAccess) error {
		k, err := s.kbItemTx(ctx, tx, in.ID, c.Principal.UserID, a)
		if err != nil {
			return err
		}
		out["kb"] = k
		pages, err := loadKBPagesBriefTx(ctx, tx, in.ID)
		if err != nil {
			return err
		}
		out["pages"] = pages
		if !a.canManage() {
			return nil
		}
		if out["admins"], err = loadKBAdminsTx(ctx, tx, in.ID); err != nil {
			return err
		}
		if out["grants"], err = loadKBGrantsTx(ctx, tx, in.ID); err != nil {
			return err
		}
		if out["bots"], err = loadKBBotsTx(ctx, tx, in.ID); err != nil {
			return err
		}
		cs, err := loadKBCompilesTx(ctx, tx, in.ID, 1)
		if err != nil {
			return err
		}
		if len(cs) > 0 {
			out["lastCompile"] = cs[0]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

// kbItemTx 读取一个库的列表项（含调用者身份）。
func (s *Service) kbItemTx(ctx context.Context, tx pgx.Tx, kbID, userID uuid.UUID, a kbAccess) (kbItem, error) {
	items, err := kbAccessibleTx(ctx, tx, userID, a.PlatformAdmin || a.canManage())
	if err != nil {
		return kbItem{}, err
	}
	for _, k := range items {
		if k.ID == kbID {
			k.Role = a.Role
			return k, nil
		}
	}
	return kbItem{}, notFound("知识库")
}

func (s *Service) kbCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name        string      `json:"name"`
		Description string      `json:"description"`
		Icon        string      `json:"icon"`
		AdminIDs    []uuid.UUID `json:"adminIds"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	name, desc, icon, err := normalizeKBMeta(in.Name, in.Description, in.Icon)
	if err != nil {
		return nil, err
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	if !admin {
		return nil, kbForbiddenPlatform()
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		id, now := s.d.NewID(), s.d.Now()
		if _, err := tx.Exec(ctx, kbQ("kb_insert"), id, name, desc, icon, c.Principal.UserID, now); err != nil {
			if isUniqueViolation(err) {
				return nil, validation("name", reasonDuplicate, "已有同名的知识库")
			}
			return nil, fmt.Errorf("新建知识库: %w", err)
		}
		// 建库人自动成为该库的库管理员（ADR-366）：平台管理员身份被收回后仍能管理自己建的库，助理也能查阅。
		adminIDs := append([]uuid.UUID{c.Principal.UserID}, in.AdminIDs...)
		if _, err := tx.Exec(ctx, kbQ("kb_admin_insert"), id, adminIDs, now); err != nil {
			return nil, fmt.Errorf("设置知识库管理员: %w", err)
		}
		k := kbItem{ID: id, Name: name, Description: desc, Icon: icon, Role: kbRoleAdmin, CreatedAt: now, UpdatedAt: now}
		return &outcome{Value: k, Ident: map[string]any{"id": id}}, nil
	})
}

func (s *Service) kbUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID          uuid.UUID `json:"id"`
		Name        *string   `json:"name"`
		Description *string   `json:"description"`
		Icon        *string   `json:"icon"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.kbMutate(ctx, c, in.ID, func(ctx context.Context, tx pgx.Tx, a kbAccess) (*outcome, error) {
		var cur kbItem
		if err := tx.QueryRow(ctx, kbQ("kb_get"), in.ID).Scan(&cur.ID, &cur.Name, &cur.Description, &cur.Icon, &cur.CreatedAt, &cur.UpdatedAt); err != nil {
			return nil, fmt.Errorf("读取知识库: %w", err)
		}
		name, desc, icon := cur.Name, cur.Description, cur.Icon
		if in.Name != nil {
			name = *in.Name
		}
		if in.Description != nil {
			desc = *in.Description
		}
		if in.Icon != nil {
			icon = *in.Icon
		}
		name, desc, icon, err := normalizeKBMeta(name, desc, icon)
		if err != nil {
			return nil, err
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, kbQ("kb_update"), in.ID, name, desc, icon, now); err != nil {
			if isUniqueViolation(err) {
				return nil, validation("name", reasonDuplicate, "已有同名的知识库")
			}
			return nil, fmt.Errorf("修改知识库: %w", err)
		}
		k, err := s.kbItemTx(ctx, tx, in.ID, c.Principal.UserID, a)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: k, Ident: map[string]any{"id": in.ID}}, nil
	})
}

func (s *Service) kbDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	if !admin {
		return nil, kbForbiddenPlatform()
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var name string
		err := tx.QueryRow(ctx, kbQ("kb_delete"), in.ID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("知识库")
		}
		if err != nil {
			return nil, fmt.Errorf("删除知识库: %w", err)
		}
		args, _ := json.Marshal(map[string]any{"id": in.ID, "name": name})
		return &outcome{Value: map[string]any{"id": in.ID, "deleted": true}, AuditArgs: args}, nil
	})
}

func (s *Service) kbAdminsSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID      uuid.UUID   `json:"id"`
		UserIDs []uuid.UUID `json:"userIds"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if len(in.UserIDs) > kbMaxAdmins {
		return nil, validation("userIds", reasonInvalid, "知识库管理员最多 50 人")
	}
	admin, err := s.isPlatformAdmin(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	if !admin {
		return nil, kbForbiddenPlatform()
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, err := s.kbAccessTx(ctx, tx, in.ID, c.Principal.UserID, true); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, kbQ("kb_admins_clear"), in.ID); err != nil {
			return nil, fmt.Errorf("设置知识库管理员: %w", err)
		}
		if _, err := tx.Exec(ctx, kbQ("kb_admin_insert"), in.ID, in.UserIDs, s.d.Now()); err != nil {
			return nil, fmt.Errorf("设置知识库管理员: %w", err)
		}
		admins, err := loadKBAdminsTx(ctx, tx, in.ID)
		if err != nil {
			return nil, err
		}
		if len(admins) != len(uniqueUUIDs(in.UserIDs)) {
			return nil, validation("userIds", reasonNotFound, "有的员工不存在")
		}
		return &outcome{Value: map[string]any{"admins": admins}, Ident: map[string]any{"id": in.ID}}, nil
	})
}

func uniqueUUIDs(ids []uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	var out []uuid.UUID
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (s *Service) kbGrantsSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID     uuid.UUID `json:"id"`
		Grants []struct {
			Type string     `json:"type"`
			ID   *uuid.UUID `json:"id"`
		} `json:"grants"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if len(in.Grants) > kbMaxGrants {
		return nil, validation("grants", reasonInvalid, "授权最多 200 条")
	}
	for _, g := range in.Grants {
		if (g.Type == "all") != (g.ID == nil) {
			return nil, validation("grants", reasonInvalid, "授权给全体员工时不填 id，授权给员工、用户组或部门时必须填 id")
		}
	}
	return s.kbMutate(ctx, c, in.ID, func(ctx context.Context, tx pgx.Tx, a kbAccess) (*outcome, error) {
		if _, err := tx.Exec(ctx, kbQ("kb_grants_clear"), in.ID); err != nil {
			return nil, fmt.Errorf("设置知识库授权: %w", err)
		}
		now := s.d.Now()
		for _, g := range in.Grants {
			if g.ID != nil {
				var ok bool
				if err := tx.QueryRow(ctx, kbQ("kb_subject_exists"), g.Type, *g.ID).Scan(&ok); err != nil {
					return nil, fmt.Errorf("校验授权对象: %w", err)
				}
				if !ok {
					return nil, validation("grants", reasonNotFound, "授权的员工、用户组或部门不存在")
				}
			}
			if _, err := tx.Exec(ctx, kbQ("kb_grant_insert"), in.ID, g.Type, g.ID, now); err != nil {
				return nil, fmt.Errorf("设置知识库授权: %w", err)
			}
		}
		grants, err := loadKBGrantsTx(ctx, tx, in.ID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"grants": grants}, Ident: map[string]any{"id": in.ID}}, nil
	})
}
