package data

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// 离职交接的数据部分（第 9.7 节，ADR-076）：以系统身份把一个人负责的记录、收到的分享转给接收人。
// 由 cmd/zeokeel 以 platform.RecordHandover 适配（platform → data 注入边）。

// handoverObjects 返回参与交接的对象：外部对象没有平台存储，不参与。
func handoverObjects(app *model.App) []*model.Object {
	var out []*model.Object
	for _, o := range app.Objects {
		if o.External == nil {
			out = append(out, o)
		}
	}
	return out
}

func (s *Service) sysRead(ctx context.Context, app *model.App, fn func(ctx context.Context, tx pgx.Tx) error) error {
	call := &contract.Call{CapabilityID: app.Key + ".handover", Principal: &contract.Principal{UserID: contract.SystemUserID, ClientID: "system",
		Channel: contract.ChannelWorkflow}, RequestID: uuid.NewString()}
	return s.readTx(ctx, s.systemReqCtx(app, call), fn)
}

// HandoverCounts 统计 from 负责的（未删除）记录数与分享给 from 的分享数。
func (s *Service) HandoverCounts(ctx context.Context, app *model.App, from uuid.UUID) (records, shares int, err error) {
	err = s.sysRead(ctx, app, func(ctx context.Context, tx pgx.Tx) error {
		for _, o := range handoverObjects(app) {
			var n int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+query.Ident(app.Schema(), o.Name)+" WHERE owner_id = $1 AND deleted_at IS NULL", from).Scan(&n); err != nil {
				return fmt.Errorf("统计 %s: %w", o.Name, err)
			}
			records += n
		}
		return tx.QueryRow(ctx, "SELECT count(*) FROM "+query.Ident(app.SysSchema(), "record_share")+" WHERE subject_type = 'user' AND subject_id = $1", from).Scan(&shares)
	})
	return records, shares, err
}

// TransferOwnership 在一个事务中把最多 batch 条 owner_id = from 的未删除记录改为 to：以系统身份执行（不检查权限与审批锁），
// 每条写历史（action assign）与 record.updated 事件，整批写一条应用审计。每次只处理一个对象；done 表示所有对象都已没有剩余。
func (s *Service) TransferOwnership(ctx context.Context, app *model.App, from, to uuid.UUID, batch int) (moved int, done bool, err error) {
	if batch <= 0 {
		batch = 500
	}
	var target *model.Object
	err = s.sysRead(ctx, app, func(ctx context.Context, tx pgx.Tx) error {
		for _, o := range handoverObjects(app) {
			var has bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+query.Ident(app.Schema(), o.Name)+" WHERE owner_id = $1 AND deleted_at IS NULL)", from).Scan(&has); err != nil {
				return fmt.Errorf("检查 %s: %w", o.Name, err)
			}
			if has {
				target = o
				return nil
			}
		}
		return nil
	})
	if err != nil || target == nil {
		return 0, err == nil, err
	}
	args, _ := json.Marshal(map[string]any{"userId": from, "toUserId": to, "object": target.Name})
	call := &contract.Call{CapabilityID: app.Key + "." + target.Name + ".handover", Args: args,
		Principal: &contract.Principal{UserID: contract.SystemUserID, ClientID: "system", Channel: contract.ChannelWorkflow},
		RequestID: "handover:" + from.String() + ":" + uuid.NewString()}
	sys := &sysRun{initiator: contract.SystemUserID, audit: map[string]any{"userId": from.String(), "toUserId": to.String(), "source": "handover"}}
	_, err = s.writeWith(ctx, app, target, call, sys, func(ctx context.Context, w *wctx) (any, error) {
		rows, err := w.tx.Query(ctx, "SELECT id FROM "+query.Ident(app.Schema(), w.o.Name)+
			" WHERE owner_id = $1 AND deleted_at IS NULL ORDER BY id LIMIT $2 FOR UPDATE", from, batch)
		if err != nil {
			return nil, fmt.Errorf("选取待转移记录: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			old, cur, err := s.update(ctx, w, w.o, id, map[string]any{"owner_id": to}, []string{"owner_id"}, "", w.actor, false)
			if err != nil {
				return nil, err
			}
			if err := s.afterWrite(ctx, w, w.o, evt{action: "assign", event: "updated", id: id, old: old, cur: cur, actor: w.actor}); err != nil {
				return nil, err
			}
		}
		w.ids = ids
		moved = len(ids)
		return map[string]any{"object": w.o.Name, "moved": moved}, nil
	})
	if err != nil {
		return 0, false, err
	}
	if moved < batch {
		// 本对象已转完，检查其他对象是否还有剩余
		recs, _, err := s.HandoverCounts(ctx, app, from)
		if err != nil {
			return moved, false, err
		}
		return moved, recs == 0, nil
	}
	return moved, false, nil
}

// TransferShares 把分享给 from（用户）的记录改为分享给 to：to 已有同一记录的分享时保留两者中较高的级别（edit > read）
// 与较晚的到期时间，然后删除 from 的分享。返回处理的分享数。
func (s *Service) TransferShares(ctx context.Context, app *model.App, from, to uuid.UUID) (int, error) {
	call := &contract.Call{CapabilityID: app.Key + ".handover", Principal: &contract.Principal{UserID: contract.SystemUserID, ClientID: "system",
		Channel: contract.ChannelWorkflow}, RequestID: "handover:" + from.String() + ":" + uuid.NewString()}
	tbl := query.Ident(app.SysSchema(), "record_share")
	var n int
	sys := &sysRun{initiator: contract.SystemUserID, audit: map[string]any{"userId": from.String(), "toUserId": to.String(), "source": "handover", "step": "shares"}}
	_, err := s.writeWith(ctx, app, nil, call, sys, func(ctx context.Context, w *wctx) (any, error) {
		w.auditObject = "record_share"
		err := w.tx.QueryRow(ctx, `WITH src AS (
  DELETE FROM `+tbl+` WHERE subject_type = 'user' AND subject_id = $1 RETURNING *
), ins AS (
  INSERT INTO `+tbl+` AS s (object_id, record_id, subject_type, subject_id, level, shared_by, expires_at, created_at)
  SELECT object_id, record_id, 'user', $2, level, shared_by, expires_at, created_at FROM src
  ON CONFLICT (object_id, record_id, subject_type, subject_id) DO UPDATE
     SET level = CASE WHEN s.level = 'edit' OR EXCLUDED.level = 'edit' THEN 'edit' ELSE s.level END,
         expires_at = CASE WHEN s.expires_at IS NULL OR EXCLUDED.expires_at IS NULL THEN NULL ELSE greatest(s.expires_at, EXCLUDED.expires_at) END
  RETURNING 1
)
SELECT count(*) FROM src`, from, to).Scan(&n)
		if err != nil {
			return nil, fmt.Errorf("转移分享: %w", err)
		}
		return map[string]any{"shares": n}, nil
	})
	return n, err
}
