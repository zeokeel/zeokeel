package federation

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 定时同步（规格第 10.14.9 节）：作为平台内置定时任务登记到流程引擎（调度键 sys:federation_sync）。
const (
	SyncTaskName = "federation_sync"
	SyncCron     = "17 * * * *" // 每小时第 17 分钟（server.timezone）
)

// SyncAll 同步全部 active 的外部服务。结果与手工同步相同：新工具待批准，变化的定义只更新 current_def，
// 已批准的定义不变（不自动生效）。需要每用户凭据的服务使用 sync_user（最近一次手工同步者）的凭据；
// 单个服务失败时把原因写入 sync_error 并继续，不返回错误。签名满足 workflow.SystemTask.Run。
func (s *Service) SyncAll(ctx context.Context) error {
	type item struct {
		srv  serverRef
		user *uuid.UUID
	}
	var items []item
	sys := &contract.Call{CapabilityID: "platform.federation.sync", Principal: &contract.Principal{UserID: contract.SystemUserID}, RequestID: SyncTaskName}
	err := s.inTx(ctx, sys, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+serverCols+`, sync_user FROM platform.fed_server WHERE status = 'active' ORDER BY prefix`)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (item, error) {
			var it item
			var raw []byte
			s := &it.srv
			if err := r.Scan(&s.ID, &s.Prefix, &s.Kind, &s.Title, &s.URL, &s.BaseURL, &raw, &s.ClientSecret, &s.APIKey, &s.Status, &it.user); err != nil {
				return it, err
			}
			return it, json.Unmarshal(raw, &s.Auth)
		})
		return err
	})
	if err != nil {
		return fmt.Errorf("读取外部服务: %w", err)
	}
	changed := false
	for _, it := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ch, syncErr := s.syncOne(ctx, it.srv, it.user)
		changed = changed || ch
		if syncErr != nil {
			s.d.Logger.Warn("外部服务定时同步失败", "prefix", it.srv.Prefix, "error", syncErr.Error())
		}
	}
	if changed {
		s.changed()
	}
	return nil
}

// syncOne 同步一个服务并记录 sync_error；返回能力集是否变化。
func (s *Service) syncOne(ctx context.Context, srv serverRef, user *uuid.UUID) (bool, error) {
	call := &contract.Call{CapabilityID: "platform.federation.sync", RequestID: SyncTaskName,
		Principal: &contract.Principal{UserID: contract.SystemUserID}}
	var syncErr error
	var found []discovered
	if srv.Auth.perUser() && user == nil {
		syncErr = fmt.Errorf("没有可用于定时同步的外部凭据：请由管理员手工同步一次")
	} else {
		if user != nil {
			call.Principal = &contract.Principal{UserID: *user}
		}
		cred, err := s.credentialFor(ctx, call, srv)
		if err == nil {
			found, err = s.discover(ctx, srv, cred)
		}
		syncErr = err
	}
	changed := false
	err := s.inTx(ctx, call, false, func(ctx context.Context, tx pgx.Tx) error {
		changed = false
		cur, err := loadServer(ctx, tx, srv.ID, true)
		if err != nil {
			return err
		}
		if syncErr != nil || cur.URL != srv.URL || cur.Status != "active" {
			if syncErr == nil {
				return nil // 同步期间服务被修改或停用：本次放弃
			}
			msg, _ := truncateRunes(syncErr.Error(), 1000)
			_, err := tx.Exec(ctx, `UPDATE platform.fed_server SET sync_error = $2 WHERE id = $1`, srv.ID, msg)
			return err
		}
		_, ch, err := applySync(ctx, tx, cur, found, s.d.Now())
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.fed_server SET sync_error = NULL WHERE id = $1`, srv.ID); err != nil {
			return err
		}
		if ch {
			if err := notifyChanged(ctx, tx); err != nil {
				return err
			}
		}
		changed = ch
		return nil
	})
	if err != nil {
		return false, err
	}
	return changed, syncErr
}
