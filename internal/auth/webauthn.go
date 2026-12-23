package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// WebAuthn（第 9.2.3 节，P1/M4）：注册凭据、免密登录、第二因素、重新认证（userVerification: required）。
const (
	webauthnCookieName = "__Host-zeokeel_wa"
	// webauthnStatePurpose 是仪式状态（challenge 等 SessionData）临时 Cookie 的签名用途标签。
	webauthnStatePurpose crypto.Purpose = "webauthn_state"
	webauthnStateTTL                    = 5 * time.Minute
	// MethodWebAuthn 是 web_session.auth_methods 中的 WebAuthn 方式。
	MethodWebAuthn = "webauthn"
)

// rpDisplayName 是 WebAuthn 依赖方显示名（来自 brand/brand.json）。
var rpDisplayName = brand.WebAuthnRPDisplayName

// WebAuthn 仪式。
const (
	ceremonyRegister = "register"
	ceremonyLogin    = "login"  // 免密登录（可发现凭据）
	ceremonyMFA      = "mfa"    // 密码之后的第二因素
	ceremonyReauth   = "reauth" // 重新认证
)

type webauthnState struct {
	Ceremony string          `json:"c"`
	User     string          `json:"u,omitempty"`
	Session  json.RawMessage `json:"d"`
	Expires  int64           `json:"e"`
}

func newWebAuthn(publicURL, origin string) (*webauthn.WebAuthn, error) {
	u, err := url.Parse(publicURL)
	if err != nil {
		return nil, err
	}
	return webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: rpDisplayName, RPOrigins: []string{origin}})
}

// waUser 实现 webauthn.User。用户句柄为用户 UUID 的 16 字节。
type waUser struct {
	id       uuid.UUID
	username string
	creds    []webauthn.Credential
	// unknownFlags 记录 flags 为 NULL（迁移 0005 之前注册）的凭据，其 BE 标志以首次断言为准。
	unknownFlags map[string]bool
}

func (u *waUser) WebAuthnID() []byte                         { return u.id[:] }
func (u *waUser) WebAuthnName() string                       { return u.username }
func (u *waUser) WebAuthnDisplayName() string                { return u.username }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (u *waUser) descriptors() []protocol.CredentialDescriptor {
	return webauthn.Credentials(u.creds).CredentialDescriptors()
}

// loadWAUser 读取用户与其凭据；用户不存在、停用或为服务用户时返回 nil。
func (s *Service) loadWAUser(ctx context.Context, id uuid.UUID) (*waUser, error) {
	u, _, err := s.loadUser(ctx, id)
	if err != nil || u == nil || u.status != "active" || u.service {
		return nil, err
	}
	wu := &waUser{id: id, username: u.username, unknownFlags: map[string]bool{}}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q("webauthn_credentials"), id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c webauthn.Credential
			var count int64
			var flags *int16
			var transports []string
			if err := rows.Scan(&c.ID, &c.PublicKey, &count, &flags, &c.Authenticator.AAGUID, &transports); err != nil {
				return err
			}
			c.Authenticator.SignCount = uint32(count)
			if flags != nil {
				c.Flags = webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(*flags))
			} else {
				wu.unknownFlags[string(c.ID)] = true
			}
			for _, t := range transports {
				c.Transport = append(c.Transport, protocol.AuthenticatorTransport(t))
			}
			wu.creds = append(wu.creds, c)
		}
		return rows.Err()
	})
	return wu, err
}

// hasWebAuthn 判断用户是否注册了 WebAuthn 凭据。
func (s *Service) hasWebAuthn(ctx context.Context, id uuid.UUID) (bool, error) {
	var ok bool
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, q("has_webauthn"), id).Scan(&ok)
	})
	return ok, err
}

func setWACookie(w http.ResponseWriter, v string) {
	http.SetCookie(w, &http.Cookie{Name: webauthnCookieName, Value: v, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(webauthnStateTTL / time.Second)})
}

func clearWACookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: webauthnCookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
}

func errWebAuthn() *contract.Error {
	return contract.Errorf(contract.CodeUnauthenticated, "安全密钥验证失败")
}

// mfaUser 从 MFA 临时 Cookie（密码已验证）取得用户。
func (s *Service) mfaUser(r *http.Request) (uuid.UUID, bool) {
	c, err := r.Cookie(s.mfaCookie(r))
	if err != nil {
		return uuid.Nil, false
	}
	st, ok := verifyMFA(s.o.Signer, c.Value, s.now())
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(st.UserID)
	return id, err == nil
}

// handleWebAuthnBegin：POST /auth/webauthn/{ceremony}/begin，返回 PublicKeyCredentialCreationOptions / RequestOptions，
// 仪式状态存入签名的临时 Cookie（5 分钟）。
func (s *Service) handleWebAuthnBegin(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r) {
		return
	}
	ctx := r.Context()
	ceremony := r.PathValue("ceremony")
	var (
		options any
		session *webauthn.SessionData
		userID  uuid.UUID
		err     error
	)
	switch ceremony {
	case ceremonyRegister:
		sess, ok := s.requireRecentAuth(w, r)
		if !ok {
			return
		}
		userID = sess.userID
		u, lerr := s.loadWAUser(ctx, userID)
		if lerr != nil || u == nil {
			writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法注册安全密钥"))
			return
		}
		options, session, err = s.wa.BeginRegistration(u,
			webauthn.WithExclusions(u.descriptors()),
			webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
				ResidentKey: protocol.ResidentKeyRequirementPreferred, UserVerification: protocol.VerificationPreferred,
			}))
	case ceremonyLogin:
		options, session, err = s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	case ceremonyMFA, ceremonyReauth:
		uv := protocol.VerificationRequired
		if ceremony == ceremonyMFA {
			id, ok := s.mfaUser(r)
			if !ok {
				writeErr(w, contract.Errorf(contract.CodeUnauthenticated, "验证已过期，请重新登录"))
				return
			}
			userID, uv = id, protocol.VerificationDiscouraged // 密码已验证，第二因素只要求持有
		} else {
			sess, lerr := s.lookupSession(r)
			if lerr != nil {
				writeErr(w, contract.AsError(lerr))
				return
			}
			userID = sess.userID
		}
		u, lerr := s.loadWAUser(ctx, userID)
		if lerr != nil {
			writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法验证"))
			return
		}
		if u == nil || len(u.creds) == 0 {
			writeErr(w, errWebAuthn())
			return
		}
		options, session, err = s.wa.BeginLogin(u, webauthn.WithUserVerification(uv))
	default:
		writeErr(w, contract.Errorf(contract.CodeNotFound, "未知的 WebAuthn 仪式"))
		return
	}
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "开始 WebAuthn 仪式失败", "ceremony", ceremony, "err", err)
		writeErr(w, contract.Errorf(contract.CodeInternal, "无法开始安全密钥验证"))
		return
	}
	sd, _ := json.Marshal(session)
	st := webauthnState{Ceremony: ceremony, Session: sd, Expires: s.now().Add(webauthnStateTTL).Unix()}
	if userID != uuid.Nil {
		st.User = userID.String()
	}
	setWACookie(w, signState(s.o.Signer, webauthnStatePurpose, st))
	writeJSON(w, http.StatusOK, options)
}

// handleWebAuthnFinish：POST /auth/webauthn/{ceremony}/finish，请求体 {credential, name?, returnTo?}。
func (s *Service) handleWebAuthnFinish(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r) {
		return
	}
	ctx := r.Context()
	ceremony := r.PathValue("ceremony")
	clearWACookie(w)
	var st webauthnState
	var session webauthn.SessionData
	c, err := r.Cookie(webauthnCookieName)
	if err != nil || !verifyState(s.o.Signer, webauthnStatePurpose, c.Value, &st) || st.Ceremony != ceremony ||
		st.Expires <= s.now().Unix() || json.Unmarshal(st.Session, &session) != nil {
		writeErr(w, errWebAuthn())
		return
	}
	var in struct {
		Credential json.RawMessage `json:"credential"`
		Name       string          `json:"name"`
		ReturnTo   string          `json:"returnTo"`
	}
	if err := decode(r, &in); err != nil || len(in.Credential) == 0 {
		writeErr(w, contract.Errorf(contract.CodeInvalidInput, "请求格式错误"))
		return
	}
	stUser, _ := uuid.Parse(st.User)
	switch ceremony {
	case ceremonyRegister:
		s.finishRegister(w, r, stUser, session, in.Credential, in.Name)
		return
	case ceremonyLogin, ceremonyMFA, ceremonyReauth:
	default:
		writeErr(w, contract.Errorf(contract.CodeNotFound, "未知的 WebAuthn 仪式"))
		return
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(in.Credential)
	if err != nil {
		s.o.Logger.InfoContext(ctx, "WebAuthn 断言格式错误", "err", err)
		writeErr(w, errWebAuthn())
		return
	}
	// 标志未知的旧凭据（flags 为 NULL）以本次断言为准；其余凭据由 go-webauthn 检查 BE 一致性。
	assertFlags := parsed.Response.AuthenticatorData.Flags
	withFlags := func(u *waUser) *waUser {
		for i := range u.creds {
			if u.unknownFlags[string(u.creds[i].ID)] {
				u.creds[i].Flags = webauthn.NewCredentialFlags(assertFlags)
			}
		}
		return u
	}
	var u *waUser
	var cred *webauthn.Credential
	switch ceremony {
	case ceremonyLogin:
		cred, err = s.wa.ValidateDiscoverableLogin(func(_, userHandle []byte) (webauthn.User, error) {
			id, err := uuid.FromBytes(userHandle)
			if err != nil {
				return nil, err
			}
			wu, err := s.loadWAUser(ctx, id)
			if err != nil || wu == nil {
				return nil, fmt.Errorf("用户不可用: %w", err)
			}
			u = withFlags(wu)
			return u, nil
		}, session, parsed)
	default:
		if ceremony == ceremonyMFA {
			if id, ok := s.mfaUser(r); !ok || id != stUser {
				writeErr(w, contract.Errorf(contract.CodeUnauthenticated, "验证已过期，请重新登录"))
				return
			}
		}
		wu, lerr := s.loadWAUser(ctx, stUser)
		if lerr != nil || wu == nil {
			writeErr(w, errWebAuthn())
			return
		}
		u = withFlags(wu)
		cred, err = s.wa.ValidateLogin(u, session, parsed)
	}
	if err != nil || u == nil || cred == nil {
		s.o.Logger.InfoContext(ctx, "WebAuthn 断言校验失败", "ceremony", ceremony, "err", err)
		writeErr(w, errWebAuthn())
		return
	}
	if cred.Authenticator.CloneWarning {
		s.o.Logger.WarnContext(ctx, "WebAuthn 签名计数回退，疑似凭据被克隆", "user", u.id)
		writeErr(w, errWebAuthn())
		return
	}
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q("touch_webauthn"), cred.ID, int64(cred.Authenticator.SignCount), s.now(), int16(cred.Flags.ProtocolValue()))
		return err
	})
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法登录"))
		return
	}
	row := &userRow{id: u.id, username: u.username}
	switch ceremony {
	case ceremonyLogin:
		s.finishLogin(w, r, row, []string{MethodWebAuthn})
	case ceremonyMFA:
		s.clearMFACookie(w, r)
		s.finishLogin(w, r, row, []string{MethodPassword, MethodWebAuthn})
	case ceremonyReauth:
		sess, err := s.lookupSession(r)
		if err != nil || sess.userID != u.id {
			writeErr(w, errWebAuthn())
			return
		}
		err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, q("clear_failures"), failureKey(u.username)); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, q("reauth_session"), sess.idHash, s.now(), []string{MethodWebAuthn})
			return err
		})
		s.forgetSession(sess.idHash) // 认证时间已变：丢弃会话缓存（ADR-251）
		if err != nil {
			writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法重新认证"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "returnTo": SafeReturnTo(in.ReturnTo)})
	}
}

func (s *Service) finishRegister(w http.ResponseWriter, r *http.Request, stUser uuid.UUID, session webauthn.SessionData, raw json.RawMessage, name string) {
	ctx := r.Context()
	sess, ok := s.requireRecentAuth(w, r)
	if !ok {
		return
	}
	if sess.userID != stUser {
		writeErr(w, errWebAuthn())
		return
	}
	u, err := s.loadWAUser(ctx, stUser)
	if err != nil || u == nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法注册安全密钥"))
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(raw)
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeValidationFailed, "安全密钥注册响应格式错误"))
		return
	}
	cred, err := s.wa.CreateCredential(u, session, parsed)
	if err != nil {
		s.o.Logger.InfoContext(ctx, "WebAuthn 注册校验失败", "err", err)
		writeErr(w, contract.Errorf(contract.CodeValidationFailed, "安全密钥注册失败"))
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "安全密钥"
	}
	if len([]rune(name)) > 100 {
		name = string([]rune(name)[:100])
	}
	inserted := false
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		transports := make([]string, 0, len(cred.Transport))
		for _, t := range cred.Transport {
			transports = append(transports, string(t))
		}
		tag, err := tx.Exec(ctx, q("insert_webauthn"), cred.ID, stUser, cred.PublicKey, int64(cred.Authenticator.SignCount), name, s.now(),
			int16(cred.Flags.ProtocolValue()), cred.Authenticator.AAGUID, transports)
		inserted = err == nil && tag.RowsAffected() == 1
		return err
	})
	switch {
	case err != nil:
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法注册安全密钥"))
	case !inserted:
		writeErr(w, contract.Errorf(contract.CodeConflict, "该安全密钥已注册"))
	default:
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

// WebAuthnCredential 是用户的一条 WebAuthn 凭据（platform.auth.webauthn.* 能力使用，第 10.12 节）。
type WebAuthnCredential struct {
	ID         []byte     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

// ListWebAuthnCredentials 列出用户的 WebAuthn 凭据（不含公钥）。
func (s *Service) ListWebAuthnCredentials(ctx context.Context, userID uuid.UUID) ([]WebAuthnCredential, error) {
	out := []WebAuthnCredential{}
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q("list_webauthn"), userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c WebAuthnCredential
			var name *string
			if err := rows.Scan(&c.ID, &name, &c.CreatedAt, &c.LastUsedAt); err != nil {
				return err
			}
			if name != nil {
				c.Name = *name
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// DeleteWebAuthnCredential 删除用户的一条凭据；不属于该用户或不存在时返回 not_found。
func (s *Service) DeleteWebAuthnCredential(ctx context.Context, userID uuid.UUID, id []byte) error {
	deleted := false
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q("delete_webauthn"), id, userID)
		deleted = err == nil && tag.RowsAffected() == 1
		return err
	})
	if err != nil {
		return fmt.Errorf("删除 WebAuthn 凭据: %w", err)
	}
	if !deleted {
		return contract.Errorf(contract.CodeNotFound, "凭据不存在")
	}
	return nil
}
