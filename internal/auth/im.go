package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/platform"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 企业微信、钉钉、飞书登录（第 9.2.5 节，ADR-083）：厂商不签发 ID Token，走各自的 "code → 用户信息" 接口。
// 扫码登录与 IM 客户端内免登使用同一组端点（客户端内打开授权地址时由客户端静默授权），不加载厂商 JSAPI。
var imCookieName = "__Host-" + brand.ID + "_im"

const (
	// imStatePurpose 是 state 临时 Cookie 的签名用途标签。
	imStatePurpose crypto.Purpose = "im_state"
	imStateTTL                    = 5 * time.Minute
	// MethodIM 是 web_session.auth_methods 中的 IM 登录方式。
	MethodIM = "im"
)

// imErrFailed 是 IM 登录失败（state、授权码、厂商接口错误）时登录页的 error 参数；其余与 OIDC 相同。
const imErrFailed = "im_failed"

// imUAHint 是各家 IM 客户端 User-Agent 中的标识（前端据此判断是否在客户端内打开）。
// bounded: 只读常量表，初始化后不再写入。
var imUAHint = map[string]string{
	platform.IdPKindWeCom:    "wxwork",
	platform.IdPKindDingTalk: "dingtalk",
	platform.IdPKindFeishu:   "lark",
}

type imState struct {
	IdP      string `json:"i"`
	State    string `json:"s"`
	ReturnTo string `json:"r"`
	Mode     string `json:"m"` // login | reauth
	User     string `json:"u,omitempty"`
	Started  int64  `json:"t"`
	Expires  int64  `json:"e"`
}

func setIMCookie(w http.ResponseWriter, v string) {
	http.SetCookie(w, &http.Cookie{Name: imCookieName, Value: v, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: int(imStateTTL / time.Second)})
}

func clearIMCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: imCookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// loadIMIdP 读取启用的 IM 类型 IdP 及其配置。
func (s *Service) loadIMIdP(ctx context.Context, rawID string) (*idpRow, *platform.IMConfig, error) {
	id, err := uuid.Parse(rawID)
	if err != nil {
		return nil, nil, errNoIdP
	}
	var row *idpRow
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r := &idpRow{id: id}
		err := tx.QueryRow(ctx, q("get_idp"), id).Scan(&r.kind, &r.name, &r.config, &r.secretEnc)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		row = r
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if row == nil || !platform.IsIMKind(row.kind) {
		return nil, nil, errNoIdP
	}
	var cfg platform.IMConfig
	if err := json.Unmarshal(row.config, &cfg); err != nil {
		return nil, nil, fmt.Errorf("IdP 配置无效: %w", err)
	}
	return row, &cfg, nil
}

func (s *Service) imRedirectURI(row *idpRow) string {
	return s.origin + "/auth/im/" + row.id.String() + "/callback"
}

// handleIMStart：GET /auth/im/{idp}/login?mode=qr|inapp&returnTo= 与 /auth/im/{idp}/reauth?returnTo=。
// 生成 state 存入签名的临时 Cookie（5 分钟），重定向到厂商授权地址。重新认证以扫码方式重新授权（厂商没有 prompt=login），
// 要求当前会话用户在该 IdP 有外部身份。
func (s *Service) handleIMStart(mode string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if s.o.IM == nil {
			writeErr(w, contract.Errorf(contract.CodeUnavailable, "未启用企业微信、钉钉、飞书登录"))
			return
		}
		row, cfg, err := s.loadIMIdP(ctx, r.PathValue("idp"))
		if errors.Is(err, errNoIdP) {
			writeErr(w, contract.Errorf(contract.CodeNotFound, "身份提供方不存在或未启用"))
			return
		}
		if err != nil {
			writeErr(w, contract.Errorf(contract.CodeUnavailable, "读取身份提供方失败"))
			return
		}
		inApp := mode == "login" && r.URL.Query().Get("mode") == "inapp"
		if (inApp && !cfg.InApp()) || (!inApp && !cfg.QR()) {
			writeErr(w, contract.Errorf(contract.CodeForbidden, "该身份提供方未开启这种登录方式"))
			return
		}
		st := imState{IdP: row.id.String(), State: randomToken(), ReturnTo: SafeReturnTo(r.URL.Query().Get("returnTo")), Mode: mode,
			Started: s.now().Unix(), Expires: s.now().Add(imStateTTL).Unix()}
		if mode == "reauth" {
			sess, err := s.lookupSession(r)
			if err != nil {
				writeErr(w, contract.AsError(err))
				return
			}
			subs, err := s.identitySubjects(ctx, row.id, sess.userID)
			if err != nil {
				writeErr(w, contract.Errorf(contract.CodeUnavailable, "读取外部身份失败"))
				return
			}
			if len(subs) == 0 {
				writeErr(w, contract.Errorf(contract.CodeForbidden, "当前用户不是通过该身份提供方登录的"))
				return
			}
			st.User = sess.userID.String()
		}
		dest, err := imapi.AuthorizeURL(imapi.AuthParams{Vendor: row.kind, ClientID: cfg.ClientID, AgentID: cfg.AgentID, Domain: cfg.Domain,
			RedirectURI: s.imRedirectURI(row), State: st.State, InApp: inApp})
		if err != nil {
			writeErr(w, contract.Errorf(contract.CodeUnavailable, "身份提供方配置无效"))
			return
		}
		setIMCookie(w, signState(s.o.Signer, imStatePurpose, st))
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, dest, http.StatusFound)
	}
}

// imFail 结束回调：登录失败回到登录页（?error=），重新认证失败回到发起页（?reauth_error=）。不记录 code。
func (s *Service) imFail(w http.ResponseWriter, r *http.Request, st *imState, code, reason string, err error) {
	s.o.Logger.WarnContext(r.Context(), "IM 登录回调失败", "idp", r.PathValue("idp"), "code", code, "reason", reason, "err", err)
	w.Header().Set("Cache-Control", "no-store")
	if st != nil && st.Mode == "reauth" {
		u, _ := url.Parse(SafeReturnTo(st.ReturnTo))
		qv := u.Query()
		qv.Set("reauth_error", code)
		u.RawQuery = qv.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
		return
	}
	http.Redirect(w, r, s.o.LoginPath+"?error="+url.QueryEscape(code), http.StatusFound)
}

// handleIMCallback：GET /auth/im/{idp}/callback。校验 state Cookie，用 code（钉钉为 authCode）经厂商接口换取用户，
// 按第 9.1 节映射（subject 与组织同步一致），写入 im_user_id，创建会话（auth_methods = ["im"]，auth_time = now）。
func (s *Service) handleIMCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	clearIMCookie(w)
	var st imState
	c, err := r.Cookie(imCookieName)
	if err != nil || !verifyState(s.o.Signer, imStatePurpose, c.Value, &st) || st.Expires <= s.now().Unix() || st.IdP != r.PathValue("idp") {
		s.imFail(w, r, nil, imErrFailed, "状态 Cookie 缺失、无效、过期或不属于该 IdP", nil)
		return
	}
	qv := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(qv.Get("state")), []byte(st.State)) != 1 {
		s.imFail(w, r, &st, imErrFailed, "state 不匹配", nil)
		return
	}
	if e := qv.Get("error"); e != "" {
		s.imFail(w, r, &st, oidcErrDenied, "IM 返回错误", errors.New(e))
		return
	}
	code := qv.Get("code")
	if code == "" {
		code = qv.Get("authCode")
	}
	if code == "" {
		s.imFail(w, r, &st, oidcErrDenied, "缺少授权码（用户可能取消了授权）", nil)
		return
	}
	if s.o.IM == nil {
		s.imFail(w, r, &st, imErrFailed, "未配置 IM 客户端", nil)
		return
	}
	row, cfg, err := s.loadIMIdP(ctx, st.IdP)
	if err != nil {
		s.imFail(w, r, &st, imErrFailed, "读取 IdP 失败", err)
		return
	}
	ext, err := s.imExchange(ctx, row, cfg, code)
	if errors.Is(err, imapi.ErrNotMember) {
		s.imFail(w, r, &st, oidcErrNotAllowed, "不是企业成员", nil)
		return
	}
	if err != nil {
		s.imFail(w, r, &st, imErrFailed, "换取用户信息失败", err)
		return
	}
	at := s.now()
	if st.Mode == "reauth" {
		s.imFinishReauth(w, r, row, &st, ext, at)
		return
	}
	u, err := s.resolveExternal(ctx, row, cfg.LinkRules, ext)
	if errors.Is(err, errNotAllowed) {
		s.imFail(w, r, &st, oidcErrNotAllowed, "外部身份不能映射为可登录的用户", nil)
		return
	}
	if err != nil {
		s.imFail(w, r, &st, imErrFailed, "映射用户失败", err)
		return
	}
	var id string
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = s.createSession(ctx, tx, r, u.id, u.username, []string{MethodIM}, at)
		return err
	})
	if err != nil {
		s.imFail(w, r, &st, imErrFailed, "创建会话失败", err)
		return
	}
	s.setSessionCookie(w, r, id)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, SafeReturnTo(st.ReturnTo), http.StatusFound)
}

func (s *Service) imFinishReauth(w http.ResponseWriter, r *http.Request, row *idpRow, st *imState, ext externalUser, at time.Time) {
	ctx := r.Context()
	sess, err := s.lookupSession(r)
	if err != nil || sess.userID.String() != st.User {
		s.imFail(w, r, st, imErrFailed, "会话已失效或与发起重新认证的用户不同", err)
		return
	}
	subs, err := s.identitySubjects(ctx, row.id, sess.userID)
	if err != nil || !containsStr(subs, ext.Subject) {
		s.imFail(w, r, st, oidcErrMismatch, "授权用户与会话用户的身份不一致", err)
		return
	}
	if at.Unix() < st.Started {
		s.imFail(w, r, st, oidcErrStale, "授权早于发起重新认证的时间", nil)
		return
	}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q("reauth_session"), sess.idHash, at, []string{MethodIM})
		return err
	})
	s.forgetSession(sess.idHash) // 认证时间已变：丢弃会话缓存（ADR-251）
	if err != nil {
		s.imFail(w, r, st, imErrFailed, "更新会话失败", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, SafeReturnTo(st.ReturnTo), http.StatusFound)
}

// imExchange 按厂商换取外部身份（ADR-083 第 3 条的协议表）。厂商返回的 email 默认视为未验证。
func (s *Service) imExchange(ctx context.Context, row *idpRow, cfg *platform.IMConfig, code string) (externalUser, error) {
	plain, err := s.idpSecret(row)
	if err != nil {
		return externalUser{}, err
	}
	sec, err := platform.ParseIMSecret(plain)
	if err != nil {
		return externalUser{}, fmt.Errorf("IdP 密钥格式无效: %w", err)
	}
	switch row.kind {
	case platform.IdPKindWeCom:
		uid, err := s.o.IM.WeCom.UserByCode(ctx, cfg.ClientID, sec.App, code)
		if err != nil {
			return externalUser{}, err
		}
		return externalUser{Subject: uid, Username: strings.ToLower(uid), IMUserID: uid}, nil
	case platform.IdPKindDingTalk:
		me, err := s.o.IM.DingTalk.UserByAuthCode(ctx, cfg.ClientID, sec.App, code)
		if err != nil {
			return externalUser{}, err
		}
		uid, err := s.o.IM.DingTalk.UserIDByUnionID(ctx, cfg.ClientID, sec.App, me.UnionID)
		var ae *imapi.APIError
		if errors.As(err, &ae) && ae.Permanent() {
			return externalUser{}, imapi.ErrNotMember // 不在企业通讯录中
		}
		if err != nil {
			return externalUser{}, err
		}
		return externalUser{Subject: me.UnionID, Username: strings.ToLower(uid), Name: me.Nick, Email: me.Email,
			EmailVerified: cfg.EmailVerified, IMUserID: uid}, nil
	case platform.IdPKindFeishu:
		u, err := s.o.IM.Feishu.UserByCode(ctx, cfg.Domain, cfg.ClientID, sec.App, code, s.imRedirectURI(row))
		if err != nil {
			return externalUser{}, err
		}
		subject := u.UserID
		switch cfg.Subject() {
		case platform.FeishuSubjectUnionID:
			subject = u.UnionID
		case platform.FeishuSubjectOpenID:
			subject = u.OpenID
		}
		if subject == "" {
			return externalUser{}, fmt.Errorf("飞书用户信息缺少 %s（检查应用是否开通了对应的权限）", cfg.Subject())
		}
		email := u.EnterpriseEmail
		if email == "" {
			email = u.Email
		}
		return externalUser{Subject: subject, Username: strings.ToLower(u.UserID), Name: u.Name, Email: email,
			EmailVerified: cfg.EmailVerified, IMUserID: u.UserID}, nil
	}
	return externalUser{}, fmt.Errorf("不支持的 IM 类型 %q", row.kind)
}
