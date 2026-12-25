package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 统一待办（第 10.13 节，ADR-092）：审批与抄送待办由 workflow 的 todo.sync 任务经 TodoWriter 写入，
// 外部系统经 platform.todo.push 推入；工作台、移动端与徽标数只调用 platform.todo.list / count。

// 待办来源与状态（platform.todo.source / status）。
const (
	TodoSourceApproval = "approval"
	TodoSourceCC       = "cc"
	TodoSourceExternal = "external"

	TodoOpen     = "open"
	TodoDone     = "done"
	TodoCanceled = "canceled"
)

// maxTodoPush 是 platform.todo.push 每次的条数上限。
const maxTodoPush = 100

//go:embed todos.sql
var todoSQLText string

var todoSQL = parseNamedSQL(todoSQLText)

func todoQ(name string) string { return namedQ(todoSQL, "todos.sql", name) }

// ApprovalTodo 是一条审批或抄送待办（workflow 的 todo.sync 处理器产生，cmd/zeokeel 适配）。
// Source 为空表示关闭该任务 ID 上该用户仍为 open 的审批或抄送待办（对账时任务已不存在）。
type ApprovalTodo struct {
	Source        string // approval | cc
	RefID         string // 审批任务 ID
	UserID        uuid.UUID
	Title         string
	Summary       string
	Link          json.RawMessage
	Status        string // open | done | canceled
	DueAt         *time.Time
	DelegatedFrom *uuid.UUID
	CreatedAt     time.Time
}

// UpsertApprovalTodos 以平台 rw 角色 upsert 应用一个环境中的审批与抄送待办。
func (s *Service) UpsertApprovalTodos(ctx context.Context, app string, env contract.Env, items []ApprovalTodo) error {
	if len(items) == 0 {
		return nil
	}
	now := s.d.Now()
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		for _, it := range items {
			if it.Source == "" {
				if _, err := tx.Exec(ctx, todoQ("todo_close_ref"), app, env.String(), it.RefID, it.UserID, it.Status, now); err != nil {
					return fmt.Errorf("关闭待办: %w", err)
				}
				continue
			}
			if it.Source != TodoSourceApproval && it.Source != TodoSourceCC {
				return fmt.Errorf("待办来源 %q 无效", it.Source)
			}
			created := it.CreatedAt
			if created.IsZero() {
				created = now
			}
			var link any
			if len(it.Link) > 0 {
				link = []byte(it.Link)
			}
			if _, err := tx.Exec(ctx, todoQ("todo_upsert_approval"), s.d.NewID(), it.UserID, it.Source, app, env.String(), it.RefID,
				it.Title, it.Summary, link, it.DelegatedFrom, it.Status, it.DueAt, created, now); err != nil {
				return fmt.Errorf("写入待办: %w", err)
			}
		}
		return nil
	})
}

// OpenApprovalTodos 返回应用一个环境中仍为 open 的审批与抄送待办：任务 ID → 待办人（对账使用）。
func (s *Service) OpenApprovalTodos(ctx context.Context, app string, env contract.Env) (map[string][]uuid.UUID, error) {
	out := map[string][]uuid.UUID{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, todoQ("todo_open_approval"), app, env.String())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ref string
			var u uuid.UUID
			if err := rows.Scan(&ref, &u); err != nil {
				return err
			}
			out[ref] = append(out[ref], u)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取待办: %w", err)
	}
	return out, nil
}

type todoOut struct {
	ID            uuid.UUID       `json:"id"`
	Source        string          `json:"source"`
	App           *string         `json:"app"`
	AppName       *string         `json:"appName"`
	Env           string          `json:"env"`
	System        *string         `json:"system"`
	RefID         string          `json:"refId"`
	Title         string          `json:"title"`
	Summary       *string         `json:"summary"`
	Link          json.RawMessage `json:"link"`
	URL           *string         `json:"url"`
	Status        string          `json:"status"`
	DueAt         *time.Time      `json:"dueAt"`
	DelegatedFrom *uuid.UUID      `json:"delegatedFrom"`
	CreatedAt     time.Time       `json:"createdAt"`
	UpdatedAt     time.Time       `json:"updatedAt"`
	DoneAt        *time.Time      `json:"doneAt"`
}

const todoSourceEnum = `{"type":"string","enum":["approval","cc","external"]}`

func (s *Service) todoSpecs() []contract.CapabilitySpec {
	item := outSchema(`"id":{"type":"string","format":"uuid"},"source":`+todoSourceEnum+`,"app":{"type":["string","null"]},"appName":{"type":["string","null"]},`+
		`"env":{"type":"string","enum":["prod","test"]},"system":{"type":["string","null"]},"refId":{"type":"string"},"title":{"type":"string"},`+
		`"summary":{"type":["string","null"]},"link":{"type":["object","null"]},"url":{"type":["string","null"]},`+
		`"status":{"type":"string","enum":["open","done","canceled"]},"dueAt":`+nullDateStr+`,"delegatedFrom":{"type":["string","null"],"format":"uuid"},`+
		`"createdAt":`+dateTime+`,"updatedAt":`+dateTime+`,"doneAt":`+nullDateStr,
		"id", "source", "env", "refId", "title", "status", "createdAt")
	list := querySpec("platform.todo.list", "我的待办",
		"列出本人的待办（审批、抄送待阅与外部系统推送的待办），新的在前。status 默认 open（待处理），done 为已处理，all 为全部；"+
			"可按来源 source 或应用 / 外部系统 app 筛选，用 nextCursor 翻页。审批与抄送待办经 link 打开审批，外部待办打开 url。",
		prop("status", `{"type":"string","enum":["open","done","all"],"default":"open"}`)+","+prop("source", todoSourceEnum)+","+
			prop("app", `{"type":"string","maxLength":64,"description":"应用 key 或外部系统标识"}`)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":100,"default":20}`)+","+prop("cursor", `{"type":"string","maxLength":200}`),
		outSchema(`"items":{"type":"array","items":`+item+`},"nextCursor":{"type":"string"}`, "items"),
		s.todoList, ex("待处理", `{}`, ""), ex("已处理的审批", `{"status":"done","source":"approval"}`, ""))
	list.Tier = contract.TierCore
	count := querySpec("platform.todo.count", "待办数", "返回本人待处理的待办总数，以及按来源、按应用（外部待办为空字符串）的分布。",
		"", outSchema(`"open":{"type":"integer","minimum":0},"bySource":{"type":"object","additionalProperties":{"type":"integer"}},`+
			`"byApp":{"type":"object","additionalProperties":{"type":"integer"}}`, "open", "bySource", "byApp"),
		s.todoCount, ex("待办数", `{}`, ""))
	count.Tier = contract.TierCore
	pushItem := `{"type":"object","properties":{"externalId":{"type":"string","minLength":1,"maxLength":200},` +
		`"user":{"type":"string","minLength":1,"maxLength":200,"description":"用户 ID 或用户名"},"title":{"type":"string","minLength":1,"maxLength":200},` +
		`"summary":{"type":"string","maxLength":1000},"url":{"type":"string","minLength":8,"maxLength":2000,"pattern":"^[Hh][Tt][Tt][Pp][Ss]?://"},` +
		`"dueAt":{"type":"string","format":"date-time"},"status":{"type":"string","enum":["open","done","canceled"]}},` +
		`"required":["externalId","user","title","url","status"],"additionalProperties":false}`
	push := mutationSpec("platform.todo.push", "推送外部待办",
		"外部系统（OA、ERP 等）把待办推入平台，员工在工作台与移动端统一处理。每次最多 100 条；同一系统、外部 ID 与用户为更新；"+
			"status 为 done / canceled 时关闭。只有平台管理员或服务账号可调用；找不到的用户跳过并在 skipped 中返回。",
		contract.RiskMedium, false,
		prop("system", `{"type":"string","pattern":"^[a-z][a-z0-9_-]{0,31}$","description":"外部系统标识，如 erp"}`)+","+
			prop("items", `{"type":"array","minItems":1,"maxItems":100,"items":`+pushItem+`}`),
		outSchema(`"accepted":{"type":"integer","minimum":0},"skipped":{"type":"array","items":{"type":"object","properties":{`+
			`"externalId":{"type":"string"},"user":{"type":"string"},"reason":{"type":"string"}}}}`, "accepted", "skipped"),
		[]string{"system", "items"}, s.todoPush,
		ex("推送采购待确认", `{"system":"erp","items":[{"externalId":"PO-2027-0012","user":"zhangsan","title":"采购订单待确认","url":"https://erp.example.com/po/12","status":"open"}]}`, ""))
	dismiss := mutationSpec("platform.todo.dismiss", "忽略外部待办",
		"把本人的一条外部待办标记为已处理（不通知外部系统）。审批与抄送待办需在审批中处理，不能忽略。",
		contract.RiskLow, false, prop("id", uuidType), outSchema(`"id":{"type":"string","format":"uuid"},"status":{"type":"string"}`, "id", "status"),
		[]string{"id"}, s.todoDismiss, ex("标记完成", `{"id":"`+exTodoExt+`"}`, `{"id":"`+exTodoExt+`","status":"done"}`))
	dismiss.Scopes = []string{"platform:write"} // 自助类（第 8.2 节）
	return []contract.CapabilitySpec{count, dismiss, list, push}
}

func (s *Service) todoList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Status, Source, App, Cursor string
		Limit                       int
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 20
	}
	status := in.Status
	switch status {
	case "":
		status = TodoOpen
	case "all":
		status = ""
	}
	before, beforeID := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), uuid.Max
	if in.Cursor != "" {
		var err error
		if before, beforeID, err = decodeTimeCursor(in.Cursor); err != nil {
			return nil, err
		}
	}
	items := []todoOut{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, todoQ("todo_list"), c.Principal.UserID, status, in.Source, in.App, before, beforeID, in.Limit+1)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, scanTodoRow)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if len(items) > in.Limit {
		items = items[:in.Limit]
		last := items[len(items)-1]
		out["nextCursor"] = encodeTimeCursor(last.CreatedAt, last.ID)
	}
	if items == nil {
		items = []todoOut{}
	}
	out["items"] = items
	return result(out), nil
}

// scanTodoRow 扫描 todos.sql 的 todo_list 一行（todo.list 与 me.pending 共用）。
func scanTodoRow(r pgx.CollectableRow) (todoOut, error) {
	var o todoOut
	var link []byte
	err := r.Scan(&o.ID, &o.Source, &o.App, &o.AppName, &o.Env, &o.System, &o.RefID, &o.Title, &o.Summary, &link, &o.URL, &o.Status,
		&o.DueAt, &o.DelegatedFrom, &o.CreatedAt, &o.UpdatedAt, &o.DoneAt)
	o.Link = json.RawMessage(`null`)
	if link != nil {
		o.Link = link
	}
	return o, err
}

func (s *Service) todoCount(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	total := 0
	bySource, byApp := map[string]int{}, map[string]int{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, todoQ("todo_count"), c.Principal.UserID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var src, app string
			var n int
			if err := rows.Scan(&src, &app, &n); err != nil {
				return err
			}
			total += n
			bySource[src] += n
			byApp[app] += n
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"open": total, "bySource": bySource, "byApp": byApp}), nil
}

type todoPushItem struct {
	ExternalID string     `json:"externalId"`
	User       string     `json:"user"`
	Title      string     `json:"title"`
	Summary    string     `json:"summary"`
	URL        string     `json:"url"`
	DueAt      *time.Time `json:"dueAt"`
	Status     string     `json:"status"`
}

type todoSkipped struct {
	ExternalID string `json:"externalId"`
	User       string `json:"user"`
	Reason     string `json:"reason"`
}

// canPushTodos：platform_admin 或服务账号（ADR-092）。
func (s *Service) canPushTodos(ctx context.Context, user uuid.UUID) (bool, error) {
	sub, err := s.Subject(ctx, user)
	if err != nil {
		return false, err
	}
	if slices.Contains(sub.PlatformRoles, RolePlatformAdmin) {
		return true, nil
	}
	return s.IsServiceAccount(ctx, user)
}

func validTodoURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	sch := strings.ToLower(u.Scheme)
	return sch == "http" || sch == "https"
}

func (s *Service) todoPush(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		System string         `json:"system"`
		Items  []todoPushItem `json:"items"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	ok, err := s.canPushTodos(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, contract.Errorf(contract.CodeForbidden, "只有平台管理员或服务账号可以推送外部待办")
	}
	if len(in.Items) == 0 || len(in.Items) > maxTodoPush {
		return nil, validation("items", reasonInvalid, fmt.Sprintf("每次推送 1 到 %d 条", maxTodoPush))
	}
	refs := make([]string, 0, len(in.Items))
	for i, it := range in.Items {
		if !validTodoURL(it.URL) {
			return nil, validation(fmt.Sprintf("items[%d].url", i), reasonInvalid, "链接必须是 http 或 https 地址")
		}
		refs = append(refs, it.User)
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		rows, err := tx.Query(ctx, todoQ("todo_resolve_users"), refs)
		if err != nil {
			return nil, err
		}
		users := map[string]uuid.UUID{}
		for rows.Next() {
			var ref string
			var id uuid.UUID
			if err := rows.Scan(&ref, &id); err != nil {
				rows.Close()
				return nil, err
			}
			users[ref] = id
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		now := s.d.Now()
		accepted, skipped := 0, []todoSkipped{}
		for _, it := range in.Items {
			u, ok := users[it.User]
			if !ok {
				skipped = append(skipped, todoSkipped{ExternalID: it.ExternalID, User: it.User, Reason: "用户不存在或已停用"})
				continue
			}
			if _, err := tx.Exec(ctx, todoQ("todo_upsert_external"), s.d.NewID(), u, in.System, it.ExternalID, it.Title, it.Summary, it.URL,
				it.Status, it.DueAt, now); err != nil {
				return nil, err
			}
			accepted++
		}
		return &outcome{Value: map[string]any{"accepted": accepted, "skipped": skipped},
			Summary: map[string]any{"system": in.System, "accepted": accepted, "skipped": len(skipped)}}, nil
	})
}

func (s *Service) todoDismiss(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var src, status string
		if err := tx.QueryRow(ctx, todoQ("todo_get_own"), in.ID, c.Principal.UserID).Scan(&src, &status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, notFound("待办")
			}
			return nil, err
		}
		if src != TodoSourceExternal {
			return nil, contract.Errorf(contract.CodeConflict, "审批待办请在审批中处理")
		}
		if status == TodoOpen {
			if _, err := tx.Exec(ctx, todoQ("todo_dismiss"), in.ID, s.d.Now(), c.Principal.UserID); err != nil {
				return nil, err
			}
			status = TodoDone
		}
		return &outcome{Value: map[string]any{"id": in.ID, "status": status}}, nil
	})
}
