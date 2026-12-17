package data

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
)

// 手动共享（第 8.9 节）：share、unshare、shares。

// readW 在只读事务中以当前用户执行 fn（不加行锁、不写审计与幂等）。
func (s *Service) readW(ctx context.Context, app *model.App, o *model.Object, call *contract.Call, fn func(ctx context.Context, w *wctx) (any, error)) (*contract.Result, error) {
	rc, err := s.newReqCtx(ctx, app, call)
	if err != nil {
		return nil, err
	}
	var out any
	err = s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
		var now time.Time
		if err := tx.QueryRow(ctx, "SELECT transaction_timestamp()").Scan(&now); err != nil {
			return err
		}
		p := call.Principal
		w := &wctx{reqCtx: rc, tx: tx, o: o, calc: calc.New(s.d.Expr, app.Location()), now: now, user: p.UserID, actor: p.UserID, noLock: true,
			euser: &expr.User{ID: rc.subj.UserID, Roles: rc.subj.RoleNames, Departments: rc.subj.DeptIDs, PrimaryDepartment: rc.subj.PrimaryDept, Level: rc.subj.Level,
				Company: rc.subj.PrimaryCompany, Companies: rc.subj.CompanyIDs}}
		out, err = fn(ctx, w)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &contract.Result{Value: out}, nil
}

// roleAllows 报告记录 rec（ID 为 id）上存在授予 action、行匹配且 when 为真的角色条目（不计共享）。
func (s *Service) roleAllows(ctx context.Context, w *wctx, id uuid.UUID, action string, rec map[string]any) (bool, error) {
	acts, err := s.d.Decider.Entries(ctx, w.app.Ref(), w.subj, w.o.Name, action, "t")
	if err != nil || len(acts) == 0 {
		return false, err
	}
	b := query.NewBuilder(w.app, w.subj)
	cols := make([]string, len(acts))
	for i, e := range acts {
		cols[i] = "(" + b.Frag(e.Rows) + ")"
	}
	flags := make([]bool, len(acts))
	dest := make([]any, len(acts))
	for i := range flags {
		dest[i] = &flags[i]
	}
	if err := w.tx.QueryRow(ctx, "SELECT "+strings.Join(cols, ", ")+" FROM "+query.Ident(w.app.Schema(), w.o.Name)+" t WHERE t.id = "+b.Param(id), b.Args()...).Scan(dest...); err != nil {
		return false, fmt.Errorf("判定 %s 权限: %w", action, err)
	}
	for i, e := range acts {
		if !flags[i] {
			continue
		}
		if ok, err := s.when(ctx, w, e, rec); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// loadForShare 执行 share / unshare / shares 的权限判定：授予 share 的条目（行匹配、when 为真），
// 并且通过角色条目（不计 edit 共享）对记录有 update 权限（第 8.9 节）。
func (s *Service) loadForShare(ctx context.Context, w *wctx, id uuid.UUID) (*loaded, error) {
	l, err := s.load(ctx, w, id, "share", false)
	if err != nil {
		return nil, err
	}
	ok, err := s.roleAllows(ctx, w, id, "update", l.rec)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, contract.Errorf(contract.CodeForbidden, "需要对该记录有修改权限才能管理共享")
	}
	return l, nil
}

type shareReq struct {
	ID          string  `json:"id"`
	SubjectType string  `json:"subject_type"`
	SubjectID   string  `json:"subject_id"`
	Level       string  `json:"level"`
	ExpiresAt   *string `json:"expires_at"`
}

func parseShareReq(call *contract.Call) (*shareReq, uuid.UUID, uuid.UUID, error) {
	var r shareReq
	if err := decodeArgs(call, &r); err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}
	id, err := uuid.Parse(r.ID)
	if err != nil {
		return nil, uuid.Nil, uuid.Nil, contract.Errorf(contract.CodeInvalidInput, "id 不是合法的 UUID")
	}
	var subj uuid.UUID
	{
		if !slices.Contains([]string{"user", "group", "department"}, r.SubjectType) {
			return nil, uuid.Nil, uuid.Nil, contract.Errorf(contract.CodeInvalidInput, "subject_type 必须是 user、group 或 department")
		}
		if subj, err = uuid.Parse(r.SubjectID); err != nil {
			return nil, uuid.Nil, uuid.Nil, contract.Errorf(contract.CodeInvalidInput, "subject_id 不是合法的 UUID")
		}
	}
	if r.Level == "" {
		r.Level = "read"
	}
	if r.Level != "read" && r.Level != "edit" {
		return nil, uuid.Nil, uuid.Nil, contract.Errorf(contract.CodeInvalidInput, "level 必须是 read 或 edit")
	}
	return &r, id, subj, nil
}

func (s *Service) handleShare(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		req, id, subj, err := parseShareReq(call)
		if err != nil {
			return nil, err
		}
		var expires *time.Time
		if req.ExpiresAt != nil && *req.ExpiresAt != "" {
			t, err := time.Parse(time.RFC3339Nano, *req.ExpiresAt)
			if err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "expires_at 必须是 RFC 3339 时间")
			}
			expires = &t
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			if _, err := s.loadForShare(ctx, w, id); err != nil {
				return nil, err
			}
			if _, err := w.tx.Exec(ctx, "INSERT INTO "+query.Ident(w.app.SysSchema(), "record_share")+
				` AS s (object_id, record_id, subject_type, subject_id, level, shared_by, expires_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, now())
ON CONFLICT (object_id, record_id, subject_type, subject_id) DO UPDATE
   SET level = EXCLUDED.level, shared_by = EXCLUDED.shared_by, expires_at = EXCLUDED.expires_at, created_at = EXCLUDED.created_at`,
				w.o.ID, id, req.SubjectType, subj, req.Level, w.actor, expires); err != nil {
				return nil, fmt.Errorf("写入共享: %w", err)
			}
			out := &mutationOut{ID: id.String()}
			if req.SubjectType == "user" {
				ok, err := s.canReadObject(ctx, w.app, w.o, subj)
				if err != nil {
					return nil, err
				}
				if !ok {
					out.Warnings = append(out.Warnings, calc.Warning{Code: "share_ineffective",
						Message: "被共享的用户对该对象没有读取权限，共享暂不生效（已保存，授予权限后生效）"})
				}
			}
			return out, nil
		})
	}
}

// canReadObject 报告用户对对象有任一授予 read 的条目（共享生效的前提，第 8.9 节）。
func (s *Service) canReadObject(ctx context.Context, app *model.App, o *model.Object, user uuid.UUID) (bool, error) {
	subj, err := s.d.Decider.Subject(ctx, app.Ref(), &contract.Principal{UserID: user})
	if err != nil {
		return false, err
	}
	es, err := s.d.Decider.Entries(ctx, app.Ref(), subj, o.Name, "read", "t")
	return len(es) > 0, err
}

func (s *Service) handleUnshare(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		req, id, subj, err := parseShareReq(call)
		if err != nil {
			return nil, err
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			if _, err := s.loadForShare(ctx, w, id); err != nil {
				return nil, err
			}
			if _, err := w.tx.Exec(ctx, "DELETE FROM "+query.Ident(w.app.SysSchema(), "record_share")+
				" WHERE object_id = $1 AND record_id = $2 AND subject_type = $3 AND subject_id = $4", w.o.ID, id, req.SubjectType, subj); err != nil {
				return nil, fmt.Errorf("删除共享: %w", err)
			}
			return &mutationOut{ID: id.String()}, nil
		})
	}
}

// shareItem 是 shares 的一项。
type shareItem struct {
	SubjectType string     `json:"subject_type"`
	SubjectID   string     `json:"subject_id"`
	Level       string     `json:"level"`
	SharedBy    string     `json:"shared_by"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (s *Service) handleShares(app *model.App, o *model.Object) handler {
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
		return s.readW(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			if _, err := s.loadForShare(ctx, w, id); err != nil {
				return nil, err
			}
			rows, err := w.tx.Query(ctx, "SELECT subject_type, subject_id::text, level, shared_by::text, expires_at, created_at FROM "+
				query.Ident(w.app.SysSchema(), "record_share")+" WHERE object_id = $1 AND record_id = $2 ORDER BY created_at, subject_id", w.o.ID, id)
			if err != nil {
				return nil, fmt.Errorf("读取共享: %w", err)
			}
			items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (shareItem, error) {
				var it shareItem
				err := r.Scan(&it.SubjectType, &it.SubjectID, &it.Level, &it.SharedBy, &it.ExpiresAt, &it.CreatedAt)
				return it, err
			})
			if err != nil {
				return nil, err
			}
			if items == nil {
				items = []shareItem{}
			}
			return map[string]any{"items": items}, nil
		})
	}
}

func shareInputSchema() json.RawMessage {
	return simpleInput(obj{
		"id":           idSchema(),
		"subject_type": obj{"type": "string", "enum": []string{"user", "group", "department"}, "title": "共享对象类型"},
		"subject_id":   obj{"type": "string", "format": "uuid", "title": "用户、用户组或部门 ID"},
		"level":        obj{"type": "string", "enum": []string{"read", "edit"}, "default": "read", "title": "级别"},
		"expires_at":   obj{"type": "string", "format": "date-time", "title": "到期时间"},
	}, "id", "subject_type", "subject_id")
}

func unshareInputSchema() json.RawMessage {
	return simpleInput(obj{
		"id":           idSchema(),
		"subject_type": obj{"type": "string", "enum": []string{"user", "group", "department"}},
		"subject_id":   obj{"type": "string", "format": "uuid"},
	}, "id", "subject_type", "subject_id")
}

func sharesInputSchema() json.RawMessage {
	return mustJSON(obj{"type": "object", "properties": obj{"id": idSchema()}, "required": []string{"id"}, "additionalProperties": false})
}

func sharesOutputSchema() json.RawMessage {
	return mustJSON(obj{"type": "object", "properties": obj{"items": obj{"type": "array", "items": obj{"type": "object", "properties": obj{
		"subject_type": obj{"type": "string"}, "subject_id": obj{"type": "string"}, "level": obj{"type": "string"},
		"shared_by": obj{"type": "string"}, "expires_at": obj{"type": "string"}, "created_at": obj{"type": "string"},
	}}}}, "required": []string{"items"}})
}
