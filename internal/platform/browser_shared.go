package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 浏览器连接多实例共享（ADR-294，第 20.6.5 节）：连接码、在线状态、待确认与跨实例动作中继放在平台库，
// 任一实例生成连接码、任一实例兑换；设备列表与助理工具读共享在线状态；动作由承接连接的实例执行。

//go:embed browser_shared.sql
var browserSharedSQLText string

var browserSharedSQL = parseNamedSQL(browserSharedSQLText)

func browserSharedQ(name string) string { return namedQ(browserSharedSQL, "browser_shared.sql", name) }

// BrowserPresenceStale 之前未刷新心跳的在线记录视为离线（承接实例每 15～30 秒刷新）。
const BrowserPresenceStale = 90 * time.Second

// ErrBrowserPairingNotFound 表示连接码不存在或已被使用。
var ErrBrowserPairingNotFound = errors.New("连接码不存在或已被使用")

// SaveBrowserPairing 保存连接码哈希（同一员工只保留最新一个）。
func (s *Service) SaveBrowserPairing(ctx context.Context, codeHash [32]byte, userID uuid.UUID, expiresAt time.Time) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, browserSharedQ("pairing_drop_user"), userID); err != nil {
			return fmt.Errorf("保存连接码: %w", err)
		}
		if _, err := tx.Exec(ctx, browserSharedQ("pairing_save"), codeHash[:], userID, expiresAt); err != nil {
			return fmt.Errorf("保存连接码: %w", err)
		}
		return nil
	})
}

// TakeBrowserPairing 取出并删除连接码；过期由调用方判断。
func (s *Service) TakeBrowserPairing(ctx context.Context, codeHash [32]byte) (uuid.UUID, time.Time, error) {
	var user uuid.UUID
	var exp time.Time
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, browserSharedQ("pairing_take"), codeHash[:]).Scan(&user, &exp)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, time.Time{}, ErrBrowserPairingNotFound
	}
	if err != nil {
		return uuid.Nil, time.Time{}, fmt.Errorf("兑换连接码: %w", err)
	}
	return user, exp, nil
}

// ClearBrowserPairings 删除全部连接码（关闭浏览器连接时）。
func (s *Service) ClearBrowserPairings(ctx context.Context) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, browserSharedQ("pairing_clear"))
		return err
	})
}

// SyncBrowserPresence 用实例当前的在线连接整体替换该实例的记录并刷新心跳。
func (s *Service) SyncBrowserPresence(ctx context.Context, instance string, conns []BrowserConnection, at time.Time) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, browserSharedQ("presence_clear_instance"), instance); err != nil {
			return fmt.Errorf("同步浏览器在线状态: %w", err)
		}
		for _, c := range conns {
			var dev *uuid.UUID
			if c.DeviceID != uuid.Nil {
				d := c.DeviceID
				dev = &d
			}
			if _, err := tx.Exec(ctx, browserSharedQ("presence_insert"), c.SessionID, c.UserID, dev, c.DeviceName, c.Browser,
				c.ExtVersion, instance, c.ConnectedAt, at); err != nil {
				return fmt.Errorf("同步浏览器在线状态: %w", err)
			}
		}
		return nil
	})
}

// BrowserPresence 返回全部实例上的在线连接（userID 为零时返回全员），新连接在前。
func (s *Service) BrowserPresence(ctx context.Context, userID uuid.UUID) ([]BrowserConnection, error) {
	out := []BrowserConnection{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, browserSharedQ("presence_list"), userID, s.d.Now().Add(-BrowserPresenceStale))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c BrowserConnection
			var dev *uuid.UUID
			if err := rows.Scan(&c.SessionID, &c.UserID, &dev, &c.DeviceName, &c.Browser, &c.ExtVersion, &c.Instance, &c.ConnectedAt); err != nil {
				return err
			}
			if dev != nil {
				c.DeviceID = *dev
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取浏览器在线状态: %w", err)
	}
	return out, nil
}

// SharedBrowserConfirmation 是库中的一条待确认（detail 为确认卡内容，由浏览器适配层编解码）。
type SharedBrowserConfirmation struct {
	ID        string
	Kind      string
	Detail    json.RawMessage
	CreatedAt time.Time
	ExpiresAt time.Time
}

// InsertBrowserConfirmation 登记一条待确认。
func (s *Service) InsertBrowserConfirmation(ctx context.Context, id string, userID uuid.UUID, kind string, detail json.RawMessage, createdAt, expiresAt time.Time) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, browserSharedQ("confirmation_insert"), id, userID, kind, string(detail), createdAt, expiresAt); err != nil {
			return fmt.Errorf("登记浏览器待确认: %w", err)
		}
		return nil
	})
}

// PendingBrowserConfirmations 返回员工未决且未过期的确认（按创建时间升序）。
func (s *Service) PendingBrowserConfirmations(ctx context.Context, userID uuid.UUID) ([]SharedBrowserConfirmation, error) {
	out := []SharedBrowserConfirmation{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, browserSharedQ("confirmation_pending"), userID, s.d.Now())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c SharedBrowserConfirmation
			var detail []byte
			if err := rows.Scan(&c.ID, &c.Kind, &detail, &c.CreatedAt, &c.ExpiresAt); err != nil {
				return err
			}
			c.Detail = detail
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("读取浏览器待确认: %w", err)
	}
	return out, nil
}

// BrowserConfirmationState 返回确认状态（pending / allowed / denied / expired）；不存在返回 expired。
// 未决但已过截止时间的按 expired 返回。
func (s *Service) BrowserConfirmationState(ctx context.Context, id string) (string, error) {
	st := "expired"
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var exp time.Time
		err := tx.QueryRow(ctx, browserSharedQ("confirmation_state"), id).Scan(&st, &exp)
		if errors.Is(err, pgx.ErrNoRows) {
			st = "expired"
			return nil
		}
		if err == nil && st == "pending" && !s.d.Now().Before(exp) {
			st = "expired"
		}
		return err
	})
	return st, err
}

// ExpireBrowserConfirmation 把仍未决的确认标记为过期（等待方超时 / 取消时）。
func (s *Service) ExpireBrowserConfirmation(ctx context.Context, id string) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, browserSharedQ("confirmation_set"), id, "expired", s.d.Now())
		return err
	})
}

// DecideSharedBrowserConfirmation 记录员工决定；found=false 表示不存在或非本人。已决定的返回原结果，过期返回 expired。
func (s *Service) DecideSharedBrowserConfirmation(ctx context.Context, userID uuid.UUID, id string, allow bool) (string, bool, error) {
	var st string
	found := true
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var exp time.Time
		err := tx.QueryRow(ctx, browserSharedQ("confirmation_lock"), id, userID).Scan(&st, &exp)
		if errors.Is(err, pgx.ErrNoRows) {
			found = false
			return nil
		}
		if err != nil {
			return err
		}
		if st != "pending" {
			return nil
		}
		now := s.d.Now()
		st = "denied"
		if !now.Before(exp) {
			st = "expired"
		} else if allow {
			st = "allowed"
		}
		_, err = tx.Exec(ctx, browserSharedQ("confirmation_set"), id, st, now)
		return err
	})
	if err != nil {
		return "", false, fmt.Errorf("记录浏览器确认: %w", err)
	}
	return st, found, nil
}

// BrowserRelayRequest 是一条跨实例动作请求。
type BrowserRelayRequest struct {
	ID        uuid.UUID
	Instance  string
	SessionID string
	UserID    uuid.UUID
	Kind      string // tabs / open / evaluate / stop_user / disconnect_device
	Request   json.RawMessage
	Deadline  time.Time
}

// EnqueueBrowserRelay 写入一条中继请求，返回其 ID。
func (s *Service) EnqueueBrowserRelay(ctx context.Context, r BrowserRelayRequest) (uuid.UUID, error) {
	id := uuid.Must(uuid.NewV7())
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, browserSharedQ("relay_insert"), id, r.Instance, r.SessionID, r.UserID, r.Kind, string(r.Request), r.Deadline)
		return err
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("写入浏览器动作中继: %w", err)
	}
	return id, nil
}

// ClaimBrowserRelays 领取发给本实例的待执行请求（每条只领一次）。
func (s *Service) ClaimBrowserRelays(ctx context.Context, instance string) ([]BrowserRelayRequest, error) {
	out := []BrowserRelayRequest{}
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, browserSharedQ("relay_claim"), instance)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r := BrowserRelayRequest{Instance: instance}
			var req []byte
			if err := rows.Scan(&r.ID, &r.SessionID, &r.UserID, &r.Kind, &req, &r.Deadline); err != nil {
				return err
			}
			r.Request = req
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("领取浏览器动作中继: %w", err)
	}
	return out, nil
}

// FinishBrowserRelay 回写中继结果。
func (s *Service) FinishBrowserRelay(ctx context.Context, id uuid.UUID, result json.RawMessage) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, browserSharedQ("relay_finish"), id, string(result))
		return err
	})
}

// BrowserRelayResult 返回中继结果；done=false 表示尚未完成。
func (s *Service) BrowserRelayResult(ctx context.Context, id uuid.UUID) (json.RawMessage, bool, error) {
	var st string
	var res []byte
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, browserSharedQ("relay_result"), id).Scan(&st, &res)
	})
	if err != nil {
		return nil, false, fmt.Errorf("读取浏览器动作中继结果: %w", err)
	}
	if st != "done" {
		return nil, false, nil
	}
	return res, true, nil
}

// PurgeBrowserShared 清理过期的中继、确认、在线与连接码记录。
func (s *Service) PurgeBrowserShared(ctx context.Context) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []string{"purge_relay", "purge_confirmation", "purge_presence", "purge_pairing"} {
			if _, err := tx.Exec(ctx, browserSharedQ(q)); err != nil {
				return fmt.Errorf("清理浏览器共享状态: %w", err)
			}
		}
		return nil
	})
}
