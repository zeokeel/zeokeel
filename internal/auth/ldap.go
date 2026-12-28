package auth

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// LDAP / AD 登录（第 9.1 节，P1/M4）：服务账号绑定 → 按过滤器搜索唯一用户 → 以用户 DN 与密码绑定校验。
const (
	ldapTimeout = 10 * time.Second
)

// errLDAPCredentials 表示用户不存在、不唯一或密码错误（对外与本地密码错误相同的响应）。
var errLDAPCredentials = errors.New("LDAP 用户名或密码错误")

func parseLDAPConfig(row *idpRow) (LDAPConfig, error) {
	var c LDAPConfig
	if err := json.Unmarshal(row.config, &c); err != nil {
		return c, fmt.Errorf("LDAP 配置无效: %w", err)
	}
	if err := c.Validate(); err != nil {
		return c, fmt.Errorf("LDAP 配置无效: %w", err)
	}
	return c, nil
}

// ldapConn 连接目录并以服务账号绑定（BindDN 为空时不绑定，匿名搜索）。
func (s *Service) ldapConn(cfg LDAPConfig, secret string) (*ldap.Conn, error) {
	u, _ := url.Parse(cfg.URL)
	roots, err := cfg.TrustedRoots(s.o.LDAPRootCAs)
	if err != nil {
		return nil, err
	}
	tc := &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12, RootCAs: roots}
	conn, err := ldap.DialURL(cfg.URL, ldap.DialWithDialer(&net.Dialer{Timeout: ldapTimeout}), ldap.DialWithTLSConfig(tc))
	if err != nil {
		return nil, fmt.Errorf("连接 LDAP: %w", err)
	}
	conn.SetTimeout(ldapTimeout)
	if u.Scheme == "ldap" && cfg.StartTLS {
		if err := conn.StartTLS(tc); err != nil {
			conn.Close()
			return nil, fmt.Errorf("LDAP StartTLS: %w", err)
		}
	}
	if cfg.BindDN != "" {
		if err := conn.Bind(cfg.BindDN, secret); err != nil {
			conn.Close()
			return nil, fmt.Errorf("LDAP 服务账号绑定: %w", err)
		}
	}
	return conn, nil
}

// ldapAuthenticate 校验目录用户名与密码，返回外部身份。filter 为搜索用户的过滤器（已转义）。
// 空密码一律拒绝（防止"未认证绑定"被当作成功）。
func (s *Service) ldapAuthenticate(row *idpRow, cfg LDAPConfig, filter, password string) (externalUser, error) {
	if password == "" {
		return externalUser{}, errLDAPCredentials
	}
	secret, err := s.idpSecret(row)
	if err != nil {
		return externalUser{}, err
	}
	conn, err := s.ldapConn(cfg, secret)
	if err != nil {
		return externalUser{}, err
	}
	defer conn.Close()
	attrs := []string{cfg.UsernameAttr(), cfg.EmailAttr(), cfg.NameAttr()}
	if sa := cfg.SubjectAttr(); !strings.EqualFold(sa, "dn") {
		attrs = append(attrs, sa)
	}
	res, err := conn.Search(ldap.NewSearchRequest(cfg.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, int(ldapTimeout/time.Second), false, filter, attrs, nil))
	if err != nil && !ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
		return externalUser{}, fmt.Errorf("LDAP 搜索: %w", err)
	}
	if res == nil || len(res.Entries) != 1 {
		return externalUser{}, errLDAPCredentials
	}
	entry := res.Entries[0]
	if err := conn.Bind(entry.DN, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return externalUser{}, errLDAPCredentials
		}
		return externalUser{}, fmt.Errorf("LDAP 用户绑定: %w", err)
	}
	ext := externalUser{
		Username:      entry.GetAttributeValue(cfg.UsernameAttr()),
		Email:         entry.GetAttributeValue(cfg.EmailAttr()),
		EmailVerified: cfg.EmailVerified,
		Name:          entry.GetAttributeValue(cfg.NameAttr()),
	}
	switch sa := cfg.SubjectAttr(); {
	case strings.EqualFold(sa, "dn"):
		ext.Subject = entry.DN
	case strings.EqualFold(sa, "objectGUID") || strings.EqualFold(sa, "objectSid"):
		ext.Subject = hex.EncodeToString(entry.GetRawAttributeValue(sa)) // AD 的二进制标识
	default:
		ext.Subject = entry.GetAttributeValue(sa)
	}
	if ext.Subject == "" {
		return externalUser{}, fmt.Errorf("LDAP 条目缺少标识属性 %s", cfg.SubjectAttr())
	}
	return ext, nil
}

func userFilter(cfg LDAPConfig, username string) string {
	return strings.ReplaceAll(cfg.Filter(), "{username}", ldap.EscapeFilter(username))
}

// subjectFilter 返回按外部身份标识查找条目的过滤器（重新认证时使用）。
func subjectFilter(cfg LDAPConfig, subject string) (string, error) {
	sa := cfg.SubjectAttr()
	if strings.EqualFold(sa, "objectGUID") || strings.EqualFold(sa, "objectSid") {
		raw, err := hex.DecodeString(subject)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		for _, c := range raw {
			fmt.Fprintf(&b, `\%02x`, c)
		}
		return "(" + sa + "=" + b.String() + ")", nil
	}
	return "(" + sa + "=" + ldap.EscapeFilter(subject) + ")", nil
}

// ldapLogin 处理 POST /auth/login 中带 idp 的请求（LDAP 目录账号）。失败计数、锁定与本地登录相同（只按用户名）。
func (s *Service) ldapLogin(w http.ResponseWriter, r *http.Request, idpID, username, password string) {
	ctx := r.Context()
	row, err := s.loadIdP(ctx, idpID, IdPKindLDAP)
	if errors.Is(err, errNoIdP) {
		writeErr(w, contract.Errorf(contract.CodeNotFound, "身份提供方不存在或未启用"))
		return
	}
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法登录"))
		return
	}
	var isLocked bool
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		isLocked, err = s.locked(ctx, tx, username)
		return err
	})
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法登录"))
		return
	}
	if isLocked {
		writeErr(w, errLoginFailed())
		return
	}
	cfg, err := parseLDAPConfig(row)
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "LDAP 配置无效", "idp", row.id, "err", err)
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法登录"))
		return
	}
	ext, err := s.ldapAuthenticate(row, cfg, userFilter(cfg, username), password)
	if errors.Is(err, errLDAPCredentials) {
		s.recordFailure(ctx, username)
		writeErr(w, errLoginFailed())
		return
	}
	if err != nil {
		// 连不上目录（地址、端口、证书）：可重试，并提示管理员检查方向，界面不当作平台缺陷（ADR-550）
		s.o.Logger.ErrorContext(ctx, "LDAP 认证失败", "idp", row.id, "err", err)
		e := contract.Errorf(contract.CodeUnavailable, "暂时连不上公司目录，请稍后重试，或请管理员检查目录地址与证书")
		e.Retryable = true
		writeErr(w, e)
		return
	}
	u, err := s.resolveExternal(ctx, row, cfg.LinkRules, ext)
	if errors.Is(err, errNotAllowed) {
		writeErr(w, errLoginFailed())
		return
	}
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "映射 LDAP 用户失败", "idp", row.id, "err", err)
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法登录"))
		return
	}
	// 计数按登录时输入的用户名；映射到的平台用户名可能不同，两者都清除。
	if u.username != username {
		_ = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q("clear_failures"), failureKey(username))
			return err
		})
	}
	s.passwordVerified(w, r, u)
}

// checkDirectoryPassword 为没有本地密码的用户校验目录密码（重新认证，第 9.2.4 节）：依次尝试该用户关联的、启用的 LDAP IdP。
func (s *Service) checkDirectoryPassword(ctx context.Context, userID uuid.UUID, password string) (bool, error) {
	type ident struct {
		row     *idpRow
		subject string
	}
	var ids []ident
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q("user_ldap_identities"), userID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			it := ident{row: &idpRow{kind: IdPKindLDAP}}
			if err := rows.Scan(&it.row.id, &it.row.name, &it.row.config, &it.row.secretEnc, &it.subject); err != nil {
				return err
			}
			ids = append(ids, it)
		}
		return rows.Err()
	})
	if err != nil {
		return false, err
	}
	var lastErr error
	for _, it := range ids {
		cfg, err := parseLDAPConfig(it.row)
		if err != nil {
			lastErr = err
			continue
		}
		var filter string
		if strings.EqualFold(cfg.SubjectAttr(), "dn") {
			dn, err := ldap.ParseDN(it.subject)
			if err != nil || len(dn.RDNs) == 0 || len(dn.RDNs[0].Attributes) == 0 {
				lastErr = fmt.Errorf("无效的 DN %q", it.subject)
				continue
			}
			a := dn.RDNs[0].Attributes[0]
			filter = "(" + a.Type + "=" + ldap.EscapeFilter(a.Value) + ")"
		} else if filter, err = subjectFilter(cfg, it.subject); err != nil {
			lastErr = err
			continue
		}
		ext, err := s.ldapAuthenticate(it.row, cfg, filter, password)
		if errors.Is(err, errLDAPCredentials) {
			continue
		}
		if err != nil {
			lastErr = err
			continue
		}
		if ext.Subject == it.subject {
			return true, nil
		}
	}
	return false, lastErr
}
