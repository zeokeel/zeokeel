package platform

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 微信 ClawBot 轮询与投递（第 21.12.5 节，ADR-305）：
//   - WechatClaim：以租约认领扫码中 / 已绑定的绑定（多实例下同一绑定只有一个实例轮询）；
//   - WechatPollOnce：对一个绑定做一次长轮询（扫码状态或 getupdates），处理结果并落库游标；
//   - WechatDeliver：发送到期的出站消息（FOR UPDATE SKIP LOCKED），失败按 30 秒 / 2 分钟 / 10 分钟重试 3 次；
//   - WechatWorker：每 2 秒认领、为每个认领的绑定维持一个轮询协程、投递与清理（cmd/zeokeel 启动）。

const (
	wechatLease          = 60 * time.Second
	wechatWorkerTick     = 2 * time.Second
	wechatSessionPause   = time.Hour
	wechatMaxAttempts    = 3
	wechatRetention      = 7 * 24 * time.Hour
	wechatPollErrBackoff = 5 * time.Second
	wechatPollMaxBackoff = 60 * time.Second
	wechatMaxClaim       = 500
)

var wechatRetryBackoff = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}

// wechatDeliverBudget 是一轮投递的总时长上限（ADR-321）。
var wechatDeliverBudget = 20 * time.Second

// wechatInboundMaxFailures 是同一条入站消息连续处理失败的上限。
const wechatInboundMaxFailures = 3

// wechatPollBackoff 返回连续出错 n 次后的等待时长：5 秒起倍增，60 秒封顶；n = 0 不等待（审计 6.3-5）。
func wechatPollBackoff(n int) time.Duration {
	if n <= 0 {
		return 0
	}
	d := wechatPollErrBackoff
	for i := 1; i < n && d < wechatPollMaxBackoff; i++ {
		d *= 2
	}
	if d > wechatPollMaxBackoff {
		d = wechatPollMaxBackoff
	}
	return d
}

type wechatPoller struct {
	cancel context.CancelFunc
	gen    uint64
}

// WechatClaim 认领（或续约）至多 limit 个绑定，返回本实例持有的绑定 ID。
func (s *Service) WechatClaim(ctx context.Context, owner string, limit int) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.d.Now()
		rows, err := tx.Query(ctx, wechatQ("binding_claim"), owner, now.Add(wechatLease), now, limit)
		if err != nil {
			return fmt.Errorf("认领微信绑定: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	return ids, err
}

func (s *Service) wechatReleaseAll(ctx context.Context, owner string) {
	_ = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, wechatQ("binding_release_all"), owner)
		return err
	})
}

func (s *Service) loadWechatBinding(ctx context.Context, id uuid.UUID) (*wechatBinding, WechatConfig, error) {
	var b *wechatBinding
	var cfg WechatConfig
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if cfg, err = loadWechatConfigTx(ctx, tx); err != nil {
			return err
		}
		b, err = scanWechatBinding(tx.QueryRow(ctx, wechatQ("binding_by_id"), id))
		return err
	})
	return b, cfg, err
}

// WechatPollOnce 对一个绑定做一次长轮询；渠道关闭、绑定已结束或暂停中时立即返回。
// 协议错误记在绑定上（last_error）并返回 nil，由调用方稍后重试；只有数据库错误返回 error。
func (s *Service) WechatPollOnce(ctx context.Context, id uuid.UUID) error {
	if err := s.wechatPollOnce(ctx, id); !errors.Is(err, errWechatBackoff) {
		return err
	}
	return nil
}

// errWechatBackoff 表示本次轮询遇到协议 / 网络错误（已记在绑定上），轮询协程应退避后再试。
var errWechatBackoff = errors.New("微信渠道请求失败，稍后重试")

func (s *Service) wechatPollOnce(ctx context.Context, id uuid.UUID) error {
	if s.d.Wechat == nil {
		return nil
	}
	b, cfg, err := s.loadWechatBinding(ctx, id)
	if err != nil || b == nil || !cfg.Enabled {
		return err
	}
	switch b.Status {
	case wechatStatusPending:
		return s.wechatPollQR(ctx, b, cfg)
	case wechatStatusActive:
		return s.wechatPollUpdates(ctx, b)
	}
	return nil
}

func (s *Service) wechatPollQR(ctx context.Context, b *wechatBinding, cfg WechatConfig) error {
	now := s.d.Now()
	refresh := func() error {
		if b.QRRefreshes >= wechatMaxQRRefresh {
			return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, wechatQ("binding_fail_pending"), b.ID, wechatProblemQRExpired, s.d.Now())
				return err
			})
		}
		qr, err := s.d.Wechat.GetBotQRCode(ctx, cfg.baseURL())
		if err != nil {
			s.wechatSetError(ctx, b.ID, wechatProblemConnection, err)
			return errWechatBackoff
		}
		return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			at := s.d.Now()
			_, err := tx.Exec(ctx, wechatQ("binding_qr_refresh"), b.ID, qr.Code, qr.ImageContent, at.Add(wechatQRTTL), at)
			return err
		})
	}
	if b.QRExpiresAt != nil && !now.Before(*b.QRExpiresAt) {
		return refresh()
	}
	base := b.BaseURL
	if base == "" {
		base = cfg.baseURL()
	}
	if b.PollHost != "" {
		base = "https://" + b.PollHost
	}
	st, err := s.d.Wechat.GetQRCodeStatus(ctx, base, b.QRCode)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		s.wechatSetError(ctx, b.ID, wechatProblemConnection, err)
		return errWechatBackoff
	}
	setState := func(state string, host *string) error {
		return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, wechatQ("binding_qr_state"), b.ID, state, host, s.d.Now())
			return err
		})
	}
	switch st.Status {
	case ilink.QRScanned:
		return setState("scaned", nil)
	case ilink.QRNeedVerifyCode, ilink.QRVerifyBlocked:
		return setState("need_verify", nil)
	case ilink.QRScannedRedirect:
		if h := strings.TrimSpace(st.RedirectHost); h != "" {
			return setState("scaned", &h)
		}
		return setState("scaned", nil)
	case ilink.QRExpired:
		return refresh()
	case ilink.QRBoundElsewhere:
		return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, wechatQ("binding_fail_pending"), b.ID, wechatProblemBoundElsewhere, s.d.Now())
			return err
		})
	case ilink.QRConfirmed:
		return s.wechatActivate(ctx, b, cfg, st)
	}
	return nil // wait
}

func (s *Service) wechatActivate(ctx context.Context, b *wechatBinding, cfg WechatConfig, st ilink.QRStatus) error {
	if st.BotToken == "" || st.BotID == "" || st.UserID == "" {
		s.wechatSetError(ctx, b.ID, wechatProblemConnection, errors.New("微信确认结果缺少凭据"))
		return nil
	}
	if s.d.EncryptSecret == nil {
		s.wechatSetError(ctx, b.ID, wechatProblemConnection, errors.New("密钥加密服务未启用"))
		return nil
	}
	cipher, err := s.d.EncryptSecret(wechatSecretPurpose, st.BotToken)
	if err != nil {
		return fmt.Errorf("加密微信凭据: %w", err)
	}
	base := strings.TrimRight(strings.TrimSpace(st.BaseURL), "/")
	if base == "" || strings.TrimSpace(cfg.BaseURL) != "" {
		base = cfg.baseURL() // 管理员指定了中转地址时始终走中转
	}
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.d.Now()
		// 先锁住扫码中的绑定并确认它仍在扫码中：已被结束（重新获取二维码 / 取消）时什么都不做，
		// 不能先把员工原来已绑定的微信解除掉（审计 6.3-3）。
		cur, err := scanWechatBinding(tx.QueryRow(ctx, wechatQ("binding_by_id_lock"), b.ID))
		if err != nil {
			return err
		}
		if cur == nil || cur.Status != wechatStatusPending {
			return nil
		}
		if _, err := s.endActiveWechatTx(ctx, tx, b.UserID, now); err != nil {
			return err
		}
		// 沿用上一次绑定的 "微信" 会话（仍存在时）
		var conv *uuid.UUID
		var last uuid.UUID
		switch err := tx.QueryRow(ctx, wechatQ("binding_last_conversation"), b.UserID).Scan(&last); {
		case err == nil:
			conv = &last
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("读取微信会话: %w", err)
		}
		tag, err := tx.Exec(ctx, wechatQ("binding_activate"), b.ID, st.BotID, st.UserID, base, cipher, now, conv)
		if err != nil {
			return fmt.Errorf("保存微信绑定: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return s.wechatAudit(ctx, tx, b.UserID, "platform.assistant.wechat.bound", map[string]any{"bindingId": b.ID})
	})
}

func (s *Service) wechatSetError(ctx context.Context, id uuid.UUID, code string, cause error) {
	if s.d.Logger != nil && cause != nil {
		s.d.Logger.Warn("微信渠道请求失败", "bindingId", id.String(), "err", cause)
	}
	_ = s.platformWrite(context.WithoutCancel(ctx), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, wechatQ("binding_set_error"), id, code, s.d.Now())
		return err
	})
}

func (s *Service) wechatPollUpdates(ctx context.Context, b *wechatBinding) error {
	now := s.d.Now()
	if b.PausedUntil != nil && now.Before(*b.PausedUntil) {
		return nil
	}
	if s.d.DecryptSecret == nil || b.TokenCipher == "" {
		return nil
	}
	token, err := s.d.DecryptSecret(b.TokenCipher)
	if err != nil {
		s.wechatSetError(ctx, b.ID, wechatProblemConnection, fmt.Errorf("解密微信凭据: %w", err))
		return errWechatBackoff
	}
	up, err := s.d.Wechat.GetUpdates(ctx, b.BaseURL, token, b.SyncBuf)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ilink.ErrSessionExpired) {
			return s.wechatSessionExpired(ctx, b)
		}
		s.wechatSetError(ctx, b.ID, wechatProblemConnection, err)
		return errWechatBackoff
	}
	for _, m := range up.Msgs {
		res, err := s.handleWechatMessage(ctx, b, m)
		if err == nil && res.Working != nil {
			if m.ContextToken != "" {
				b.ContextToken = m.ContextToken
			}
			s.wechatStartTyping(ctx, b, token, m.Text(), *res.Working)
		}
		if err != nil {
			if ctx.Err() != nil {
				return err
			}
			// 不推进游标：下次重收，按消息 ID 去重。同一条消息连续失败达到上限就跳过它（ADR-321），不再卡住整个绑定。
			skipped, ferr := s.wechatInboundFailed(ctx, b, m, err)
			if ferr != nil {
				return errors.Join(err, ferr)
			}
			if !skipped {
				return err
			}
		}
		if m.ContextToken != "" {
			b.ContextToken = m.ContextToken
		}
	}
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, wechatQ("binding_save_cursor"), b.ID, up.Buf, s.d.Now()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, wechatQ("binding_inbound_ok"), b.ID)
		return err
	})
}

// wechatInboundSkipText 是一条消息反复处理失败被跳过时回复员工的话。
const wechatInboundSkipText = "刚才这条消息没能处理，已跳过。请换个说法再发一次，或到平台的助理对话里发送。"

// wechatInboundFailed 记一次入站消息处理失败；达到 wechatInboundMaxFailures 时登记为已处理（去重表）并回复员工，返回 true。
func (s *Service) wechatInboundFailed(ctx context.Context, b *wechatBinding, m ilink.Message, cause error) (bool, error) {
	key := wechatMsgKey(m)
	skipped := false
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, wechatQ("binding_inbound_fail"), b.ID, key).Scan(&n); err != nil {
			return fmt.Errorf("记录微信消息处理失败: %w", err)
		}
		if n < wechatInboundMaxFailures {
			return nil
		}
		now := s.d.Now()
		if _, err := tx.Exec(ctx, wechatQ("inbound_insert"), b.ID, key, now); err != nil {
			return fmt.Errorf("记录跳过的微信消息: %w", err)
		}
		if _, err := tx.Exec(ctx, wechatQ("binding_context"), b.ID, m.ContextToken, now); err != nil {
			return fmt.Errorf("保存微信会话凭据: %w", err)
		}
		bb := *b
		if m.ContextToken != "" {
			bb.ContextToken, bb.ContextAt = m.ContextToken, &now
		}
		if err := s.wechatEnqueueTx(ctx, tx, &bb, "skip:"+b.ID.String()+":"+key, "system", wechatInboundSkipText, nil); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, wechatQ("binding_inbound_ok"), b.ID); err != nil {
			return err
		}
		skipped = true
		return nil
	})
	if skipped && s.d.Logger != nil {
		s.d.Logger.Error("微信消息反复处理失败，已跳过", "bindingId", b.ID.String(), "msgKey", key, "err", cause)
	}
	return skipped, err
}

// wechatSessionExpired：第一次暂停 1 小时；暂停后仍过期则标记失效并写站内通知。
func (s *Service) wechatSessionExpired(ctx context.Context, b *wechatBinding) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.d.Now()
		if b.PausedUntil == nil {
			_, err := tx.Exec(ctx, wechatQ("binding_pause"), b.ID, now.Add(wechatSessionPause), now)
			return err
		}
		tag, err := tx.Exec(ctx, wechatQ("binding_expire"), b.ID, now)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, wechatQ("outbox_drop_binding"), b.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, agentNotifyQ("notification_insert"), s.d.NewID(), b.UserID, "system",
			"微信连接已失效，请在助理设置里重新绑定", "微信长时间没有响应，助理暂时收不到你在微信里发的消息。", []byte(`{"page":"assistant"}`), now); err != nil {
			return fmt.Errorf("写微信失效通知: %w", err)
		}
		return s.wechatAudit(ctx, tx, b.UserID, "platform.assistant.wechat.expired", map[string]any{"bindingId": b.ID})
	})
}

// wechatSendLease 是认领一条待发消息后的发送租约（期间其他实例不会再发它）。
const wechatSendLease = 2 * time.Minute

type wechatDue struct {
	task                               *uuid.UUID
	id, binding                        uuid.UUID
	attempts                           int
	text, status, base, cipher, to, ct string
	ctxAt                              *time.Time
}

// WechatDeliver 发送到期的出站消息，返回成功发送的条数（ADR-321）：
//   - 短事务认领（next_at 推到发送租约之后）并提交，网络发送在事务之外；每条的结果各用一个短事务记录；
//   - 一条出错（凭据解密失败、发送失败）只影响它自己：记失败或按退避重试，已发出的不会被回滚重发；
//   - 发送带出站记录 ID 作为 client_id，进程中断后重发时 client_id 不变；
//   - 一轮最多 wechatDeliverBudget，来不及发的放回队列，不占住调用方。
func (s *Service) WechatDeliver(ctx context.Context, limit int) (int, error) {
	if s.d.Wechat == nil {
		return 0, nil
	}
	deadline := time.Now().Add(wechatDeliverBudget)
	var list []wechatDue
	err := s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		cfg, err := loadWechatConfigTx(ctx, tx)
		if err != nil {
			return err
		}
		if !cfg.Enabled {
			_, err := tx.Exec(ctx, wechatQ("outbox_drop_all"))
			return err
		}
		now := s.d.Now()
		rows, err := tx.Query(ctx, wechatQ("outbox_due"), now, limit)
		if err != nil {
			return fmt.Errorf("读取待发微信消息: %w", err)
		}
		for rows.Next() {
			var d wechatDue
			if err := rows.Scan(&d.id, &d.attempts, &d.text, &d.binding, &d.status, &d.base, &d.cipher, &d.to, &d.ct, &d.ctxAt, &d.task); err != nil {
				rows.Close()
				return err
			}
			list = append(list, d)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		ids := make([]uuid.UUID, 0, len(list))
		for _, d := range list {
			ids = append(ids, d.id)
		}
		if len(ids) > 0 {
			if _, err := tx.Exec(ctx, wechatQ("outbox_claim"), ids, now.Add(wechatSendLease)); err != nil {
				return fmt.Errorf("认领待发微信消息: %w", err)
			}
		}
		return nil
	})
	if err != nil || len(list) == 0 {
		return 0, err
	}
	sent := 0
	var errs []error
	var held []wechatDue
	stalled := map[uuid.UUID]bool{} // 本轮有一条没送达的任务：其后的分条放回队列，保持顺序
	for i, d := range list {
		if ctx.Err() != nil || time.Now().After(deadline) {
			held = append(held, list[i:]...)
			break
		}
		if d.task != nil && stalled[*d.task] {
			held = append(held, d)
			continue
		}
		ok, err := s.wechatDeliverOne(ctx, d)
		if err != nil {
			errs = append(errs, err)
		}
		if ok {
			sent++
		} else if d.task != nil {
			stalled[*d.task] = true
		}
	}
	if len(held) > 0 {
		s.wechatReleaseOutbox(ctx, held)
	}
	return sent, errors.Join(errs...)
}

// wechatReleaseOutbox 把已认领但没来得及发的消息放回队列（下一轮立即可取）。
func (s *Service) wechatReleaseOutbox(ctx context.Context, rest []wechatDue) {
	ids := make([]uuid.UUID, 0, len(rest))
	for _, d := range rest {
		ids = append(ids, d.id)
	}
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.platformWrite(bg, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, wechatQ("outbox_release"), ids, s.d.Now())
		return err
	}); err != nil && s.d.Logger != nil {
		s.d.Logger.Warn("放回待发微信消息失败（发送租约到期后会重发）", "err", err)
	}
}

// wechatDeliverOne 在事务外发送一条已认领的消息，再用短事务记录结果；返回是否发送成功。
func (s *Service) wechatDeliverOne(ctx context.Context, d wechatDue) (bool, error) {
	now := s.d.Now()
	record := func(fn func(ctx context.Context, tx pgx.Tx) error) error {
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := s.platformWrite(bg, fn); err != nil {
			return fmt.Errorf("记录微信消息发送结果（%s）: %w", d.id, err)
		}
		return nil
	}
	end := func(status, reason string, attempt int) error {
		return record(func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, wechatQ("outbox_end"), d.id, status, reason, attempt)
			return err
		})
	}
	if d.status != wechatStatusActive || d.cipher == "" {
		return false, end("dropped", "unbound", 0)
	}
	b := wechatBinding{ContextToken: d.ct, ContextAt: d.ctxAt}
	if !b.contextFresh(now) {
		return false, end("failed", "no_context", 0)
	}
	if s.d.DecryptSecret == nil {
		return false, end("failed", "credential", 0)
	}
	token, err := s.d.DecryptSecret(d.cipher)
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("解密微信凭据失败，消息不再发送", "outboxId", d.id.String(), "err", err)
		}
		return false, end("failed", "credential", 1)
	}
	serr := s.d.Wechat.SendText(ilink.WithClientID(ctx, d.id.String()), d.base, token, d.to, d.ct, d.text)
	if serr != nil {
		if ctx.Err() != nil {
			s.wechatReleaseOutbox(ctx, []wechatDue{d})
			return false, nil
		}
		if s.d.Logger != nil {
			s.d.Logger.Warn("发送微信消息失败", "outboxId", d.id.String(), "attempt", d.attempts+1, "err", serr)
		}
		reason := truncRunes(serr.Error(), 300)
		if d.attempts+1 >= wechatMaxAttempts {
			return false, end("failed", reason, 1)
		}
		return false, record(func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, wechatQ("outbox_retry"), d.id, s.d.Now().Add(wechatRetryBackoff[d.attempts]), reason)
			return err
		})
	}
	if d.task != nil {
		s.wechatStopTyping(*d.task) // 回复已发出：取消"正在输入"
	}
	return true, record(func(ctx context.Context, tx pgx.Tx) error {
		at := s.d.Now()
		if _, err := tx.Exec(ctx, wechatQ("outbox_sent"), d.id, at); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, wechatQ("binding_outbound_at"), d.binding, at)
		return err
	})
}

// wechatCleanup 删除 7 天前的入站去重与已结束的出站记录。
func (s *Service) wechatCleanup(ctx context.Context) error {
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, wechatQ("cleanup"), s.d.Now().Add(-wechatRetention))
		if err == nil { // 微信待确认登记（ADR-390）同样保留 7 天
			_, err = tx.Exec(ctx, wechatConfirmQ("cleanup"), s.d.Now().Add(-wechatRetention))
		}
		return err
	})
}

// WechatWorker 是微信渠道的后台循环。
type WechatWorker struct {
	svc   *Service
	owner string
	log   *slog.Logger

	mu      sync.Mutex
	pollers map[uuid.UUID]wechatPoller
	gen     uint64
}

// NewWechatWorker 创建 worker；owner 是本实例的租约标识。
func NewWechatWorker(s *Service, owner string) *WechatWorker {
	log := s.d.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &WechatWorker{svc: s, owner: owner, log: log, pollers: map[uuid.UUID]wechatPoller{}}
}

// Run 运行到 ctx 取消；退出时停止全部轮询并释放租约。
func (w *WechatWorker) Run(ctx context.Context) error {
	t := time.NewTicker(wechatWorkerTick)
	defer t.Stop()
	lastCleanup := time.Time{}
	run.Go(ctx, "wechat-deliver", func(c context.Context) error {
		w.deliverLoop(c)
		return nil
	}, func(_ string, err error) {
		w.log.Error("微信投递循环异常退出", "err", err)
	})
	defer func() {
		w.svc.wechatStopAllTyping()
		w.stopAll()
		w.svc.wechatReleaseAll(context.WithoutCancel(ctx), w.owner)
	}()
	for {
		w.tick(ctx)
		if time.Since(lastCleanup) > time.Hour {
			if err := w.svc.wechatCleanup(ctx); err != nil && ctx.Err() == nil {
				w.log.Warn("清理微信渠道记录失败", "err", err)
			}
			lastCleanup = time.Now()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (w *WechatWorker) tick(ctx context.Context) {
	cfg, err := w.svc.wechatConfig(ctx)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Warn("读取微信渠道设置失败", "err", err)
		}
		return
	}
	if !cfg.Enabled || w.svc.d.Wechat == nil {
		if w.stopAll() > 0 {
			w.svc.wechatReleaseAll(ctx, w.owner)
		}
		return // 关闭时待发消息由投递循环丢弃
	}
	ids, err := w.svc.WechatClaim(ctx, w.owner, wechatMaxClaim)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Warn("认领微信绑定失败", "err", err)
		}
		return
	}
	w.sync(ctx, ids)
}

// deliverLoop 独立于认领 / 续约循环投递出站消息：慢的发送不会拖住租约续约（审计 6.3-2）。
func (w *WechatWorker) deliverLoop(ctx context.Context) {
	t := time.NewTicker(wechatWorkerTick)
	defer t.Stop()
	for {
		if _, err := w.svc.WechatDeliver(ctx, 50); err != nil && ctx.Err() == nil {
			w.log.Warn("发送微信消息失败", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sync 为新认领的绑定启动轮询协程，停止不再持有的。
func (w *WechatWorker) sync(ctx context.Context, ids []uuid.UUID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	keep := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
		if _, ok := w.pollers[id]; ok {
			continue
		}
		pctx, cancel := context.WithCancel(ctx)
		w.gen++
		gen := w.gen
		w.pollers[id] = wechatPoller{cancel: cancel, gen: gen}
		run.Go(pctx, "wechat-poll", func(c context.Context) error {
			defer w.forget(id, gen)
			w.pollLoop(c, id)
			return nil
		}, func(_ string, err error) {
			w.log.Error("微信轮询异常退出", "bindingId", id.String(), "err", err)
		})
	}
	for id, p := range w.pollers {
		if !keep[id] {
			p.cancel()
			delete(w.pollers, id)
		}
	}
}

// forget 在轮询协程退出时移除登记；只移除同一代次的（旧协程退出时不取消同一绑定新启动的轮询，审计 6.3-12）。
func (w *WechatWorker) forget(id uuid.UUID, gen uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if p, ok := w.pollers[id]; ok && p.gen == gen {
		p.cancel()
		delete(w.pollers, id)
	}
}

func (w *WechatWorker) stopAll() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(w.pollers)
	for id, p := range w.pollers {
		p.cancel()
		delete(w.pollers, id)
	}
	return n
}

// pollLoop 持续轮询一个绑定，直到绑定结束、租约丢失或 ctx 取消。出错时按 wechatPollBackoff 退避（5→60 秒）。
func (w *WechatWorker) pollLoop(ctx context.Context, id uuid.UUID) {
	fails := 0
	sleep := func(d time.Duration) bool {
		if d <= 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	for ctx.Err() == nil {
		b, _, err := w.svc.loadWechatBinding(ctx, id)
		if err != nil || b == nil || (b.Status != wechatStatusPending && b.Status != wechatStatusActive) || b.LeaseOwner != w.owner {
			if err != nil && ctx.Err() == nil {
				w.log.Warn("读取微信绑定失败", "bindingId", id.String(), "err", err)
			}
			return
		}
		start := time.Now()
		err = w.svc.wechatPollOnce(ctx, id)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !errors.Is(err, errWechatBackoff) {
				w.log.Warn("处理微信消息失败", "bindingId", id.String(), "err", err)
			}
			fails++
			if !sleep(wechatPollBackoff(fails)) {
				return
			}
			continue
		}
		fails = 0
		// 长轮询立即返回（暂停中、扫码状态变化）时稍等，避免空转
		if time.Since(start) < time.Second && !sleep(time.Second) {
			return
		}
		if b.PausedUntil != nil && time.Now().Before(*b.PausedUntil) && !sleep(wechatPollErrBackoff*6) {
			return
		}
	}
}
