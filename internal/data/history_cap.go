package data

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// <object>.history（第 7.9 节、第 8.4 节）：需要授予 history 的条目（行匹配）且记录可读；按当前用户的字段读权限过滤 changes。

type historyItem struct {
	ID         string            `json:"id"`
	At         time.Time         `json:"at"`
	ActorID    string            `json:"actor_id"`
	ClientID   string            `json:"client_id,omitempty"`
	Action     string            `json:"action"`
	Transition string            `json:"transition,omitempty"`
	Changes    map[string][2]any `json:"changes"`
}

type historyCursor struct {
	At time.Time `json:"at"`
	ID string    `json:"id"`
}

// readableFields 返回记录 id 上对当前用户可读的字段名（第 8.8 节读规则第 2 条；共享记录取最宽的字段集合）。
func (s *Service) readableFields(ctx context.Context, w *wctx, id uuid.UUID) (map[string]bool, error) {
	reads, err := s.d.Decider.Entries(ctx, w.app.Ref(), w.subj, w.o.Name, "read", "t")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	if len(reads) == 0 {
		return out, nil
	}
	b := query.NewBuilder(w.app, w.subj)
	cols := make([]string, 0, len(reads)+1)
	for _, e := range reads {
		cols = append(cols, "("+b.Frag(e.Rows)+")")
	}
	cols = append(cols, shareOnly(b, w.o))
	flags := make([]bool, len(cols))
	dest := make([]any, len(cols))
	for i := range flags {
		dest[i] = &flags[i]
	}
	if err := w.tx.QueryRow(ctx, "SELECT "+strings.Join(cols, ", ")+" FROM "+query.Ident(w.app.Schema(), w.o.Name)+" t WHERE t.id = "+b.Param(id), b.Args()...).Scan(dest...); err != nil {
		return nil, fmt.Errorf("判定字段可读性: %w", err)
	}
	shared := flags[len(flags)-1]
	for _, f := range w.o.AllFields() {
		denyAll := true
		for i, e := range reads {
			denied := slices.Contains(e.Deny, f.Name)
			if !denied {
				denyAll = false
			}
			if flags[i] && !denied {
				out[f.Name] = true
			}
		}
		if shared && !denyAll {
			out[f.Name] = true
		}
		if f.System {
			out[f.Name] = true
		}
	}
	return out, nil
}

// shareOnly 返回共享谓词（不含条目行谓词）。
func shareOnly(b *query.Builder, o *model.Object) string { return b.Share(o, "t") }

func (s *Service) handleHistory(app *model.App, o *model.Object) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req struct {
			ID     string `json:"id"`
			Limit  int    `json:"limit"`
			Cursor string `json:"cursor"`
		}
		if err := decodeArgs(call, &req); err != nil {
			return nil, err
		}
		id, err := uuid.Parse(req.ID)
		if err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "id 不是合法的 UUID")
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
			if _, err := s.load(ctx, w, id, "history", false); err != nil {
				return nil, err
			}
			visible, err := s.readableFields(ctx, w, id)
			if err != nil {
				return nil, err
			}
			args := []any{w.o.ID, id, limit + 1}
			where := ""
			if cur != nil {
				args = append(args, cur.At, cur.ID)
				where = " AND (h.at, h.id) < ($4, $5::uuid)"
			}
			rows, err := w.tx.Query(ctx, "SELECT h.id::text, h.at, h.actor_id::text, coalesce(h.client_id, ''), h.action, coalesce(h.transition, ''), h.changes FROM "+
				query.Ident(w.app.SysSchema(), "record_history")+" h WHERE h.object_id = $1 AND h.record_id = $2"+where+" ORDER BY h.at DESC, h.id DESC LIMIT $3", args...)
			if err != nil {
				return nil, fmt.Errorf("读取历史: %w", err)
			}
			list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (historyItem, error) {
				var it historyItem
				var raw []byte
				if err := r.Scan(&it.ID, &it.At, &it.ActorID, &it.ClientID, &it.Action, &it.Transition, &raw); err != nil {
					return it, err
				}
				var ch map[string][2]any
				if err := json.Unmarshal(raw, &ch); err != nil {
					return it, err
				}
				it.Changes = map[string][2]any{}
				for fid, v := range ch {
					if f := fieldByID(w.o, fid); f != nil && visible[f.Name] {
						it.Changes[f.Name] = v
					}
				}
				return it, nil
			})
			if err != nil {
				return nil, err
			}
			out := map[string]any{"hasMore": false}
			if len(list) > limit {
				list = list[:limit]
				last := list[len(list)-1]
				b, _ := json.Marshal(historyCursor{At: last.At, ID: last.ID})
				out["hasMore"] = true
				out["nextCursor"] = base64.RawURLEncoding.EncodeToString(b)
			}
			if list == nil {
				list = []historyItem{}
			}
			out["items"] = list
			return out, nil
		})
	}
}

func historyInputSchema() json.RawMessage {
	return mustJSON(obj{"type": "object", "properties": obj{
		"id":     idSchema(),
		"limit":  obj{"type": "integer", "minimum": 1, "maximum": 200, "default": 50},
		"cursor": obj{"type": "string", "description": "上一页返回的 nextCursor"},
	}, "required": []string{"id"}, "additionalProperties": false})
}

func historyOutputSchema() json.RawMessage {
	return mustJSON(obj{"type": "object", "properties": obj{
		"items": obj{"type": "array", "items": obj{"type": "object", "properties": obj{
			"id": obj{"type": "string"}, "at": obj{"type": "string"}, "actor_id": obj{"type": "string"}, "client_id": obj{"type": "string"},
			"action": obj{"type": "string"}, "transition": obj{"type": "string"}, "changes": obj{"type": "object"},
		}}},
		"nextCursor": obj{"type": "string"},
		"hasMore":    obj{"type": "boolean"},
	}, "required": []string{"items", "hasMore"}})
}
