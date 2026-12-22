package data

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// 评论（第 7.13 节，P1）：<app>.comment.list / create / delete。

const maxCommentBody = 10000

// readableBy 报告记录对身份 subj 可读：经查询编译器按行级谓词（含共享）判定（第 8.4 节）。在 tx 中执行。
func (s *Service) readableBy(ctx context.Context, tx pgx.Tx, app *model.App, subj *model.Subject, o *model.Object, id uuid.UUID) (bool, error) {
	env := &query.Env{App: app, User: subj, Now: s.d.Now(), Signer: s.d.Signer,
		Entries: func(ctx context.Context, o *model.Object, action, alias string) ([]model.Entry, error) {
			return s.d.Decider.Entries(ctx, app.Ref(), subj, o.Name, action, alias)
		}}
	plan, err := query.CompileGet(ctx, env, o, &query.GetRequest{ID: id.String(), Fields: []string{"id"}})
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) && ce.Code == contract.CodeForbidden {
			return false, nil
		}
		return false, err
	}
	rows, err := tx.Query(ctx, plan.SQL, plan.Args...)
	if err != nil {
		return false, fmt.Errorf("判定记录可读: %w", err)
	}
	page, err := plan.Collect(rows)
	if err != nil {
		return false, err
	}
	return len(page.Items) == 1, nil
}

type commentTarget struct {
	Object   string `json:"object"`
	RecordID string `json:"record_id"`
}

func (s *Service) commentTarget(app *model.App, t commentTarget) (*model.Object, uuid.UUID, error) {
	o := app.Object(t.Object)
	if o == nil {
		return nil, uuid.Nil, contract.Errorf(contract.CodeInvalidInput, "对象 %s 不存在", t.Object)
	}
	id, err := uuid.Parse(t.RecordID)
	if err != nil {
		return nil, uuid.Nil, contract.Errorf(contract.CodeInvalidInput, "record_id 不是合法的 UUID")
	}
	return o, id, nil
}

func (s *Service) requireReadable(ctx context.Context, w *wctx, o *model.Object, id uuid.UUID) error {
	ok, err := s.readableBy(ctx, w.tx, w.app, w.subj, o, id)
	if err != nil {
		return err
	}
	if !ok {
		return contract.Errorf(contract.CodeNotFound, "记录不存在或无权读取")
	}
	return nil
}

func (s *Service) handleCommentCreate(app *model.App) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req struct {
			commentTarget
			Body     string   `json:"body"`
			ParentID string   `json:"parent_id"`
			Mentions []string `json:"mentions"`
		}
		if err := decodeArgs(call, &req); err != nil {
			return nil, err
		}
		o, rid, err := s.commentTarget(app, req.commentTarget)
		if err != nil {
			return nil, err
		}
		if req.Body == "" || utf8.RuneCountInString(req.Body) > maxCommentBody {
			return nil, contract.Errorf(contract.CodeInvalidInput, "评论内容必须为 1–%d 个字符", maxCommentBody)
		}
		var mentions []uuid.UUID
		for _, m := range req.Mentions {
			u, err := uuid.Parse(m)
			if err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "mentions 中的 %s 不是合法的用户 ID", m)
			}
			if !slices.Contains(mentions, u) {
				mentions = append(mentions, u)
			}
		}
		var parent *uuid.UUID
		if req.ParentID != "" {
			p, err := uuid.Parse(req.ParentID)
			if err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "parent_id 不是合法的 UUID")
			}
			parent = &p
		}
		return s.write(ctx, app, nil, call, func(ctx context.Context, w *wctx) (any, error) {
			o := w.app.ObjectByID(o.ID)
			w.auditObject = o.ID
			if err := s.requireReadable(ctx, w, o, rid); err != nil {
				return nil, err
			}
			tbl := query.Ident(w.app.SysSchema(), "comment")
			if parent != nil {
				var pobj string
				var prec uuid.UUID
				var pparent *uuid.UUID
				err := w.tx.QueryRow(ctx, "SELECT object_id, record_id, parent_id FROM "+tbl+" WHERE id = $1", *parent).Scan(&pobj, &prec, &pparent)
				if errors.Is(err, pgx.ErrNoRows) || (err == nil && (pobj != o.ID || prec != rid)) {
					return nil, contract.Errorf(contract.CodeValidationFailed, "回复的评论不存在")
				}
				if err != nil {
					return nil, fmt.Errorf("读取上级评论: %w", err)
				}
				if pparent != nil {
					return nil, contract.Errorf(contract.CodeValidationFailed, "只允许回复一层")
				}
			}
			id := s.d.NewID()
			if mentions == nil {
				mentions = []uuid.UUID{}
			}
			if _, err := w.tx.Exec(ctx, "INSERT INTO "+tbl+" (id, object_id, record_id, parent_id, author_id, body, mentions, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)",
				id, o.ID, rid, parent, w.actor, req.Body, mentions, w.now); err != nil {
				return nil, fmt.Errorf("写入评论: %w", err)
			}
			w.ids = append(w.ids, rid)
			// 只通知对该记录可读的被提及用户；不可读的不发通知，也不在响应中透露（第 7.13 节）
			notify := []string{}
			for _, u := range mentions {
				subj, err := s.d.Decider.Subject(ctx, w.app.Ref(), &contract.Principal{UserID: u})
				if err != nil {
					continue
				}
				if ok, err := s.readableBy(ctx, w.tx, w.app, subj, o, rid); err == nil && ok {
					notify = append(notify, u.String())
				}
			}
			c := map[string]any{"id": id.String(), "object": o.Name, "record_id": rid.String(), "author_id": w.actor.String(), "body": req.Body}
			if parent != nil {
				c["parent_id"] = parent.String()
			}
			if err := s.emit(ctx, w, o, "comment.created", map[string]any{"comment": c, "mentions": notify,
				"actor": map[string]any{"id": w.actor.String(), "clientId": w.call.Principal.ClientID}}); err != nil {
				return nil, err
			}
			return &mutationOut{ID: id.String()}, nil
		})
	}
}

func (s *Service) handleCommentDelete(app *model.App) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(call, &req); err != nil {
			return nil, err
		}
		id, err := uuid.Parse(req.ID)
		if err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "id 不是合法的 UUID")
		}
		return s.write(ctx, app, nil, call, func(ctx context.Context, w *wctx) (any, error) {
			tbl := query.Ident(w.app.SysSchema(), "comment")
			var objID string
			var rid, author uuid.UUID
			var deleted *time.Time
			err := w.tx.QueryRow(ctx, "SELECT object_id, record_id, author_id, deleted_at FROM "+tbl+" WHERE id = $1 FOR UPDATE", id).Scan(&objID, &rid, &author, &deleted)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, contract.Errorf(contract.CodeNotFound, "评论不存在")
			}
			if err != nil {
				return nil, fmt.Errorf("读取评论: %w", err)
			}
			w.auditObject = objID
			w.ids = append(w.ids, rid)
			if author != w.actor && !w.subj.Admin && !w.subj.BizAdmin { // 负责人、业务管理员可删除他人评论（第 8.3.1 节）
				return nil, contract.Errorf(contract.CodeForbidden, "只有作者、应用负责人或业务管理员可以删除评论")
			}
			if deleted == nil {
				if _, err := w.tx.Exec(ctx, "UPDATE "+tbl+" SET deleted_at = $2, deleted_by = $3 WHERE id = $1", id, w.now, w.actor); err != nil {
					return nil, fmt.Errorf("删除评论: %w", err)
				}
			}
			return &mutationOut{ID: id.String()}, nil
		})
	}
}

type commentItem struct {
	ID        string     `json:"id"`
	ParentID  *string    `json:"parent_id,omitempty"`
	AuthorID  string     `json:"author_id"`
	Body      string     `json:"body"`
	Mentions  []string   `json:"mentions,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	EditedAt  *time.Time `json:"edited_at,omitempty"`
	Deleted   bool       `json:"deleted,omitempty"`
}

func (s *Service) handleCommentList(app *model.App) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req struct {
			commentTarget
			Limit  int    `json:"limit"`
			Cursor string `json:"cursor"`
		}
		if err := decodeArgs(call, &req); err != nil {
			return nil, err
		}
		o, rid, err := s.commentTarget(app, req.commentTarget)
		if err != nil {
			return nil, err
		}
		limit := req.Limit
		if limit == 0 {
			limit = 50
		}
		if limit < 1 || limit > 200 {
			return nil, contract.Errorf(contract.CodeInvalidInput, "limit 必须在 1–200 之间")
		}
		var cur *historyCursor
		if req.Cursor != "" {
			b, err := base64.RawURLEncoding.DecodeString(req.Cursor)
			cur = &historyCursor{}
			if err != nil || json.Unmarshal(b, cur) != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "cursor 无效")
			}
		}
		return s.readW(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			if err := s.requireReadable(ctx, w, o, rid); err != nil {
				return nil, err
			}
			args := []any{o.ID, rid, limit + 1}
			where := ""
			if cur != nil {
				args = append(args, cur.At, cur.ID)
				where = " AND (c.created_at, c.id) > ($4, $5::uuid)"
			}
			rows, err := w.tx.Query(ctx, "SELECT c.id::text, c.parent_id::text, c.author_id::text, c.body, c.mentions::text[], c.created_at, c.edited_at, c.deleted_at IS NOT NULL FROM "+
				query.Ident(w.app.SysSchema(), "comment")+" c WHERE c.object_id = $1 AND c.record_id = $2"+where+" ORDER BY c.created_at, c.id LIMIT $3", args...)
			if err != nil {
				return nil, fmt.Errorf("读取评论: %w", err)
			}
			list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (commentItem, error) {
				var it commentItem
				err := r.Scan(&it.ID, &it.ParentID, &it.AuthorID, &it.Body, &it.Mentions, &it.CreatedAt, &it.EditedAt, &it.Deleted)
				if it.Deleted {
					it.Body, it.Mentions = "评论已删除", nil
				}
				return it, err
			})
			if err != nil {
				return nil, err
			}
			out := map[string]any{"hasMore": false}
			if len(list) > limit {
				list = list[:limit]
				last := list[len(list)-1]
				b, _ := json.Marshal(historyCursor{At: last.CreatedAt, ID: last.ID})
				out["hasMore"], out["nextCursor"] = true, base64.RawURLEncoding.EncodeToString(b)
			}
			if list == nil {
				list = []commentItem{}
			}
			out["items"] = list
			return out, nil
		})
	}
}

// maxEnumBytes 是生成能力参数中按名字列出 enum 的上限（字节）；超过时改用命名规则约束。
const maxEnumBytes = 2048

// commentCapabilities 返回 <app>.comment.list / create / delete（第 10.4.2 节，tier extended）。
// CommentCapabilities 返回应用级评论能力（只读 app.Key 与对象名；按对象生成能力参数时单独生成，ADR-512）。
func (s *Service) CommentCapabilities(app *model.App) []contract.CapabilitySpec {
	return s.commentCapabilities(app)
}

func (s *Service) commentCapabilities(app *model.App) []contract.CapabilitySpec {
	var names []string
	for _, o := range app.Objects {
		names = append(names, o.Name)
	}
	if len(names) == 0 {
		return nil
	}
	// 对象多时 enum 会让 inputSchema 超过 8 KB（第 10.4.3 节）：改为按命名规则约束，对象是否存在由处理函数检查（ADR-511）。
	objSchema := obj{"type": "string", "enum": names, "title": "对象"}
	if size := len(strings.Join(names, `","`)); size > maxEnumBytes {
		objSchema = obj{"type": "string", "pattern": "^[a-z][a-z0-9_]*$", "title": "对象", "description": "本应用对象的 API 名"}
	}
	target := obj{"object": objSchema, "record_id": obj{"type": "string", "format": "uuid", "title": "记录 ID"}}
	with := func(extra obj) obj {
		out := obj{}
		for k, v := range target {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	idOut := mutationOutputSchema()
	ex := `"object":"` + names[0] + `","record_id":"` + exampleID + `"`
	mk := func(verb, title, desc string, kind contract.Kind, in, out json.RawMessage, h handler, example string) contract.CapabilitySpec {
		sp := contract.CapabilitySpec{ID: app.Key + ".comment." + verb, Scope: contract.ScopeApp, App: app.Key, Kind: kind, Verb: contract.VerbOther,
			Title: title, Description: desc, Input: in, Output: out, Confirm: contract.ConfirmNone, Source: contract.SourceDSL, Handler: h,
			Examples: []contract.Example{{Title: title, Input: json.RawMessage(example)}}, Tier: contract.TierExtended,
			Expose: contract.Exposure{MCP: true, UI: true}, Risk: contract.RiskLow}
		if kind == contract.KindQuery {
			sp.Annotations = contract.Annotations{ReadOnly: true, Idempotent: true}
			sp.Scopes, sp.RateClass, sp.Audit = []string{"app:" + app.Key + ":read"}, contract.RateRead, contract.AuditReadAsync
		} else {
			sp.Scopes, sp.RateClass, sp.Audit, sp.Idempotent = []string{"app:" + app.Key + ":write"}, contract.RateWrite, contract.AuditMutation, true
		}
		return sp
	}
	list := mk("list", "评论列表", "按时间顺序列出一条记录的评论（需要对该记录可读）。", contract.KindQuery,
		mustJSON(obj{"type": "object", "properties": with(obj{"limit": obj{"type": "integer", "minimum": 1, "maximum": 200}, "cursor": obj{"type": "string"}}),
			"required": []string{"object", "record_id"}, "additionalProperties": false}),
		mustJSON(obj{"type": "object", "properties": obj{"items": obj{"type": "array", "items": obj{"type": "object"}}, "nextCursor": obj{"type": "string"},
			"hasMore": obj{"type": "boolean"}}, "required": []string{"items", "hasMore"}}),
		s.handleCommentList(app), "{"+ex+"}")
	create := mk("create", "发表评论", "在一条记录上发表评论或回复（只允许一层回复）；mentions 为被 @ 的用户 ID，只通知对该记录可读的用户。", contract.KindMutation,
		simpleInput(with(obj{"body": obj{"type": "string", "minLength": 1, "maxLength": maxCommentBody, "title": "内容"},
			"parent_id": obj{"type": "string", "format": "uuid", "title": "回复的评论"},
			"mentions":  obj{"type": "array", "maxItems": 50, "items": obj{"type": "string", "format": "uuid"}}}), "object", "record_id", "body"),
		idOut, s.handleCommentCreate(app), "{"+ex+`,"body":"请跟进"}`)
	del := mk("delete", "删除评论", "删除自己的评论（应用负责人、业务管理员可删除任何评论）；列表中显示为“评论已删除”。", contract.KindMutation,
		simpleInput(obj{"id": obj{"type": "string", "format": "uuid", "title": "评论 ID"}}, "id"), idOut, s.handleCommentDelete(app),
		`{"id":"`+exampleCommentID+`"}`)
	del.Risk, del.Annotations.Destructive = contract.RiskMedium, true
	return []contract.CapabilitySpec{list, create, del}
}

// ExampleCommentID 是 comment.delete 示例中的评论 ID（契约测试预置）。
const ExampleCommentID = exampleCommentID

const exampleCommentID = "01900000-0000-7000-8000-00000000e0cc"
