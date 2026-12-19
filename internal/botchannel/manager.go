package botchannel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/outbound/imbot"
	"github.com/zeokeel/zeokeel/internal/run"
)

// Deps 是渠道层的依赖（由 cmd/zeokeel 注入）。
type Deps struct {
	Channels ChannelSource
	Creds    CredentialSource
	Answerer BotAnswerer
	Status   StatusSink
	Leases   Leases // 可空：单实例
	Factory  BotFactory
}

// Manager 维持全部启用渠道的连接（ADR-398）。
type Manager struct {
	d Deps
	o Options

	mu      sync.Mutex
	runners map[uuid.UUID]*runner
}

// New 创建渠道管理器。
func New(d Deps, o Options) *Manager {
	return &Manager{d: d, o: o.withDefaults(), runners: map[uuid.UUID]*runner{}}
}

// Run 每隔 SyncInterval 同步一次启用的渠道并续约，直到 ctx 取消；退出时断开全部连接并释放租约。
func (m *Manager) Run(ctx context.Context) error {
	t := time.NewTicker(m.o.SyncInterval)
	defer t.Stop()
	defer m.stopAll()
	for {
		m.sync(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (m *Manager) stopAll() {
	m.mu.Lock()
	rs := make([]*runner, 0, len(m.runners))
	ids := make([]uuid.UUID, 0, len(m.runners))
	for id, r := range m.runners {
		rs = append(rs, r)
		ids = append(ids, id)
	}
	m.runners = map[uuid.UUID]*runner{}
	m.mu.Unlock()
	for _, r := range rs {
		r.stop()
	}
	if m.d.Leases != nil && len(ids) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := m.d.Leases.Release(ctx, ids, m.o.InstanceID); err != nil {
			m.o.Logger.Warn("释放机器人渠道租约失败", "err", err)
		}
	}
}

// sync 读取启用的渠道、认领租约，按需启动、重启或停止连接。读取某类渠道失败时保留该类已有的连接。
func (m *Manager) sync(ctx context.Context) {
	want := map[uuid.UUID]Channel{}
	loaded := map[string]bool{}
	var ids []uuid.UUID
	for _, kind := range Kinds {
		chs, err := m.d.Channels.Channels(ctx, kind)
		if err != nil {
			if ctx.Err() == nil {
				m.o.Logger.Warn("读取机器人渠道失败", "kind", kind, "err", err)
			}
			continue
		}
		loaded[kind] = true
		for _, c := range chs {
			want[c.ID] = c
			ids = append(ids, c.ID)
		}
	}
	claimed := map[uuid.UUID]bool{}
	if m.d.Leases == nil {
		for _, id := range ids {
			claimed[id] = true
		}
	} else if len(ids) > 0 {
		got, err := m.d.Leases.Claim(ctx, ids, m.o.InstanceID, m.o.Now().Add(m.o.LeaseTTL))
		if err != nil {
			if ctx.Err() == nil {
				m.o.Logger.Warn("认领机器人渠道失败", "err", err)
			}
			return // 保持现状，下次再试（租约 60 秒，足够覆盖几次失败）
		}
		for _, id := range got {
			claimed[id] = true
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range m.runners {
		_, stillWanted := want[id]
		if (loaded[r.ch.Kind] && !stillWanted) || (stillWanted && !claimed[id]) {
			delete(m.runners, id)
			r.stop()
		}
	}
	for id := range claimed {
		ch := want[id]
		cred, cerr := m.d.Creds.Credentials(ctx, ch)
		if ctx.Err() != nil {
			return
		}
		fp := fingerprint(ch, cred, cerr)
		if r := m.runners[id]; r != nil {
			if r.fp == fp {
				continue
			}
			r.stop() // 配置或凭据变了：按新配置重连
		}
		r := m.newRunner(ctx, ch, cred, cerr, fp)
		m.runners[id] = r
	}
}

// fingerprint 概括影响连接的全部内容；变化时重连。
func fingerprint(ch Channel, cred Credentials, cerr error) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	errText := ""
	if cerr != nil {
		errText = cerr.Error()
	}
	_ = enc.Encode([]any{ch.Kind, ch.BotID, ch.UpdatedAt.UnixNano(), sortedMap(ch.Config), sortedMap(ch.Secrets), cred, errText})
	return hex.EncodeToString(h.Sum(nil))
}

func sortedMap(m map[string]string) [][2]string {
	out := make([][2]string, 0, len(m))
	for k, v := range m {
		out = append(out, [2]string{k, v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// runner 维持一个渠道的连接。
type runner struct {
	m       *Manager
	ch      Channel
	cred    Credentials
	credErr error
	fp      string
	cancel  context.CancelFunc
	done    chan struct{}
	kick    chan struct{}

	mu        sync.Mutex
	status    string
	lastErr   string
	changed   chan struct{}
	attempt   context.CancelFunc
	restarted bool
}

func (m *Manager) newRunner(parent context.Context, ch Channel, cred Credentials, cerr error, fp string) *runner {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	r := &runner{m: m, ch: ch, cred: cred, credErr: cerr, fp: fp, cancel: cancel, done: make(chan struct{}),
		kick: make(chan struct{}, 1), changed: make(chan struct{})}
	run.Go(ctx, "botchannel-"+ch.Kind, func(ctx context.Context) error {
		defer close(r.done)
		r.loop(ctx)
		return nil
	}, func(name string, err error) {
		m.o.Logger.Error("机器人渠道连接异常退出", "name", name, "err", err)
	})
	return r
}

func (r *runner) stop() {
	r.cancel()
	<-r.done
}

// set 记录状态并通知等待者；与上次不同时写回 bot_channel。
func (r *runner) set(ctx context.Context, status, msg string) {
	r.mu.Lock()
	same := r.status == status && r.lastErr == msg
	r.status, r.lastErr = status, msg
	close(r.changed)
	r.changed = make(chan struct{})
	r.mu.Unlock()
	if same || ctx.Err() != nil {
		return
	}
	if err := r.m.d.Status.SetStatus(ctx, r.ch.ID, status, msg); err != nil && ctx.Err() == nil {
		r.m.o.Logger.Warn("写回机器人渠道状态失败", "channel", r.ch.ID, "err", err)
	}
}

func (r *runner) state() (string, string, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status, r.lastErr, r.changed
}

// restart 立即断开并重连（"测试连接"），退避归零。
func (r *runner) restart() {
	r.mu.Lock()
	r.restarted = true
	if r.attempt != nil {
		r.attempt()
	}
	r.mu.Unlock()
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

func (r *runner) loop(ctx context.Context) {
	o := r.m.o
	sess := newSession(ctx, r.ch, r.m.d.Answerer, o, func(name string, fn func(context.Context)) {
		run.Go(ctx, name, func(ctx context.Context) error { fn(ctx); return nil },
			func(name string, err error) { o.Logger.Error("机器人回答异常", "name", name, "err", err) })
	})
	backoff := o.BackoffMin
	for {
		if ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		r.restarted = false
		r.mu.Unlock()
		var err error
		var connectedAt atomic.Int64
		if r.credErr != nil {
			err = r.credErr
		} else {
			if st, _, _ := r.state(); st != StatusError {
				r.set(ctx, StatusPending, "")
			}
			var bot imbot.Bot
			bot, err = r.m.d.Factory(r.ch, r.cred)
			if err == nil {
				actx, acancel := context.WithCancel(ctx)
				r.mu.Lock()
				r.attempt = acancel
				r.mu.Unlock()
				err = bot.Run(actx, func() {
					connectedAt.Store(o.Now().UnixNano())
					backoff = o.BackoffMin
					r.set(ctx, StatusConnected, "")
				}, sess.onMessage)
				acancel()
				r.mu.Lock()
				r.attempt = nil
				r.mu.Unlock()
			}
		}
		if ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		restarted := r.restarted
		r.mu.Unlock()
		if restarted { // 测试连接触发的重连：立即重试
			select {
			case <-r.kick:
			default:
			}
			backoff = o.BackoffMin
			if r.credErr == nil {
				continue
			}
		}
		if at := connectedAt.Load(); at != 0 && o.Now().Sub(time.Unix(0, at)) >= o.StableAfter {
			backoff = o.BackoffMin
		}
		if err == nil {
			err = errors.New("连接意外结束")
		}
		r.set(ctx, StatusError, friendlyError(r.ch.Kind, err))
		wait := backoff + time.Duration(rand.Int64N(int64(backoff)/5+1))
		if errors.Is(err, imbot.ErrAuth) || r.credErr != nil {
			wait = o.BackoffMax // 凭据问题：等管理员修改（改了会按新配置立即重连）
		}
		backoff *= 2
		if backoff > o.BackoffMax {
			backoff = o.BackoffMax
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-r.kick:
			t.Stop()
			backoff = o.BackoffMin
		case <-t.C:
		}
	}
}

// bounded: 只读常量表，初始化后不再写入。
var kindTitle = map[string]string{KindWeCom: "企业微信", KindFeishu: "飞书", KindDingTalk: "钉钉"}

// friendlyError 把断开原因写成管理员看得懂的话（ADR-398）。
func friendlyError(kind string, err error) string {
	title := kindTitle[kind]
	switch {
	case errors.Is(err, ErrNoCredentials):
		switch kind {
		case KindWeCom:
			return "还没有填写企业微信智能机器人的 BotID 和 Secret：请在机器人的企业微信渠道里填写。"
		default:
			return "还没有选择或配置" + title + "应用：请到「登录方式」展开" + title + "填写应用凭据，再在渠道里选择它。"
		}
	case errors.Is(err, imbot.ErrAuth):
		switch kind {
		case KindWeCom:
			return "企业微信智能机器人的 BotID 或 Secret 不对，或机器人没有开启「API 模式（长连接）」。"
		case KindFeishu:
			return "飞书应用的 App ID 或 App Secret 不对，或应用没有开启「使用长连接接收事件」。"
		default:
			return "钉钉应用的 Client ID 或 Client Secret 不对，或机器人没有选择「Stream 模式」。"
		}
	case errors.Is(err, imbot.ErrKicked):
		return "同一个企业微信机器人在别处建立了连接（同一时间只能有一处），稍后自动重连；如果反复出现，请检查是否有其他系统在使用这个机器人。"
	case errors.Is(err, imbot.ErrStale):
		return "长时间没有收到" + title + "的心跳，正在重新连接。"
	case errors.Is(err, imbot.ErrClosed):
		return title + "关闭了连接，正在重新连接。"
	}
	var ne net.Error
	if errors.As(err, &ne) || strings.Contains(err.Error(), "dial") || strings.Contains(err.Error(), "连接") {
		return "连不上" + title + "的服务器，请检查平台服务器能否访问外网。（" + truncate(err.Error(), 120) + "）"
	}
	return "连接" + title + "出错：" + truncate(err.Error(), 160)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// TestResult 是"测试连接"的结果。
type TestResult struct {
	OK      bool   `json:"ok"`
	Status  string `json:"status"` // connected / error / pending / off
	Message string `json:"message"`
}

// Test 测试一个渠道的连接（ADR-398）：在本实例运行时立即重连并等待结果；否则用当前凭据单独握手一次。
func (m *Manager) Test(ctx context.Context, channelID uuid.UUID) TestResult {
	ctx, cancel := context.WithTimeout(ctx, m.o.TestTimeout)
	defer cancel()
	m.mu.Lock()
	r := m.runners[channelID]
	m.mu.Unlock()
	if r != nil {
		return r.test(ctx)
	}
	ch, ok, err := m.findChannel(ctx, channelID)
	if err != nil {
		return TestResult{Status: StatusError, Message: "读取渠道配置失败，请稍后再试。"}
	}
	if !ok {
		return TestResult{Status: "off", Message: "渠道还没有启用（或机器人已停用）：启用后会自动连接。"}
	}
	cred, err := m.d.Creds.Credentials(ctx, ch)
	if err != nil {
		return TestResult{Status: StatusError, Message: friendlyError(ch.Kind, err)}
	}
	bot, err := m.d.Factory(ch, cred)
	if err != nil {
		return TestResult{Status: StatusError, Message: friendlyError(ch.Kind, err)}
	}
	pctx, pcancel := context.WithCancel(ctx)
	defer pcancel()
	var ready atomic.Bool
	err = bot.Run(pctx, func() { ready.Store(true); pcancel() }, nil)
	if ready.Load() {
		return TestResult{OK: true, Status: StatusConnected, Message: "连接成功。"}
	}
	if err == nil {
		err = ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return TestResult{Status: StatusError, Message: "连接" + kindTitle[ch.Kind] + "超时，请检查平台服务器能否访问外网。"}
	}
	return TestResult{Status: StatusError, Message: friendlyError(ch.Kind, err)}
}

func (r *runner) test(ctx context.Context) TestResult {
	if r.credErr != nil {
		return TestResult{Status: StatusError, Message: friendlyError(r.ch.Kind, r.credErr)}
	}
	_, _, changed := r.state()
	r.restart()
	for {
		select {
		case <-ctx.Done():
			st, msg, _ := r.state()
			if st == StatusConnected {
				return TestResult{OK: true, Status: st, Message: "连接成功。"}
			}
			if msg == "" {
				msg = "还在连接中，请稍后刷新查看。"
			}
			return TestResult{Status: StatusPending, Message: msg}
		case <-changed:
			st, msg, next := r.state()
			switch st {
			case StatusConnected:
				return TestResult{OK: true, Status: st, Message: "连接成功。"}
			case StatusError:
				return TestResult{Status: st, Message: msg}
			}
			changed = next
		}
	}
}

func (m *Manager) findChannel(ctx context.Context, id uuid.UUID) (Channel, bool, error) {
	for _, kind := range Kinds {
		chs, err := m.d.Channels.Channels(ctx, kind)
		if err != nil {
			return Channel{}, false, fmt.Errorf("读取机器人渠道: %w", err)
		}
		for _, c := range chs {
			if c.ID == id {
				return c, true, nil
			}
		}
	}
	return Channel{}, false, nil
}

// Running 报告渠道是否由本实例连接，以及当前状态。
func (m *Manager) Running(id uuid.UUID) (bool, string, string) {
	m.mu.Lock()
	r := m.runners[id]
	m.mu.Unlock()
	if r == nil {
		return false, "", ""
	}
	st, msg, _ := r.state()
	return true, st, msg
}
