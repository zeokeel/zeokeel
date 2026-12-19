package platform

import (
	"context"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 微信"对方正在输入"（第 21.12.5 节，ADR-322；协议同官方插件 @tencent-weixin/openclaw-weixin 2.4.10）：
//   - 收到员工消息并交给助理处理（新建任务或回答追问）后，先取该微信用户的 typing_ticket，再发 status=1，
//     处理期间每 wechatTypingInterval（5 秒）续发；
//   - 任务离开执行（完成、失败、取消、等待确认 / 回答）或回复已发出时发 status=2 取消；
//   - typing_ticket 按微信用户缓存在本进程内存：成功后 24 小时内随机时刻刷新；失败从 2 秒起倍增退避，上限 1 小时，
//     失败但有旧 ticket 时沿用；没有 ticket 时不发送；
//   - "/" 开头的指令不触发；typing 出错只记日志，不影响回复。

// wechatTypingInterval 是"正在输入"的续发间隔（测试可调小）。
var wechatTypingInterval = 5 * time.Second

const (
	wechatTicketTTL      = 24 * time.Hour
	wechatTicketRetryMin = 2 * time.Second
	wechatTicketRetryMax = time.Hour
	// wechatTypingMax 是一次"正在输入"的最长时长（兜底，正常由任务状态结束）。
	wechatTypingMax = 2 * time.Hour
)

// wechatTicketEntry 是一个微信用户的 typing_ticket 缓存。
type wechatTicketEntry struct {
	ticket string
	nextAt time.Time     // 下次需要刷新的时间
	delay  time.Duration // 当前失败退避（成功后清零）
}

func (c *wechatTicketEntry) ok(now time.Time, ticket string) {
	c.ticket, c.delay = ticket, 0
	c.nextAt = now.Add(time.Duration(rand.Int64N(int64(wechatTicketTTL))))
}

func (c *wechatTicketEntry) fail(now time.Time) {
	if c.delay <= 0 {
		c.delay = wechatTicketRetryMin
	} else {
		c.delay = min(c.delay*2, wechatTicketRetryMax)
	}
	c.nextAt = now.Add(c.delay)
}

type wechatTypingSession struct {
	cancel context.CancelFunc
	gen    uint64
}

type wechatTypingHub struct {
	mu      sync.Mutex
	tickets map[string]*wechatTicketEntry // 微信用户 ID → ticket
	active  map[uuid.UUID]wechatTypingSession
	gen     uint64
}

// bounded: 按 *Service 实例一项（进程内只有一个 Service）。
var wechatTypingHubs sync.Map // *Service -> *wechatTypingHub

func (s *Service) wechatTyping() *wechatTypingHub {
	if v, ok := wechatTypingHubs.Load(s); ok {
		return v.(*wechatTypingHub)
	}
	h := &wechatTypingHub{tickets: map[string]*wechatTicketEntry{}, active: map[uuid.UUID]wechatTypingSession{}}
	v, _ := wechatTypingHubs.LoadOrStore(s, h)
	return v.(*wechatTypingHub)
}

// wechatTicket 返回该微信用户的 typing_ticket（按缓存规则刷新；取不到时返回旧值或空）。
func (s *Service) wechatTicket(ctx context.Context, base, token, user, contextToken string) string {
	h := s.wechatTyping()
	now := time.Now()
	h.mu.Lock()
	c := h.tickets[user]
	if c == nil {
		c = &wechatTicketEntry{}
		h.tickets[user] = c
	}
	if !c.nextAt.IsZero() && now.Before(c.nextAt) {
		t := c.ticket
		h.mu.Unlock()
		return t
	}
	h.mu.Unlock()
	ticket, err := s.d.Wechat.GetConfig(ctx, base, token, user, contextToken)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil || ticket == "" {
		if err != nil && s.d.Logger != nil {
			s.d.Logger.Warn("读取微信输入状态凭据失败", "err", err)
		}
		c.fail(now)
		return c.ticket
	}
	c.ok(now, ticket)
	return ticket
}

// wechatStartTyping 为该任务显示"正在输入"并在后台续发，直到任务离开执行或被 wechatStopTyping 取消。
func (s *Service) wechatStartTyping(ctx context.Context, b *wechatBinding, token, text string, taskID uuid.UUID) {
	if s.d.Wechat == nil || taskID == uuid.Nil || strings.HasPrefix(strings.TrimSpace(text), "/") || b.WechatUserID == "" {
		return
	}
	ticket := s.wechatTicket(ctx, b.BaseURL, token, b.WechatUserID, b.ContextToken)
	if ticket == "" {
		return
	}
	h := s.wechatTyping()
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wechatTypingMax)
	h.mu.Lock()
	if old, ok := h.active[taskID]; ok {
		old.cancel()
	}
	h.gen++
	gen := h.gen
	h.active[taskID] = wechatTypingSession{cancel: cancel, gen: gen}
	h.mu.Unlock()
	base, user := b.BaseURL, b.WechatUserID
	send := func(c context.Context, status int) {
		sctx, scancel := context.WithTimeout(c, 10*time.Second)
		defer scancel()
		if err := s.d.Wechat.SendTyping(sctx, base, token, user, ticket, status); err != nil && s.d.Logger != nil {
			s.d.Logger.Debug("发送微信输入状态失败", "taskId", taskID.String(), "status", status, "err", err)
		}
	}
	run.Go(tctx, "wechat-typing", func(c context.Context) error {
		defer func() {
			h.mu.Lock()
			if cur, ok := h.active[taskID]; ok && cur.gen == gen {
				delete(h.active, taskID)
			}
			h.mu.Unlock()
			cancel()
			send(context.WithoutCancel(c), ilink.TypingCancel)
		}()
		t := time.NewTicker(wechatTypingInterval)
		defer t.Stop()
		for {
			if !s.wechatTaskBusy(c, taskID) {
				return nil
			}
			send(c, ilink.TypingStart)
			select {
			case <-c.Done():
				return nil
			case <-t.C:
			}
		}
	}, func(_ string, err error) {
		if s.d.Logger != nil {
			s.d.Logger.Error("微信输入状态协程异常", "taskId", taskID.String(), "err", err)
		}
	})
}

// wechatTaskBusy 报告任务是否仍在排队或执行（等待确认 / 回答、终态都算结束）。
func (s *Service) wechatTaskBusy(ctx context.Context, taskID uuid.UUID) bool {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	t, err := s.GetTask(cctx, taskID)
	if err != nil {
		return ctx.Err() == nil && !agentIsTerminalErr(err) // 读库暂时失败：继续显示；任务不存在：结束
	}
	return t.State == TaskQueued || t.State == TaskRunning
}

// wechatStopTyping 取消该任务的"正在输入"（回复已发出时调用；本进程内）。
func (s *Service) wechatStopTyping(taskID uuid.UUID) {
	h := s.wechatTyping()
	h.mu.Lock()
	sess, ok := h.active[taskID]
	h.mu.Unlock()
	if ok {
		sess.cancel()
	}
}

// wechatStopAllTyping 取消本进程全部"正在输入"（微信 worker 退出时）。
func (s *Service) wechatStopAllTyping() {
	h := s.wechatTyping()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, sess := range h.active {
		sess.cancel()
	}
}
