package orgsync

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/url"
	"time"

	"github.com/go-ldap/ldap/v3"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// ldapTimeout 是连接、绑定与每次请求的超时（与 LDAP 登录相同，第 9.1.1 节）。
const ldapTimeout = 10 * time.Second

// LDAPSearcher 是同步用到的目录操作（*ldap.Conn 实现；测试用接口桩）。
type LDAPSearcher interface {
	SearchWithPaging(req *ldap.SearchRequest, pagingSize uint32) (*ldap.SearchResult, error)
	Close() error
}

// dialLDAP 连接目录并以服务账号绑定：ldaps:// 或 StartTLS（TLS 1.2 起），10 秒超时。与 internal/auth/ldap.go 的
// 登录连接策略一致（auth 属于第 1 层，platform 不能 import，这里保留最小的拨号逻辑）。LDAP 出站属于内网连接，
// 不经 internal/outbound（ADR-027、ADR-078）。
func dialLDAP(ctx context.Context, cfg platform.LDAPConfig, secret string, roots *x509.CertPool) (LDAPSearcher, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("LDAP 地址无效: %w", err)
	}
	if roots, err = cfg.TrustedRoots(roots); err != nil {
		return nil, err
	}
	tc := &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12, RootCAs: roots}
	d := &net.Dialer{Timeout: ldapTimeout}
	if dl, ok := ctx.Deadline(); ok {
		d.Deadline = dl
	}
	conn, err := ldap.DialURL(cfg.URL, ldap.DialWithDialer(d), ldap.DialWithTLSConfig(tc))
	if err != nil {
		return nil, fmt.Errorf("连接 LDAP: %w", err)
	}
	conn.SetTimeout(ldapTimeout)
	if u.Scheme == "ldap" && cfg.StartTLS {
		if err := conn.StartTLS(tc); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("LDAP StartTLS: %w", err)
		}
	}
	if cfg.BindDN != "" {
		if err := conn.Bind(cfg.BindDN, secret); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("LDAP 服务账号绑定: %w", err)
		}
	}
	return conn, nil
}
