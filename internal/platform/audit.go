package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

type auditItem struct {
	ID            uuid.UUID       `json:"id"`
	At            time.Time       `json:"at"`
	UserID        *uuid.UUID      `json:"userId"`
	ClientID      *string         `json:"clientId"`
	Channel       *string         `json:"channel"`
	CapabilityID  string          `json:"capabilityId"`
	Outcome       string          `json:"outcome"`
	Args          json.RawMessage `json:"args"`
	ResultSummary json.RawMessage `json:"resultSummary"`
	TraceID       *string         `json:"traceId"`
	DurationMS    *int            `json:"durationMs"`
	// 以下只在应用审计（app_<key>_sys.audit）中出现（第 4.6.1 节）。
	ObjectID   *string     `json:"objectId,omitempty"`
	RecordIDs  []uuid.UUID `json:"recordIds,omitempty"`
	FieldReads []string    `json:"fieldReads,omitempty"`
}

func (s *Service) auditSpecs() []contract.CapabilitySpec {
	item := outSchema(`"id":{"type":"string","format":"uuid"},"at":`+dateTime+`,"userId":{"type":["string","null"],"format":"uuid"},`+
		`"clientId":{"type":["string","null"]},"channel":{"type":["string","null"]},"capabilityId":{"type":"string"},`+
		`"outcome":{"type":"string","enum":["ok","denied","invalid","error","confirm_required"]},"args":{},"resultSummary":{},`+
		`"traceId":{"type":["string","null"]},"durationMs":{"type":["integer","null"]},"objectId":{"type":"string"},`+
		`"recordIds":{"type":"array","items":{"type":"string","format":"uuid"}},"fieldReads":{"type":"array","items":{"type":"string"}}`,
		"id", "at", "capabilityId", "outcome")
	q := querySpec("platform.audit.query", "查询审计",
		"查询平台审计（平台能力的调用记录），或给出 app 查询该应用的审计（含涉及的记录与读取的敏感字段）。按时间倒序，可按时间范围（from 含、to 不含）、用户、客户端、能力与结果过滤，用 nextCursor 翻页。参数已脱敏。",
		prop("app", `{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}$"}`)+","+
			prop("env", `{"type":"string","enum":["prod","test"],"default":"prod","description":"v2：与 app 一起给出时查询该环境的应用审计"}`)+","+prop("from", dateTime)+","+prop("to", dateTime)+","+
			prop("userId", uuidType)+","+prop("clientId", `{"type":"string","maxLength":2048}`)+","+
			prop("capabilityId", `{"type":"string","maxLength":200}`)+","+
			prop("outcome", `{"type":"string","enum":["ok","denied","invalid","error","confirm_required"]}`)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":200,"default":50}`)+","+prop("cursor", `{"type":"string","maxLength":200}`),
		outSchema(`"items":{"type":"array","items":`+item+`},"nextCursor":{"type":"string"}`, "items"), s.auditQuery,
		ex("最近被拒绝的平台操作", `{"outcome":"denied","limit":20}`, ""),
		ex("某用户在 CRM 中今天的操作", `{"app":"crm","userId":"`+exUserZhang+`","from":"2026-12-11T00:00:00+08:00"}`, ""))
	return []contract.CapabilitySpec{q}
}

type auditQueryArgs struct {
	App          string     `json:"app"`
	Env          string     `json:"env"`
	From         *time.Time `json:"from"`
	To           *time.Time `json:"to"`
	UserID       *uuid.UUID `json:"userId"`
	ClientID     string     `json:"clientId"`
	CapabilityID string     `json:"capabilityId"`
	Outcome      string     `json:"outcome"`
	Limit        int        `json:"limit"`
	Cursor       string     `json:"cursor"`
}

func (s *Service) auditQuery(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in auditQueryArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 50
	}
	env, _ := contract.ParseEnv(in.Env)
	if env.IsTest() && in.App == "" {
		return nil, contract.Errorf(contract.CodeInvalidInput, "env 只能与 app 一起使用")
	}
	var curAt *time.Time
	var curID *uuid.UUID
	if in.Cursor != "" {
		t, id, err := decodeTimeCursor(in.Cursor)
		if err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "cursor 无效")
		}
		curAt, curID = &t, &id
	}
	sc, err := s.auditScope(ctx, c)
	if err != nil {
		return nil, err
	}
	var scopeIDs []uuid.UUID
	scopeCond := ""
	if sc != nil { // 分级管理员只能查平台审计中范围内人员的记录（ADR-096）
		if in.App != "" {
			return nil, errOutOfScope()
		}
		scopeIDs = sc.ids()
		scopeCond = " AND a.user_id IS NOT NULL AND " + scopeUserFilter("a.user_id", 10)
	}
	table := "platform.audit"
	appCols := `, NULL::text, NULL::uuid[], NULL::text[]`
	var items []auditItem
	query := func(ctx context.Context, tx pgx.Tx) error {
		args := []any{in.From, in.To, in.UserID, in.ClientID, in.CapabilityID, in.Outcome, curAt, curID, in.Limit + 1}
		if sc != nil {
			args = append(args, scopeIDs)
		}
		rows, err := tx.Query(ctx, `SELECT id, at, user_id, client_id, channel, capability_id, outcome, args, result_summary, trace_id, duration_ms`+appCols+`
FROM `+table+` a
WHERE ($1::timestamptz IS NULL OR at >= $1) AND ($2::timestamptz IS NULL OR at < $2)
  AND ($3::uuid IS NULL OR user_id = $3) AND ($4 = '' OR client_id = $4) AND ($5 = '' OR capability_id = $5) AND ($6 = '' OR outcome = $6)
  AND ($7::timestamptz IS NULL OR (at, id) < ($7, $8::uuid))`+scopeCond+`
ORDER BY at DESC, id DESC LIMIT $9`, args...)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (auditItem, error) {
			var a auditItem
			var args, sum []byte
			err := r.Scan(&a.ID, &a.At, &a.UserID, &a.ClientID, &a.Channel, &a.CapabilityID, &a.Outcome, &args, &sum, &a.TraceID, &a.DurationMS,
				&a.ObjectID, &a.RecordIDs, &a.FieldReads)
			a.Args, a.ResultSummary = rawOrNull(args), rawOrNull(sum)
			return a, err
		})
		return err
	}
	if in.App == "" {
		err = s.read(ctx, c, query)
	} else {
		err = s.readAppAudit(ctx, c, store.AppRef(in.App, env), func(sys string) {
			table = sys + ".audit"
			appCols = `, object_id, record_ids, field_reads`
		}, query)
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if len(items) > in.Limit {
		items = items[:in.Limit]
		last := items[len(items)-1]
		out["nextCursor"] = encodeTimeCursor(last.At, last.ID)
	}
	if items == nil {
		items = []auditItem{}
	}
	out["items"] = items
	return result(out), nil
}

func rawOrNull(b []byte) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("null")
	}
	return b
}

// readAppAudit 以 zeokeel_app_<key>_rw 只读读取应用审计（第 8.11 节：rw 已有该表的 SELECT，禁止为此向其他角色授权）。
// 应用不存在或已删除时返回 not_found；系统表尚未建好时返回 unavailable。
func (s *Service) readAppAudit(ctx context.Context, c *contract.Call, app string, prepare func(sysSchema string),
	fn func(ctx context.Context, tx pgx.Tx) error) error {
	var status, testStatus string
	key, env := store.SplitAppRef(app)
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status, test_env_status FROM platform.app WHERE key = $1`, key).Scan(&status, &testStatus)
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && status == AppDeleted) {
		return notFound("应用")
	}
	if err == nil && env.IsTest() && (testStatus == "none" || testStatus == "") {
		return notFound("测试环境")
	}
	if err != nil {
		return err
	}
	names, err := store.AppNamesFor(app)
	if err != nil {
		return notFound("应用")
	}
	prepare(pgx.Identifier{names.SysSchema}.Sanitize())
	err = store.InTx(ctx, s.d.DB, store.TxOptions{Role: names.RWRole, ReadOnly: true,
		Session: store.Session{UserID: c.Principal.UserID.String(), RoleIDs: []string{}, DeptIDs: []string{}, RequestID: c.RequestID}}, fn)
	if appMissing(err) {
		return contract.Wrap(contract.CodeUnavailable, err, "应用尚未就绪")
	}
	if err != nil {
		return fmt.Errorf("读取应用 %s 的审计: %w", app, err)
	}
	return nil
}

// auditScope 返回查询审计的范围：平台管理员与审计员为 nil（全部），只是分级管理员时为其管理范围（ADR-096）。
func (s *Service) auditScope(ctx context.Context, c *contract.Call) (*orgScope, error) {
	var sc *orgScope
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		roles, err := platformRoles(ctx, tx, c.Principal.UserID)
		if err != nil || slices.Contains(roles, RoleAuditor) {
			return err
		}
		sc, _, err = loadAdminScope(ctx, tx, c.Principal.UserID)
		return err
	})
	return sc, err
}
