package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 微信 ClawBot 渠道（第 21.12.5 节，ADR-303～306）：员工扫码把个人助理绑定到自己的微信，在微信里双向对话；
// 协议客户端是 internal/outbound/ilink（cmd/zeokeel 注入 Deps.Wechat）。本文件：设置、绑定数据与能力；
// 收消息见 agent_wechat_inbound.go，回复与提醒见 agent_wechat_notify.go，轮询与投递见 agent_wechat_worker.go。

//go:embed agent_wechat.sql
var agentWechatSQLText string

var agentWechatSQL = parseNamedSQL(agentWechatSQLText)

func wechatQ(name string) string { return namedQ(agentWechatSQL, "agent_wechat.sql", name) }

const (
	SettingAgentWechat = "agent.wechat"

	wechatSecretPurpose = "agent_wechat"
	wechatQRTTL         = 5 * time.Minute
	wechatMaxQRRefresh  = 3
	wechatContextTTL    = 24 * time.Hour
	wechatConvTitle     = "微信"

	// 绑定状态与问题（视图）。
	wechatStatusPending = "pending"
	wechatStatusActive  = "active"
	wechatStatusExpired = "expired"
	wechatStatusUnbound = "unbound"

	wechatProblemQRExpired      = "qr_expired"
	wechatProblemBoundElsewhere = "bound_elsewhere"
	wechatProblemSession        = "session_expired"
	wechatProblemNeedMessage    = "need_message"
	wechatProblemConnection     = "connection"
)

// WechatAPI 是微信 ClawBot 协议（*ilink.Client 满足；cmd/zeokeel 注入，测试用桩）。
type WechatAPI interface {
	GetBotQRCode(ctx context.Context, baseURL string) (ilink.QRCode, error)
	GetQRCodeStatus(ctx context.Context, baseURL, qrcode string) (ilink.QRStatus, error)
	GetUpdates(ctx context.Context, baseURL, token, buf string) (ilink.Updates, error)
	SendText(ctx context.Context, baseURL, token, toUserID, contextToken, text string) error
	// GetConfig 返回该微信用户的 typing_ticket；SendTyping 发送 / 取消"对方正在输入"（ADR-322）。
	GetConfig(ctx context.Context, baseURL, token, ilinkUserID, contextToken string) (string, error)
	SendTyping(ctx context.Context, baseURL, token, ilinkUserID, ticket string, status int) error
}

// WechatConfig 是设置 agent.wechat 的值；未设置时关闭。
type WechatConfig struct {
	Enabled bool   `json:"enabled"`
	BaseURL string `json:"baseUrl"`
}

func (c WechatConfig) baseURL() string {
	if b := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/"); b != "" {
		return b
	}
	return ilink.DefaultBaseURL
}

func loadWechatConfigTx(ctx context.Context, tx pgx.Tx) (WechatConfig, error) {
	var cfg WechatConfig
	raw, err := store.GetSetting(ctx, tx, SettingAgentWechat)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return cfg, nil
	case err != nil:
		return cfg, fmt.Errorf("读取设置 %s: %w", SettingAgentWechat, err)
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, fmt.Errorf("解析设置 %s: %w", SettingAgentWechat, err)
	}
	return cfg, nil
}

func (s *Service) wechatConfig(ctx context.Context) (WechatConfig, error) {
	var cfg WechatConfig
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		cfg, err = loadWechatConfigTx(ctx, tx)
		return err
	})
	return cfg, err
}

// wechatBinding 是 agent_wechat_binding 的一行。
type wechatBinding struct {
	ID             uuid.UUID
	UserID         uuid.UUID
	Status         string
	QRCode         string
	QRURL          string
	QRExpiresAt    *time.Time
	QRRefreshes    int
	QRState        string
	PollHost       string
	BotID          string
	WechatUserID   string
	BaseURL        string
	TokenCipher    string
	SyncBuf        string
	ContextToken   string
	ContextAt      *time.Time
	ConversationID *uuid.UUID
	Notify         bool
	PausedUntil    *time.Time
	LastError      string
	LastInboundAt  *time.Time
	LastOutboundAt *time.Time
	LeaseOwner     string
	LeaseUntil     *time.Time
	CreatedAt      time.Time
	BoundAt        *time.Time
}

func scanWechatBinding(row pgx.Row) (*wechatBinding, error) {
	var b wechatBinding
	err := row.Scan(&b.ID, &b.UserID, &b.Status, &b.QRCode, &b.QRURL, &b.QRExpiresAt, &b.QRRefreshes, &b.QRState,
		&b.PollHost, &b.BotID, &b.WechatUserID, &b.BaseURL, &b.TokenCipher,
		&b.SyncBuf, &b.ContextToken, &b.ContextAt, &b.ConversationID, &b.Notify, &b.PausedUntil, &b.LastError,
		&b.LastInboundAt, &b.LastOutboundAt, &b.LeaseOwner, &b.LeaseUntil, &b.CreatedAt, &b.BoundAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取微信绑定: %w", err)
	}
	return &b, nil
}

// contextFresh 报告是否有 24 小时内的 context_token（主动推送的前提）。
func (b *wechatBinding) contextFresh(now time.Time) bool {
	return b.ContextToken != "" && b.ContextAt != nil && now.Sub(*b.ContextAt) < wechatContextTTL
}

// wechatAvailable 报告员工侧是否可用：管理员已开启、助理已启用、已接入协议客户端。
func (s *Service) wechatAvailable(cfg WechatConfig) bool {
	return cfg.Enabled && !s.AssistantDisabled() && s.d.Wechat != nil
}

// ---------- 视图 ----------

func (s *Service) wechatBindingView(ctx context.Context, tx pgx.Tx, b *wechatBinding) (map[string]any, error) {
	if b == nil {
		return nil, nil
	}
	now := s.d.Now()
	v := map[string]any{"status": b.Status, "notify": b.Notify}
	switch b.Status {
	case wechatStatusPending:
		v["qrUrl"] = b.QRURL
		v["qrState"] = b.QRState
		if b.QRExpiresAt != nil {
			v["qrExpiresAt"] = b.QRExpiresAt.UTC().Format(time.RFC3339)
		}
	case wechatStatusActive:
		switch {
		case b.LastError == wechatProblemSession:
			v["problem"] = wechatProblemSession
		case b.LastError != "":
			v["problem"] = wechatProblemConnection
		default:
			var undelivered bool
			if err := tx.QueryRow(ctx, wechatQ("binding_last_undelivered"), b.ID, b.ContextAt).Scan(&undelivered); err != nil {
				return nil, fmt.Errorf("读取微信送达情况: %w", err)
			}
			if undelivered && !b.contextFresh(now) {
				v["problem"] = wechatProblemNeedMessage
			}
		}
	case wechatStatusExpired:
		v["problem"] = wechatProblemSession
	case wechatStatusUnbound:
		// 扫码未完成而结束：显示原因；主动解除绑定的不再显示。
		if b.LastError != wechatProblemQRExpired && b.LastError != wechatProblemBoundElsewhere {
			return nil, nil
		}
		v["status"] = "none"
		v["problem"] = b.LastError
	}
	for k, t := range map[string]*time.Time{"boundAt": b.BoundAt, "lastInboundAt": b.LastInboundAt, "lastOutboundAt": b.LastOutboundAt} {
		if t != nil && b.Status == wechatStatusActive {
			v[k] = t.UTC().Format(time.RFC3339)
		}
	}
	return v, nil
}

func (s *Service) wechatMyView(ctx context.Context, tx pgx.Tx, user uuid.UUID) (map[string]any, error) {
	cfg, err := loadWechatConfigTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	b, err := scanWechatBinding(tx.QueryRow(ctx, wechatQ("binding_of_user"), user))
	if err != nil {
		return nil, err
	}
	view, err := s.wechatBindingView(ctx, tx, b)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"available": s.wechatAvailable(cfg)}
	if view != nil {
		out["binding"] = view
	}
	return out, nil
}

// ---------- 能力 ----------

const wechatBindingSchema = `{"type":"object","properties":{` +
	`"status":{"type":"string","enum":["pending","active","expired","none"]},"notify":{"type":"boolean"},` +
	`"qrUrl":{"type":"string"},"qrState":{"type":"string"},"qrExpiresAt":{"type":"string"},` +
	`"boundAt":{"type":"string"},"lastInboundAt":{"type":"string"},"lastOutboundAt":{"type":"string"},` +
	`"problem":{"type":"string","enum":["qr_expired","bound_elsewhere","session_expired","need_message","connection"]}},"required":["status"]}`

func (s *Service) assistantWechatSpecs() []contract.CapabilitySpec {
	myOut := outSchema(`"available":{"type":"boolean"},"binding":`+wechatBindingSchema, "available")
	get := querySpec("platform.assistant.wechat.get", "我的微信助理",
		"读取本人的微信 ClawBot 绑定状态：是否可用（管理员已开启）、扫码中的二维码与进度、已绑定时间与提醒开关、连接问题。", "",
		myOut, s.wechatGet, ex("读取微信绑定状态", `{}`, ""))
	uiOnly(&get)

	bind := mutationSpec("platform.assistant.wechat.bind", "绑定微信",
		"为本人申请微信 ClawBot 绑定二维码（5 分钟有效，过期自动换新）。员工用微信扫码并在手机上确认后，即可在微信里和自己的助理对话；"+
			"已绑定的微信在新二维码确认后才被替换。渠道未开启时返回 unavailable。",
		contract.RiskLow, false, "", myOut, nil, s.wechatBind, ex("申请绑定二维码", `{}`, ""))
	bind.Scopes = []string{"platform:write"}
	uiOnly(&bind)

	update := mutationSpec("platform.assistant.wechat.update", "微信提醒设置",
		"开启或关闭 \"在微信里提醒我\"：助理在等你、任务结果同时推到微信。未绑定时不做任何修改。",
		contract.RiskLow, false, prop("notify", `{"type":"boolean"}`), myOut, []string{"notify"}, s.wechatUpdate,
		ex("关闭微信提醒", `{"notify":false}`, ""))
	update.Scopes = []string{"platform:write"}
	uiOnly(&update)

	unbind := mutationSpec("platform.assistant.wechat.unbind", "解除微信绑定",
		"解除本人的微信绑定并清除凭据（扫码中的也一并取消）；微信里的消息不再转给助理。未绑定时不做任何修改。",
		contract.RiskLow, false, "", myOut, nil, s.wechatUnbind, ex("解除微信绑定", `{}`, ""))
	unbind.Scopes = []string{"platform:write"}
	uiOnly(&unbind)

	adminOut := outSchema(`"enabled":{"type":"boolean"},"baseUrl":{"type":"string"},"defaultBaseUrl":{"type":"string"},"available":{"type":"boolean"},`+
		`"counts":{"type":"object","properties":{"active":{"type":"integer"},"pending":{"type":"integer"},"problem":{"type":"integer"}},"required":["active","pending","problem"]}`,
		"enabled", "baseUrl", "defaultBaseUrl", "counts")
	aget := querySpec("platform.assistant.wechat.admin.get", "微信 ClawBot 渠道",
		"读取微信 ClawBot 渠道设置与绑定人数（已绑定、扫码中、连接异常）。", "", adminOut, s.wechatAdminGet,
		ex("读取渠道设置", `{}`, ""))
	uiOnly(&aget)

	aset := mutationSpec("platform.assistant.wechat.admin.set", "设置微信 ClawBot 渠道",
		"开启或关闭微信 ClawBot 渠道，或修改接口地址（留空为官方地址，仅经企业中转代理时修改）。关闭后所有员工的微信收发立即停止、待发消息丢弃，绑定保留。",
		contract.RiskMedium, false,
		prop("enabled", `{"type":"boolean"}`)+","+prop("baseUrl", `{"type":"string","maxLength":500}`),
		adminOut, nil, s.wechatAdminSet, ex("开启微信 ClawBot 渠道", `{"enabled":true}`, ""))
	uiOnly(&aset)
	return []contract.CapabilitySpec{get, bind, update, unbind, aget, aset}
}

func (s *Service) wechatGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var out map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.wechatMyView(ctx, tx, c.Principal.UserID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) wechatBind(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	me := c.Principal.UserID
	cfg, err := s.wechatConfig(ctx)
	if err != nil {
		return nil, err
	}
	if !s.wechatAvailable(cfg) {
		return nil, contract.Errorf(contract.CodeUnavailable, "管理员尚未开启微信助理，请联系管理员")
	}
	if err := s.assistantSuspendedErr(ctx, c, me); err != nil {
		return nil, err
	}
	qr, err := s.d.Wechat.GetBotQRCode(ctx, cfg.baseURL())
	if err != nil {
		if s.d.Logger != nil {
			s.d.Logger.Warn("申请微信绑定二维码失败", "err", err)
		}
		return nil, contract.Errorf(contract.CodeUnavailable, "暂时无法连接微信，请稍后再试；若一直失败，请联系管理员确认服务器能访问微信")
	}
	var out map[string]any
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		now := s.d.Now()
		if _, err := tx.Exec(ctx, wechatQ("binding_end_pending"), me, now); err != nil {
			return nil, fmt.Errorf("结束旧的扫码: %w", err)
		}
		id := s.d.NewID()
		if _, err := tx.Exec(ctx, wechatQ("binding_insert_pending"), id, me, qr.Code, qr.ImageContent, now.Add(wechatQRTTL), cfg.baseURL(), now); err != nil {
			return nil, fmt.Errorf("创建微信绑定: %w", err)
		}
		var err error
		if out, err = s.wechatMyView(ctx, tx, me); err != nil {
			return nil, err
		}
		sum := map[string]any{"bindingId": id}
		return &outcome{Value: out, Ident: sum, Summary: sum}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

func (s *Service) wechatUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Notify bool `json:"notify"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	var out map[string]any
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		rows, err := tx.Query(ctx, wechatQ("binding_set_notify"), me, in.Notify, s.d.Now())
		if err != nil {
			return nil, fmt.Errorf("修改微信提醒: %w", err)
		}
		rows.Close()
		if out, err = s.wechatMyView(ctx, tx, me); err != nil {
			return nil, err
		}
		sum := map[string]any{"notify": in.Notify}
		return &outcome{Value: out, Ident: sum, Summary: sum}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

func (s *Service) wechatUnbind(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	me := c.Principal.UserID
	var out map[string]any
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		now := s.d.Now()
		if _, err := tx.Exec(ctx, wechatQ("binding_end_pending"), me, now); err != nil {
			return nil, fmt.Errorf("取消扫码: %w", err)
		}
		ended, err := s.endActiveWechatTx(ctx, tx, me, now)
		if err != nil {
			return nil, err
		}
		if out, err = s.wechatMyView(ctx, tx, me); err != nil {
			return nil, err
		}
		sum := map[string]any{"unbound": ended}
		return &outcome{Value: out, Ident: sum, Summary: sum}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

// endActiveWechatTx 结束本人已绑定的微信（清除凭据、丢弃待发消息），返回是否有绑定被结束。
func (s *Service) endActiveWechatTx(ctx context.Context, tx pgx.Tx, user uuid.UUID, now time.Time) (bool, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, wechatQ("binding_end_active"), user, now).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("解除微信绑定: %w", err)
	}
	if _, err := tx.Exec(ctx, wechatQ("outbox_drop_binding"), id); err != nil {
		return false, fmt.Errorf("丢弃待发微信消息: %w", err)
	}
	return true, nil
}

func (s *Service) wechatAdminView(ctx context.Context, tx pgx.Tx) (map[string]any, error) {
	cfg, err := loadWechatConfigTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	var active, pending, problem int
	if err := tx.QueryRow(ctx, wechatQ("binding_counts"), s.d.Now()).Scan(&active, &pending, &problem); err != nil {
		return nil, fmt.Errorf("统计微信绑定: %w", err)
	}
	return map[string]any{
		"enabled": cfg.Enabled, "baseUrl": strings.TrimSpace(cfg.BaseURL), "defaultBaseUrl": ilink.DefaultBaseURL,
		"available": s.d.Wechat != nil,
		"counts":    map[string]any{"active": active, "pending": pending, "problem": problem},
	}, nil
}

func (s *Service) wechatAdminGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var out map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.wechatAdminView(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

func (s *Service) wechatAdminSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Enabled *bool   `json:"enabled"`
		BaseURL *string `json:"baseUrl"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Enabled == nil && in.BaseURL == nil {
		return nil, validation("enabled", reasonRequired, "至少给出 enabled 或 baseUrl")
	}
	if in.BaseURL != nil {
		b := strings.TrimSpace(*in.BaseURL)
		if b != "" {
			u, err := url.Parse(b)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return nil, validation("baseUrl", reasonInvalid, "接口地址必须是 http(s) 地址")
			}
		}
		in.BaseURL = &b
	}
	var out map[string]any
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cfg, err := loadWechatConfigTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		if in.Enabled != nil {
			cfg.Enabled = *in.Enabled
		}
		if in.BaseURL != nil {
			cfg.BaseURL = *in.BaseURL
		}
		if err := store.PutSetting(ctx, tx, SettingAgentWechat, cfg, c.Principal.UserID.String(), s.d.Now()); err != nil {
			return nil, fmt.Errorf("写入设置 %s: %w", SettingAgentWechat, err)
		}
		if !cfg.Enabled {
			if _, err := tx.Exec(ctx, wechatQ("outbox_drop_all")); err != nil {
				return nil, fmt.Errorf("丢弃待发微信消息: %w", err)
			}
		}
		if out, err = s.wechatAdminView(ctx, tx); err != nil {
			return nil, err
		}
		sum := map[string]any{"enabled": cfg.Enabled, "baseUrl": cfg.BaseURL}
		return &outcome{Value: out, Ident: sum, Summary: sum}, nil
	})
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return result(out), nil
}

// wechatAudit 在 tx 内写一条系统审计（微信消息受理、绑定成功 / 失效）；args 不含消息正文。
func (s *Service) wechatAudit(ctx context.Context, tx pgx.Tx, user uuid.UUID, capID string, args map[string]any) error {
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	ch := "wechat"
	uid := user
	if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
		ID: s.d.NewID(), At: s.d.Now(), UserID: &uid, Channel: &ch, CapabilityID: capID, Outcome: "ok", Args: b, ResultSummary: b,
	}); err != nil {
		return fmt.Errorf("写微信审计: %w", err)
	}
	return nil
}
