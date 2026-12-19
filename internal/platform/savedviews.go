package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

// 保存的视图（第 12.9 节）：<app>.view.save / <app>.view.delete（仅界面，第 10.4.2 节、第 10.12 节）
// 与随 <app>.ui.manifest 返回的本人列表（List）。数据在 app_<key>_sys.saved_view，以 zeokeel_app_<key>_rw
// 读写，RLS 按 zeokeel.user_id 只暴露本人的行。

// 第 12.9 节的约束。
const (
	MaxSavedViewsPerObject = 50
	MaxSavedViewSpecBytes  = 16 * 1024
	maxSavedViewPageSize   = 200
	maxFilterDepth         = 5
	maxFilterConditions    = 50
)

// cacheUIManifest 是保存的视图变化时 cache_invalidate 的缓存名，key 为 "<app>:<用户 ID>"（第 4.3 节）。
const cacheUIManifest = "ui_manifest"

// savedViewSystemColumns 是可按名引用的系统列（第 5.5 节、第 4.7 节）：没有稳定 ID，保留原名。
// bounded: 只读常量表，初始化后不再写入。
var savedViewSystemColumns = map[string]bool{
	"id": true, "created_at": true, "created_by": true, "updated_at": true, "updated_by": true,
	"owner_id": true, "row_version": true, "deleted_at": true, "deleted_by": true,
}

var apiNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// ViewObject 是保存的视图引用的对象在当前快照、当前用户下的信息。
type ViewObject struct {
	ID       string            // 对象稳定 ID（obj_…）
	Name     string            // 对象 api_name
	Readable bool              // 当前用户对该对象有授予 read 的条目（第 8.11 节）
	Views    map[string]string // 该对象上 View 的 api_name → 稳定 ID（viw_…）
	Fields   map[string]bool   // 当前用户可读字段的稳定 ID（fld_…）
	Refs     map[string]bool   // Fields 中 ref 类型字段的稳定 ID（允许 "<ref>.<目标字段>"）
}

// ViewCatalog 按 api_name 或稳定 ID 查找对象（不存在时返回 nil）。由 cmd/zeokeel 以调用绑定的应用快照与
// authz 的字段读规则实现（platform 与 authz、data 同层，不能 import）。
type ViewCatalog interface {
	ViewObject(ctx context.Context, p *contract.Principal, app, ref string) (*ViewObject, error)
}

// SavedViewsOptions 配置 SavedViews。
type SavedViewsOptions struct {
	DB      store.Beginner // runtime 连接池
	Catalog ViewCatalog
	Now     func() time.Time
	NewID   func() uuid.UUID
}

// SavedViews 提供 <app>.view.* 能力与 manifest 的保存的视图列表。
type SavedViews struct {
	o SavedViewsOptions
}

// NewSavedViews 创建 SavedViews。
func NewSavedViews(o SavedViewsOptions) *SavedViews {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.NewID == nil {
		o.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	return &SavedViews{o: o}
}

//go:embed savedviews.sql
var savedViewsSQLText string

var savedViewsSQL = parseNamedSQL(savedViewsSQLText)

// parseNamedSQL 解析 "-- name: xxx" 分段的 SQL 文件（忽略整行注释，保留末尾分号）。
func parseNamedSQL(src string) map[string]string {
	return sqlfile.ParseWith(src, sqlfile.Options{StripComments: true})
}

// namedQ 返回 parseNamedSQL 结果中的语句；缺少时 panic（属于编程错误，由测试覆盖）。
func namedQ(m map[string]string, file, name string) string {
	s, ok := m[name]
	if !ok {
		panic(file + " 缺少 " + name)
	}
	return s
}

func svSQL(name string, n store.AppNames) string {
	s, ok := savedViewsSQL[name]
	if !ok {
		panic("savedviews.sql 缺少 " + name)
	}
	return strings.ReplaceAll(s, "{{sys}}", pgx.Identifier{n.SysSchema}.Sanitize())
}

// SavedViewItem 是随 <app>.ui.manifest 返回的一个保存的视图（与前端 renderer/src/savedViews.ts 的 SavedView 一致）。
type SavedViewItem struct {
	ID        uuid.UUID       `json:"id"`
	Object    string          `json:"object"`   // 对象 api_name
	BaseView  *string         `json:"baseView"` // View api_name；null 表示对象默认列表
	Name      string          `json:"name"`
	Spec      json.RawMessage `json:"spec"` // 字段为稳定 ID
	IsDefault bool            `json:"isDefault"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

// 示例中的保存的视图 ID。
const exSavedView = "0193a5c0-0000-7000-8000-000000000901"

// Specs 返回应用 app 的 view.save / view.delete（第 10.4.2 节：mutation，hidden，仅界面）。
// app 为应用引用：能力 ID 与 App 按应用 key，处理函数按引用访问对应环境（第 6.20.3 节）。
func (v *SavedViews) Specs(app string) []contract.CapabilitySpec {
	key, _ := store.SplitAppRef(app)
	specS := `{"type":"object","description":"字段一律为稳定 ID（fld_…；系统列用原名；ref 路径为 <ref 字段稳定 ID>.<目标字段名>），序列化后 ≤ 16 KB",` +
		`"properties":{"filter":{"type":"object","description":"结构同第 7.2.1 节"},` +
		`"sort":{"type":"array","maxItems":10,"items":{"type":"object","properties":{"field":{"type":"string","minLength":1,"maxLength":200},"desc":{"type":"boolean"}},"required":["field"],"additionalProperties":false}},` +
		`"columns":{"type":"array","maxItems":200,"items":{"type":"object","properties":{"field":{"type":"string","minLength":1,"maxLength":200},"width":{"type":"integer","minimum":20,"maximum":2000}},"required":["field"],"additionalProperties":false}},` +
		`"pageSize":{"type":"integer","minimum":1,"maximum":200}},"additionalProperties":false}`
	idOut := outSchema(`"id":{"type":"string","format":"uuid"}`, "id")
	mk := func(verb, title, desc, props string, required []string, h handlerFunc, exs ...contract.Example) contract.CapabilitySpec {
		sp := contract.CapabilitySpec{
			ID: key + ".view." + verb, Scope: contract.ScopeApp, App: key, Kind: contract.KindMutation, Verb: contract.VerbOther,
			Title: title, Description: desc, Input: json.RawMessage(objSchemaIdem(true, props, required...)), Output: json.RawMessage(idOut),
			Examples: exs, Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Idempotent: true, Audit: contract.AuditMutation,
			Annotations: contract.Annotations{Destructive: verb == "delete"}, Source: contract.SourceStatic, Handler: h,
		}
		uiOnly(&sp)
		return sp
	}
	save := mk("save", "保存视图",
		"保存本人在表格上的筛选、排序与列设置：给出 id 时覆盖该视图，否则新建。isDefault 为 true 时成为该对象的默认视图（取消原默认）。每个对象最多 50 个。",
		prop("id", uuidType)+","+prop("object", `{"type":"string","minLength":1,"maxLength":64}`)+","+
			prop("baseView", `{"type":"string","minLength":1,"maxLength":64}`)+","+
			prop("name", `{"type":"string","minLength":1,"maxLength":64}`)+","+prop("spec", specS)+","+prop("isDefault", `{"type":"boolean"}`),
		[]string{"object", "name", "spec"},
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return v.save(ctx, app, c) },
		ex("保存大额商机视图", `{"object":"opportunity","name":"大额商机","isDefault":true,"spec":{"filter":{"field":"fld_amount","op":"gt","value":100000},`+
			`"sort":[{"field":"updated_at","desc":true}],"columns":[{"field":"fld_name","width":240},{"field":"fld_amount"}],"pageSize":50}}`, ""),
		ex("改名", `{"id":"`+exSavedView+`","object":"opportunity","name":"我的商机","spec":{}}`, `{"id":"`+exSavedView+`"}`))
	del := mk("delete", "删除保存的视图", "删除本人的一个保存的视图。",
		prop("id", uuidType), []string{"id"},
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return v.delete(ctx, app, c) },
		ex("删除视图", `{"id":"`+exSavedView+`"}`, `{"id":"`+exSavedView+`"}`))
	return []contract.CapabilitySpec{save, del}
}

func viewSession(c *contract.Call) store.Session {
	return store.Session{UserID: c.Principal.UserID.String(), RoleIDs: []string{}, DeptIDs: []string{}, RequestID: c.RequestID}
}

func (v *SavedViews) catalog() (ViewCatalog, error) {
	if v.o.Catalog == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "应用快照未加载")
	}
	return v.o.Catalog, nil
}

type savedViewArgs struct {
	ID        *uuid.UUID      `json:"id"`
	Object    string          `json:"object"`
	BaseView  string          `json:"baseView"`
	Name      string          `json:"name"`
	Spec      json.RawMessage `json:"spec"`
	IsDefault *bool           `json:"isDefault"`
}

func specInvalid(msg string) error { return validation("spec", reasonInvalid, msg) }

// checkSpecField 校验 spec 中的字段引用：系统列（原名，不带路径）；当前用户可读字段的稳定 ID；
// "<ref 字段稳定 ID>.<目标字段名>"（只允许一层，目标字段由查询编译器在执行时校验）。
func checkSpecField(o *ViewObject, field string) error {
	head, rest, hasPath := strings.Cut(field, ".")
	switch {
	case savedViewSystemColumns[head]:
		if hasPath {
			return specInvalid("系统列 " + head + " 不能带路径")
		}
	case !o.Fields[head]:
		return specInvalid("字段 " + head + " 不存在或不可读（spec 中字段须为稳定 ID）")
	case hasPath && (!o.Refs[head] || !apiNameRE.MatchString(rest)):
		return specInvalid("字段路径 " + field + " 无效：只允许 <ref 字段>.<目标字段>（一层）")
	}
	return nil
}

// checkFilter 校验过滤树（第 7.2.1 节：深度 ≤ 5、条件 ≤ 50）。
func checkFilter(o *ViewObject, node any, depth int, conds *int) error {
	if depth > maxFilterDepth {
		return specInvalid("过滤嵌套超过 5 层")
	}
	m, ok := node.(map[string]any)
	if !ok {
		return specInvalid("过滤节点必须是对象")
	}
	if f, ok := m["field"]; ok {
		name, ok := f.(string)
		op, opOK := m["op"].(string)
		if !ok || !opOK || op == "" || len(m) > 3 {
			return specInvalid("过滤条件必须是 {field, op, value}")
		}
		if *conds++; *conds > maxFilterConditions {
			return specInvalid("过滤条件超过 50 个")
		}
		return checkSpecField(o, name)
	}
	if len(m) != 1 {
		return specInvalid("过滤组合节点必须是 {and}、{or} 或 {not}")
	}
	for k, x := range m {
		switch k {
		case "and", "or":
			list, ok := x.([]any)
			if !ok || len(list) == 0 {
				return specInvalid(k + " 必须是非空数组")
			}
			for _, c := range list {
				if err := checkFilter(o, c, depth+1, conds); err != nil {
					return err
				}
			}
		case "not":
			return checkFilter(o, x, depth+1, conds)
		default:
			return specInvalid("未知的过滤节点 " + k)
		}
	}
	return nil
}

func checkSavedViewSpec(o *ViewObject, raw json.RawMessage) error {
	if len(raw) > MaxSavedViewSpecBytes {
		return specInvalid("spec 超过 16 KB")
	}
	var s struct {
		Filter any `json:"filter"`
		Sort   []struct {
			Field string `json:"field"`
		} `json:"sort"`
		Columns []struct {
			Field string `json:"field"`
		} `json:"columns"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return specInvalid("spec 结构无效")
	}
	if s.Filter != nil {
		conds := 0
		if err := checkFilter(o, s.Filter, 1, &conds); err != nil {
			return err
		}
	}
	for _, x := range s.Sort {
		if err := checkSpecField(o, x.Field); err != nil {
			return err
		}
	}
	for _, x := range s.Columns {
		if err := checkSpecField(o, x.Field); err != nil {
			return err
		}
	}
	return nil
}

// resolveObject 解析并授权对象（本人；对象有授予 read 的条目，第 8.11 节）。
func (v *SavedViews) resolveObject(ctx context.Context, c *contract.Call, app, ref string) (*ViewObject, error) {
	cat, err := v.catalog()
	if err != nil {
		return nil, err
	}
	o, err := cat.ViewObject(ctx, c.Principal, app, ref)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, nil
	}
	if !o.Readable {
		return nil, contract.Errorf(contract.CodeForbidden, "无权读取对象 %s", o.Name)
	}
	return o, nil
}

func (v *SavedViews) save(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	var in savedViewArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	o, err := v.resolveObject(ctx, c, app, in.Object)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, validation("object", reasonNotFound, "对象 "+in.Object+" 不存在")
	}
	var baseView *string
	if in.BaseView != "" {
		id, ok := o.Views[in.BaseView]
		if !ok {
			return nil, validation("baseView", reasonNotFound, "视图 "+in.BaseView+" 不存在")
		}
		baseView = &id
	}
	if err := checkSavedViewSpec(o, in.Spec); err != nil {
		return nil, err
	}
	user := c.Principal.UserID
	return v.mutate(ctx, app, c, func(ctx context.Context, tx pgx.Tx, n store.AppNames, now time.Time) (uuid.UUID, string, error) {
		if _, err := tx.Exec(ctx, svSQL("lock_user_object", n), user, o.ID); err != nil {
			return uuid.Nil, "", err
		}
		isDefault := in.IsDefault != nil && *in.IsDefault
		var id uuid.UUID
		if in.ID != nil {
			id = *in.ID
			var objectID string
			var cur bool
			err := tx.QueryRow(ctx, svSQL("get", n), id).Scan(&objectID, &cur)
			if errors.Is(err, pgx.ErrNoRows) {
				return uuid.Nil, "", notFound("保存的视图")
			}
			if err != nil {
				return uuid.Nil, "", err
			}
			if objectID != o.ID {
				return uuid.Nil, "", contract.Errorf(contract.CodeInvalidInput, "不能修改保存的视图所属的对象")
			}
			if in.IsDefault == nil {
				isDefault = cur
			}
		} else {
			var cnt int
			if err := tx.QueryRow(ctx, svSQL("count", n), user, o.ID).Scan(&cnt); err != nil {
				return uuid.Nil, "", err
			}
			if cnt >= MaxSavedViewsPerObject {
				return uuid.Nil, "", contract.Errorf(contract.CodeConflict, "每个对象最多保存 %d 个视图", MaxSavedViewsPerObject)
			}
			id = v.o.NewID()
		}
		if isDefault {
			if _, err := tx.Exec(ctx, svSQL("clear_default", n), user, o.ID, id, now); err != nil {
				return uuid.Nil, "", err
			}
		}
		var err error
		if in.ID != nil {
			_, err = tx.Exec(ctx, svSQL("update", n), id, baseView, in.Name, []byte(in.Spec), isDefault, now)
		} else {
			_, err = tx.Exec(ctx, svSQL("insert", n), id, user, o.ID, baseView, in.Name, []byte(in.Spec), isDefault, now)
		}
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == pgerrcode.UniqueViolation && !strings.Contains(pe.ConstraintName, "default") {
			return uuid.Nil, "", validation("name", reasonDuplicate, "该对象上已有同名的保存的视图")
		}
		return id, o.ID, err
	})
}

func (v *SavedViews) delete(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	if _, err := v.catalog(); err != nil {
		return nil, err
	}
	return v.mutate(ctx, app, c, func(ctx context.Context, tx pgx.Tx, n store.AppNames, _ time.Time) (uuid.UUID, string, error) {
		var objectID string
		err := tx.QueryRow(ctx, svSQL("delete", n), id).Scan(&objectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, "", notFound("保存的视图")
		}
		if err != nil {
			return uuid.Nil, "", err
		}
		// 对象仍存在时要求可读（第 8.11 节，不可读时回滚）；对象已删除时允许清理残留的视图
		if _, err := v.resolveObject(ctx, c, app, objectID); err != nil {
			return uuid.Nil, "", err
		}
		return id, objectID, nil
	})
}

// mutate 在一个 zeokeel_app_<key>_rw 事务中执行（registry 第 ⑧ 步）：幂等占位、fn、应用审计、
// NOTIFY cache_invalidate（ui_manifest，随提交送达），提交前把幂等行置为 done。输出 {id}。
func (v *SavedViews) mutate(ctx context.Context, app string, c *contract.Call,
	fn func(ctx context.Context, tx pgx.Tx, n store.AppNames, now time.Time) (id uuid.UUID, objectID string, err error)) (*contract.Result, error) {
	return appMutate(ctx, v.o.DB, v.o.Now, v.o.NewID, app, c, func(ctx context.Context, tx pgx.Tx, n store.AppNames, now time.Time) (*appWrite, error) {
		id, objectID, err := fn(ctx, tx, n, now)
		if err != nil {
			return nil, err
		}
		return &appWrite{Value: map[string]any{"id": id}, ObjectID: &objectID,
			Notify: &store.Event{Type: store.EventCacheInvalidate, Cache: cacheUIManifest, Key: app + ":" + c.Principal.UserID.String()}}, nil
	})
}

// List 返回调用者在应用中的全部保存的视图（随 <app>.ui.manifest 返回，第 12.3.1 节），对象与视图转换为 api_name，
// 按对象、名称排序。所属对象已删除或当前用户不可读的项跳过；所基于的 View 已删除时 baseView 为 null。
// spec 原样返回（字段为稳定 ID），失效字段由前端加载时忽略并提示。
func (v *SavedViews) List(ctx context.Context, p *contract.Principal, app string) ([]SavedViewItem, error) {
	cat, err := v.catalog()
	if err != nil {
		return nil, err
	}
	n, err := store.AppNamesFor(app)
	if err != nil {
		return nil, notFound("应用")
	}
	type row struct {
		item     SavedViewItem
		objectID string
		baseView *string
	}
	var rows []row
	err = store.InTx(ctx, v.o.DB, store.TxOptions{Role: n.RWRole, ReadOnly: true,
		Session: store.Session{UserID: p.UserID.String(), RoleIDs: []string{}, DeptIDs: []string{}}},
		func(ctx context.Context, tx pgx.Tx) error {
			rs, err := tx.Query(ctx, svSQL("list", n), p.UserID)
			if err != nil {
				return err
			}
			var r row
			var spec []byte
			_, err = pgx.ForEachRow(rs, []any{&r.item.ID, &r.objectID, &r.baseView, &r.item.Name, &spec, &r.item.IsDefault, &r.item.UpdatedAt}, func() error {
				x := r
				x.item.Spec = append(json.RawMessage(nil), spec...)
				rows = append(rows, x)
				return nil
			})
			return err
		})
	if err != nil {
		return nil, fmt.Errorf("读取保存的视图: %w", err)
	}
	objects := map[string]*ViewObject{}
	items := []SavedViewItem{}
	for _, r := range rows {
		o, seen := objects[r.objectID]
		if !seen {
			if o, err = cat.ViewObject(ctx, p, app, r.objectID); err != nil {
				return nil, err
			}
			objects[r.objectID] = o
		}
		if o == nil || !o.Readable {
			continue
		}
		it := r.item
		it.Object = o.Name
		if r.baseView != nil {
			for name, id := range o.Views {
				if id == *r.baseView {
					it.BaseView = &name
				}
			}
		}
		items = append(items, it)
	}
	return items, nil
}
