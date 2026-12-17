package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

type notificationOut struct {
	ID        uuid.UUID       `json:"id"`
	AppKey    *string         `json:"appKey"`
	Kind      string          `json:"kind"`
	Title     string          `json:"title"`
	Body      *string         `json:"body"`
	Link      json.RawMessage `json:"link"`
	ReadAt    *time.Time      `json:"readAt"`
	CreatedAt time.Time       `json:"createdAt"`
}

// linkSchema 是 platform.notification.link 的结构（第 4.5.5 节）。
const linkSchema = `{"type":"object","properties":{"app":{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}$"},"object":{"type":"string","maxLength":64},"id":{"type":"string","maxLength":64}},"required":["app"],"additionalProperties":false}`

func (s *Service) notificationSpecs() []contract.CapabilitySpec {
	item := outSchema(`"id":{"type":"string","format":"uuid"},"appKey":{"type":["string","null"]},"kind":`+notifyKindEnum+`,`+
		`"title":{"type":"string"},"body":{"type":["string","null"]},"link":{"type":["object","null"]},"readAt":{"type":["string","null"],"format":"date-time"},`+
		`"createdAt":{"type":"string","format":"date-time"}`, "id", "kind", "title", "createdAt")
	list := querySpec("platform.notification.list", "我的通知",
		"列出当前用户的站内通知（新的在前），可只看未读（unread）、按类别（kind）或应用（app）筛选；返回未读总数，用 nextCursor 翻页。",
		prop("unreadOnly", `{"type":"boolean","default":false}`)+","+prop("unread", `{"type":"boolean","description":"同 unreadOnly"}`)+","+
			prop("kind", notifyKindEnum)+","+prop("app", `{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}$"}`)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":100,"default":20}`)+","+
			prop("cursor", `{"type":"string","maxLength":200}`),
		outSchema(`"items":{"type":"array","items":`+item+`},"unreadCount":{"type":"integer","minimum":0},"nextCursor":{"type":"string"}`, "items", "unreadCount"),
		s.notificationList, ex("未读通知", `{"unreadOnly":true}`, ""))
	list.Tier = contract.TierCore

	mark := mutationSpec("platform.notification.mark_read", "标记已读", "把本人的通知标记为已读：给出 ids，或 all 为 true 标记全部。",
		contract.RiskLow, true, "", outSchema(`"updated":{"type":"integer","minimum":0}`, "updated"), nil, s.notificationMarkRead,
		ex("标记一条", `{"ids":["`+exNotifUnread+`"]}`, `{"updated":1}`), ex("全部已读", `{"all":true}`, ""))
	mark.Input = json.RawMessage(`{"type":"object","properties":{"ids":{"type":"array","minItems":1,"maxItems":200,"items":{"type":"string","format":"uuid"}},` +
		`"all":{"type":"boolean","const":true},` + idemProp + `},"anyOf":[{"required":["ids"]},{"required":["all"]}],"additionalProperties":false}`)
	mark.Scopes = []string{"platform:write"} // 自助类（第 8.2 节）

	send := mutationSpec("platform.notification.send", "发送通知",
		"向用户（toUsers，≤ 100 个）、应用角色的当前成员（toRole，形如 crm/finance）、部门成员（toDepartments，含下级部门）或全体在职员工（toAll）发送站内通知，收件人合并去重。"+
			"流程调用时 toRole 与 link.app 只能是流程所属应用，且不能使用 toDepartments / toAll。",
		contract.RiskMedium, false, "", outSchema(`"sent":{"type":"integer","minimum":0}`, "sent"), nil, s.notificationSend,
		ex("通知财务角色", `{"toRole":"crm/finance","title":"有新的回款待确认","link":{"app":"crm","object":"payment","id":"0193a5c0-0000-7000-8000-000000000999"}}`, ""),
		ex("通知指定用户", `{"toUsers":["`+exUserZhang+`"],"title":"请更新商机阶段","body":"本周五前完成"}`, `{"sent":1}`))
	send.Input = json.RawMessage(`{"type":"object","properties":{` +
		`"toUsers":{"type":"array","minItems":1,"maxItems":100,"items":{"type":"string","format":"uuid"}},` +
		`"toRole":{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}/[a-z][a-z0-9_]{0,47}$","description":"<应用 key>/<角色名>"},` +
		`"toDepartments":{"type":"array","minItems":1,"maxItems":50,"items":{"type":"string","format":"uuid"},"description":"部门 ID，含下级部门的成员（ADR-123）"},` +
		`"toAll":{"type":"boolean","const":true,"description":"全体在职员工（ADR-123）"},` +
		`"title":{"type":"string","minLength":1,"maxLength":200},"body":{"type":"string","maxLength":2000},"link":` + linkSchema + `,` + idemProp +
		`},"required":["title"],"anyOf":[{"required":["toUsers"]},{"required":["toRole"]},{"required":["toDepartments"]},{"required":["toAll"]}],"additionalProperties":false}`)
	send.Authorize = authorizeNotificationSend

	count := querySpec("platform.notification.count", "未读通知数", "返回本人的未读通知数（可只计某一类别）与按类别的分布。",
		prop("kind", notifyKindEnum), outSchema(`"unread":{"type":"integer","minimum":0},"byKind":{"type":"object","additionalProperties":{"type":"integer"}}`, "unread", "byKind"),
		s.notificationCount, ex("未读数", `{}`, ""))
	count.Tier = contract.TierCore
	markAll := mutationSpec("platform.notification.mark_all_read", "全部已读", "把本人的未读通知全部标记为已读，可只处理某一类别或某个应用的通知。",
		contract.RiskLow, true, prop("kind", notifyKindEnum)+","+prop("app", `{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}$"}`),
		outSchema(`"updated":{"type":"integer","minimum":0}`, "updated"), nil, s.notificationMarkAllRead,
		ex("审批通知全部已读", `{"kind":"approval"}`, ""))
	markAll.Scopes = []string{"platform:write"} // 自助类（第 8.2 节）
	return append([]contract.CapabilitySpec{list, mark, send, count, markAll}, s.notifyPrefSpecs()...)
}

func encodeTimeCursor(t time.Time, id uuid.UUID) string {
	return encodeCursor(t.UTC().Format(time.RFC3339Nano) + "|" + id.String())
}

func decodeTimeCursor(s string) (time.Time, uuid.UUID, error) {
	raw, err := decodeCursor(s)
	if err != nil {
		return time.Time{}, uuid.Nil, err
	}
	ts, idStr, ok := strings.Cut(raw, "|")
	t, err1 := time.Parse(time.RFC3339Nano, ts)
	id, err2 := uuid.Parse(idStr)
	if !ok || err1 != nil || err2 != nil {
		return time.Time{}, uuid.Nil, contract.Errorf(contract.CodeInvalidInput, "cursor 无效")
	}
	return t, id, nil
}

func (s *Service) notificationList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UnreadOnly bool   `json:"unreadOnly"`
		Unread     bool   `json:"unread"`
		Kind       string `json:"kind"`
		App        string `json:"app"`
		Limit      int    `json:"limit"`
		Cursor     string `json:"cursor"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 20
	}
	before, beforeID := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), uuid.Max
	if in.Cursor != "" {
		var err error
		if before, beforeID, err = decodeTimeCursor(in.Cursor); err != nil {
			return nil, err
		}
	}
	items := []notificationOut{}
	var unread int
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, app_key, kind, title, body, link, read_at, created_at FROM platform.notification
WHERE user_id = $1 AND (NOT $2 OR read_at IS NULL) AND (created_at, id) < ($3, $4) AND ($6 = '' OR kind = $6) AND ($7 = '' OR app_key = $7)
ORDER BY created_at DESC, id DESC LIMIT $5`, c.Principal.UserID, in.UnreadOnly || in.Unread, before, beforeID, in.Limit+1, in.Kind, in.App)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (notificationOut, error) {
			var n notificationOut
			var link []byte
			err := r.Scan(&n.ID, &n.AppKey, &n.Kind, &n.Title, &n.Body, &link, &n.ReadAt, &n.CreatedAt)
			if link != nil {
				n.Link = link
			} else {
				n.Link = json.RawMessage(`null`)
			}
			return n, err
		})
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.notification WHERE user_id = $1 AND read_at IS NULL`, c.Principal.UserID).Scan(&unread)
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"unreadCount": unread}
	if len(items) > in.Limit {
		items = items[:in.Limit]
		last := items[len(items)-1]
		out["nextCursor"] = encodeTimeCursor(last.CreatedAt, last.ID)
	}
	if items == nil {
		items = []notificationOut{}
	}
	out["items"] = items
	return result(out), nil
}

func (s *Service) notificationMarkRead(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		IDs []uuid.UUID `json:"ids"`
		All bool        `json:"all"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if !in.All && len(in.IDs) == 0 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "请给出 ids 或 all")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		tag, err := tx.Exec(ctx, `UPDATE platform.notification SET read_at = $2
WHERE user_id = $1 AND read_at IS NULL AND ($3 OR id = ANY($4))`, c.Principal.UserID, s.d.Now(), in.All, in.IDs)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"updated": tag.RowsAffected()}}, nil
	})
}

type sendArgs struct {
	ToUsers       []uuid.UUID `json:"toUsers"`
	ToRole        string      `json:"toRole"`
	ToDepartments []uuid.UUID `json:"toDepartments"`
	ToAll         bool        `json:"toAll"`
	Title         string      `json:"title"`
	Body          *string     `json:"body"`
	Link          *struct {
		App string `json:"app"`
	} `json:"link"`
	RawLink json.RawMessage `json:"-"`
}

// authorizeNotificationSend：以 ChannelWorkflow 调用时 toRole 与 link.app 只能是 Principal.App（第 10.13 节、第 10.5 节第 ⑤ 步）。
func authorizeNotificationSend(_ context.Context, p *contract.Principal, args json.RawMessage) error {
	if p == nil || p.Channel != contract.ChannelWorkflow {
		return nil
	}
	var in sendArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
	}
	if in.ToAll || len(in.ToDepartments) > 0 {
		return contract.Errorf(contract.CodeForbidden, "流程不能按部门或全员发送通知")
	}
	if in.ToRole != "" {
		if app, _, _ := strings.Cut(in.ToRole, "/"); app != p.App {
			return contract.Errorf(contract.CodeForbidden, "流程只能通知本应用（%s）的角色", p.App)
		}
	}
	if in.Link != nil && in.Link.App != p.App {
		return contract.Errorf(contract.CodeForbidden, "流程发送的通知只能链接到本应用（%s）", p.App)
	}
	return nil
}

// roleMembersSQL 把应用角色展开为用户 ID：直接绑定、用户组成员、部门成员（含下级部门时按闭包表，第 8.3 节）。
const roleMembersSQL = `SELECT rb.subject_id FROM %[1]s.role_binding rb WHERE rb.role_id = $1 AND rb.subject_type = 'user'
UNION
SELECT gm.user_id FROM %[1]s.role_binding rb JOIN platform.group_member gm ON gm.group_id = rb.subject_id
 WHERE rb.role_id = $1 AND rb.subject_type = 'group'
UNION
SELECT ud.user_id FROM %[1]s.role_binding rb JOIN platform.user_department ud ON ud.dept_id = rb.subject_id
 WHERE rb.role_id = $1 AND rb.subject_type = 'department' AND NOT rb.include_sub_departments
UNION
SELECT ud.user_id FROM %[1]s.role_binding rb
  JOIN platform.department_closure dc ON dc.ancestor_id = rb.subject_id
  JOIN platform.user_department ud ON ud.dept_id = dc.descendant_id
 WHERE rb.role_id = $1 AND rb.subject_type = 'department' AND rb.include_sub_departments`

// RoleMembers 返回应用角色的当前成员（用户 ID，不过滤用户状态）。roleName 为 DSL 角色名，admin 表示内置 rol_admin。
func (s *Service) RoleMembers(ctx context.Context, app, roleName string) ([]uuid.UUID, error) {
	roleID := store.RoleAdminID
	if roleName != "admin" {
		if s.d.Apps == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "应用快照服务未启用")
		}
		id, ok := s.d.Apps.RoleID(app, roleName)
		if !ok {
			return nil, validation("toRole", reasonNotFound, fmt.Sprintf("应用 %s 中没有角色 %s", app, roleName))
		}
		roleID = id
	}
	var ids []uuid.UUID
	err := s.appTx(ctx, app, contract.SystemUserID, func(ctx context.Context, tx pgx.Tx, names store.AppNames) error {
		rows, err := tx.Query(ctx, fmt.Sprintf(roleMembersSQL, pgx.Identifier{names.SysSchema}.Sanitize()), roleID)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *Service) notificationSend(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in sendArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var raw struct {
		Link json.RawMessage `json:"link"`
	}
	_ = json.Unmarshal(c.Args, &raw)
	if len(in.ToUsers) == 0 && in.ToRole == "" && len(in.ToDepartments) == 0 && !in.ToAll {
		return nil, contract.Errorf(contract.CodeInvalidInput, "toUsers、toRole、toDepartments、toAll 至少给出一个")
	}
	var appKey *string
	recipients := map[uuid.UUID]bool{}
	for _, u := range in.ToUsers {
		recipients[u] = true
	}
	if in.ToRole != "" {
		app, role, _ := strings.Cut(in.ToRole, "/")
		members, err := s.RoleMembers(ctx, app, role)
		if err != nil {
			return nil, err
		}
		for _, u := range members {
			recipients[u] = true
		}
		appKey = &app
	}
	if in.Link != nil {
		appKey = &in.Link.App
	}
	if appKey == nil && c.Principal.Channel == contract.ChannelWorkflow && c.Principal.App != "" {
		appKey = &c.Principal.App
	}
	kind := "system"
	if c.Principal.Channel == contract.ChannelWorkflow {
		kind = "automation"
	}
	ids := make([]uuid.UUID, 0, len(recipients))
	for u := range recipients {
		ids = append(ids, u)
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		var missing int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM unnest($1::uuid[]) AS x(id) WHERE NOT EXISTS (SELECT 1 FROM platform.users u WHERE u.id = x.id)`,
			in.ToUsers).Scan(&missing); err != nil {
			return nil, err
		}
		if missing > 0 {
			return nil, validation("toUsers", reasonNotFound, "部分用户不存在")
		}
		if len(in.ToDepartments) > 0 {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM unnest($1::uuid[]) AS x(id) WHERE NOT EXISTS (SELECT 1 FROM platform.department d WHERE d.id = x.id)`,
				in.ToDepartments).Scan(&missing); err != nil {
				return nil, err
			}
			if missing > 0 {
				return nil, validation("toDepartments", reasonNotFound, "部分部门不存在")
			}
		}
		// 部门成员（含下级部门，按闭包表）与全体在职员工（不含服务账号与 system）在库内展开（ADR-123）
		rows, err := tx.Query(ctx, `SELECT u.id FROM platform.users u WHERE u.status = 'active' AND (
  u.id = ANY($1)
  OR EXISTS (SELECT 1 FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id
             WHERE ud.user_id = u.id AND dc.ancestor_id = ANY($2))
  OR ($3 AND NOT u.is_service AND u.id <> $4))
ORDER BY u.id`, ids, in.ToDepartments, in.ToAll, contract.SystemUserID)
		if err != nil {
			return nil, err
		}
		active, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return nil, err
		}
		var link []byte
		if len(raw.Link) > 0 {
			link = raw.Link
		}
		title, test := in.Title, c.Principal.Env.IsTest()
		if test { // 测试环境：标题前缀、链接带 env，不推送渠道（第 6.20.4 节）
			title = testTitlePrefix + strings.TrimPrefix(title, testTitlePrefix)
			link = linkWithTestEnv(link)
		}
		now := s.d.Now()
		nids := make([]uuid.UUID, len(active))
		for i := range active {
			nids[i] = s.d.NewID()
		}
		// 一条语句写入全部收件人（全员公告可能有数千行）
		if _, err := tx.Exec(ctx, `INSERT INTO platform.notification (id, user_id, app_key, kind, title, body, link, created_at, env)
SELECT x.id, x.user_id, $3, $4, $5, $6, $7, $8, $9 FROM unnest($1::uuid[], $2::uuid[]) AS x(id, user_id)`,
			nids, active, appKey, kind, title, in.Body, link, now, c.Principal.Env.String()); err != nil {
			return nil, err
		}
		if len(active) > 0 && s.d.Channels != nil && !test {
			n := SentNotification{ID: s.d.NewID().String(), Kind: kind, Title: in.Title}
			if in.Body != nil {
				n.Body = *in.Body
			}
			if appKey != nil {
				n.App = *appKey
			}
			if err := s.d.Channels.PushToChannels(ctx, tx, n); err != nil {
				return nil, fmt.Errorf("入队渠道推送: %w", err)
			}
		}
		return &outcome{Value: map[string]any{"sent": len(active)}}, nil
	})
}

// testTitlePrefix 是测试环境站内通知标题的前缀（第 6.20.4 节）。
const testTitlePrefix = "【测试版】"

// linkWithTestEnv 在通知链接中加 "env": "test"；没有链接或不是对象时原样返回。
func linkWithTestEnv(link []byte) []byte {
	var m map[string]any
	if len(link) == 0 || json.Unmarshal(link, &m) != nil || m == nil {
		return link
	}
	m["env"] = "test"
	b, err := json.Marshal(m)
	if err != nil {
		return link
	}
	return b
}
