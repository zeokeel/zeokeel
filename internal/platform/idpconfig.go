package platform

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// IdP 配置（platform.idp.config，第 9.1.1 节）的唯一类型定义：platform.idp.create / update 用它校验与规范化，
// auth 用它解析登录配置。JSON 字段一律 camelCase。

// 默认值（第 9.1.1 节）。
var DefaultOIDCScopes = []string{"openid", "profile", "email"}

const (
	DefaultLDAPUserFilter = "(&(objectClass=person)(uid={username}))"
	DefaultOIDCSubject    = "sub"
)

// LinkRules 是首次登录时关联已有本地账号的规则（OIDC 与 LDAP 共用）。
type LinkRules struct {
	// ExistingUsersOnly 为 true 时不自动创建用户（"仅允许已存在的用户"），未能关联时拒绝登录。
	ExistingUsersOnly bool `json:"existingUsersOnly,omitempty"`
	// LinkEmail 按 email 关联（要求 email 已验证，小写比较）。
	LinkEmail bool `json:"linkEmail,omitempty"`
	// LinkUsername 按用户名关联；只应对用户名由企业统一分配的 IdP 开启。
	LinkUsername bool `json:"linkUsername,omitempty"`
}

// OIDCClaims 是声明名映射（企业微信、钉钉、飞书等使用非标准声明名时配置）；空串表示默认值。
type OIDCClaims struct {
	// Subject 是外部身份标识（user_identity.subject）的声明，默认 sub；钉钉配置为 unionid（第 9.4.1 节）。
	Subject       string `json:"subject,omitempty"`
	Username      string `json:"username,omitempty"`
	Email         string `json:"email,omitempty"`
	EmailVerified string `json:"emailVerified,omitempty"`
	Name          string `json:"name,omitempty"`
}

// OIDCEndpoints 是不提供发现文档的 IdP 的手工端点配置。
type OIDCEndpoints struct {
	AuthorizationEndpoint string   `json:"authorizationEndpoint"`
	TokenEndpoint         string   `json:"tokenEndpoint"`
	JWKSURI               string   `json:"jwksUri"`
	UserInfoEndpoint      string   `json:"userinfoEndpoint,omitempty"`
	Algorithms            []string `json:"idTokenSigningAlgValuesSupported,omitempty"`
}

// OIDCConfig 是 kind = oidc 的 platform.idp.config；客户端密钥存在 platform.idp.secret（加密）。
type OIDCConfig struct {
	LinkRules
	Issuer          string         `json:"issuer"`
	ClientID        string         `json:"clientId"`
	Scopes          []string       `json:"scopes,omitempty"`
	Endpoints       *OIDCEndpoints `json:"endpoints,omitempty"`
	Claims          OIDCClaims     `json:"claims,omitzero"`
	UseUserInfo     bool           `json:"useUserInfo,omitempty"`
	TokenAuthMethod string         `json:"tokenAuthMethod,omitempty"`
	// CACert 是额外信任的 CA 证书（PEM，可多张）：IdP 使用企业内部 CA 签发的证书时填写；系统根证书始终信任（ADR-550）。
	CACert string `json:"caCert,omitempty"`
}

// LDAPAttributes 是 LDAP 条目到用户信息的属性映射；空串表示默认值。
type LDAPAttributes struct {
	Subject  string `json:"subject,omitempty"`
	Username string `json:"username,omitempty"`
	Email    string `json:"email,omitempty"`
	Name     string `json:"name,omitempty"`
	// 以下用于组织同步（ADR-078）。
	Manager    string `json:"manager,omitempty"`    // 直属上级（DN）属性，默认 manager
	Title      string `json:"title,omitempty"`      // 职务属性，默认 title
	Department string `json:"department,omitempty"` // departmentFrom = attribute 时的部门属性，默认 department
	Leader     string `json:"leader,omitempty"`     // OU / 组的负责人（DN）属性，默认 managedBy（AD）
	// Disabled 是另行表示停用的属性（值为 true / 1 / yes 时视为离职）；AD 的 userAccountControl 0x2 与 nsAccountLock 始终识别。
	Disabled string `json:"disabled,omitempty"`
}

// LDAPConfig 是 kind = ldap 的 platform.idp.config；服务账号绑定密码存在 platform.idp.secret（加密）。
type LDAPConfig struct {
	LinkRules
	URL      string `json:"url"`
	StartTLS bool   `json:"startTls,omitempty"`
	// CACert 是额外信任的 CA 证书（PEM），用于 ldaps:// 与 StartTLS（ADR-550）。
	CACert        string         `json:"caCert,omitempty"`
	AllowInsecure bool           `json:"allowInsecure,omitempty"`
	BindDN        string         `json:"bindDn,omitempty"`
	BaseDN        string         `json:"baseDn"`
	UserFilter    string         `json:"userFilter,omitempty"`
	Attributes    LDAPAttributes `json:"attributes,omitzero"`
	EmailVerified bool           `json:"emailVerified,omitempty"`
	// 以下用于组织同步（platform.idp.sync.provider = ldap，ADR-078）。
	// SyncUserFilter 是同步时搜索人员的过滤器（不含 {username}），默认 (objectClass=person)；
	// AD 建议 (&(objectCategory=person)(objectClass=user))。
	SyncUserFilter string `json:"syncUserFilter,omitempty"`
	DepartmentFrom string `json:"departmentFrom,omitempty"` // ou | attribute | group，默认 ou
	GroupFilter    string `json:"groupFilter,omitempty"`    // departmentFrom = group 时搜索组的过滤器
	PageSize       int    `json:"pageSize,omitempty"`       // 分页大小（Paged Results 控件），默认 500，上限 1000
	// PositionMap 把职务文本映射为岗位编码（platform.position.code）；未映射的职务只写入成员关系的职务。
	PositionMap map[string]string `json:"positionMap,omitempty"`
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// SubjectClaim 返回外部身份标识的声明名（默认 sub）。
func (c *OIDCConfig) SubjectClaim() string { return orDefault(c.Claims.Subject, DefaultOIDCSubject) }

func (c *LDAPConfig) SubjectAttr() string  { return orDefault(c.Attributes.Subject, "entryUUID") }
func (c *LDAPConfig) UsernameAttr() string { return orDefault(c.Attributes.Username, "uid") }
func (c *LDAPConfig) EmailAttr() string    { return orDefault(c.Attributes.Email, "mail") }
func (c *LDAPConfig) NameAttr() string     { return orDefault(c.Attributes.Name, "displayName") }

// Filter 返回用户搜索过滤器模板（默认 DefaultLDAPUserFilter）。
func (c *LDAPConfig) Filter() string { return orDefault(c.UserFilter, DefaultLDAPUserFilter) }

// validCACert 校验可选的 CA 证书：为空，或至少包含一张可解析的 PEM 证书。
func validCACert(pemText string) error {
	if strings.TrimSpace(pemText) == "" {
		return nil
	}
	if !x509.NewCertPool().AppendCertsFromPEM([]byte(pemText)) {
		return errors.New("caCert 不是有效的 PEM 证书（应以 -----BEGIN CERTIFICATE----- 开头）")
	}
	return nil
}

// TrustedRoots 返回校验 LDAP 服务器证书的证书池：没有 caCert 时为 base（nil 表示系统根证书）；
// 有 caCert 时为系统根证书加上 caCert（ADR-550）。
func (c *LDAPConfig) TrustedRoots(base *x509.CertPool) (*x509.CertPool, error) {
	if strings.TrimSpace(c.CACert) == "" {
		return base, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM([]byte(c.CACert)) {
		return nil, errors.New("caCert 不是有效的 PEM 证书")
	}
	return pool, nil
}

func httpsURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && u.Scheme == "https"
}

// Validate 校验 OIDC 配置（第 9.1.1 节）。
func (c *OIDCConfig) Validate() error {
	if !httpsURL(c.Issuer) {
		return errors.New("issuer 必须是 https 地址")
	}
	if c.ClientID == "" {
		return errors.New("clientId 必填")
	}
	if err := validCACert(c.CACert); err != nil {
		return err
	}
	if len(c.Scopes) > 0 && !slices.Contains(c.Scopes, "openid") {
		return errors.New("scopes 必须包含 openid")
	}
	switch c.TokenAuthMethod {
	case "", "client_secret_basic", "client_secret_post":
	default:
		return fmt.Errorf("不支持的 tokenAuthMethod %q", c.TokenAuthMethod)
	}
	if e := c.Endpoints; e != nil {
		for _, u := range []string{e.AuthorizationEndpoint, e.TokenEndpoint, e.JWKSURI} {
			if !httpsURL(u) {
				return errors.New("endpoints 中的 authorizationEndpoint、tokenEndpoint、jwksUri 必须是 https 地址")
			}
		}
		if e.UserInfoEndpoint != "" && !httpsURL(e.UserInfoEndpoint) {
			return errors.New("userinfoEndpoint 必须是 https 地址")
		}
	}
	return nil
}

// Validate 校验 LDAP 配置（第 9.1.1 节）。
func (c *LDAPConfig) Validate() error {
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" || (u.Scheme != "ldap" && u.Scheme != "ldaps") {
		return errors.New("url 必须是 ldap:// 或 ldaps:// 地址")
	}
	if u.Scheme == "ldap" && !c.StartTLS && !c.AllowInsecure {
		return errors.New("ldap:// 必须开启 startTls（或显式 allowInsecure）")
	}
	if err := validCACert(c.CACert); err != nil {
		return err
	}
	if c.BaseDN == "" {
		return errors.New("baseDn 必填")
	}
	if c.UserFilter != "" && !strings.Contains(c.UserFilter, "{username}") {
		return errors.New("userFilter 必须包含 {username}")
	}
	return c.validateSync()
}

// LDAP / AD 组织同步的部门来源（LDAPConfig.DepartmentFrom，ADR-078）。
const (
	LDAPDeptFromOU        = "ou"        // 按人员 DN 的 OU 路径构造部门树（默认）
	LDAPDeptFromAttribute = "attribute" // 取人员的部门属性（扁平，无上下级）
	LDAPDeptFromGroup     = "group"     // 取 groupFilter 下的组，组嵌套构成上下级
)

// LDAP 组织同步的默认值（第 9.4.1 节 LDAP 列）。
const (
	DefaultLDAPSyncUserFilter  = "(objectClass=person)"
	DefaultLDAPSyncGroupFilter = "(|(objectClass=groupOfNames)(objectClass=groupOfUniqueNames)(objectClass=group))"
	DefaultLDAPSyncPageSize    = 500
)

func (c *LDAPConfig) SyncFilter() string {
	return orDefault(c.SyncUserFilter, DefaultLDAPSyncUserFilter)
}
func (c *LDAPConfig) GroupsFilter() string {
	return orDefault(c.GroupFilter, DefaultLDAPSyncGroupFilter)
}
func (c *LDAPConfig) DeptFrom() string    { return orDefault(c.DepartmentFrom, LDAPDeptFromOU) }
func (c *LDAPConfig) DeptAttr() string    { return orDefault(c.Attributes.Department, "department") }
func (c *LDAPConfig) ManagerAttr() string { return orDefault(c.Attributes.Manager, "manager") }
func (c *LDAPConfig) TitleAttr() string   { return orDefault(c.Attributes.Title, "title") }
func (c *LDAPConfig) LeaderAttr() string  { return orDefault(c.Attributes.Leader, "managedBy") }

// Page 返回同步分页大小（默认 500）。
func (c *LDAPConfig) Page() uint32 {
	if c.PageSize <= 0 {
		return DefaultLDAPSyncPageSize
	}
	return uint32(c.PageSize)
}

// validateSync 校验组织同步相关字段（ADR-078）。
func (c *LDAPConfig) validateSync() error {
	switch c.DeptFrom() {
	case LDAPDeptFromOU, LDAPDeptFromAttribute, LDAPDeptFromGroup:
	default:
		return fmt.Errorf("departmentFrom 只能是 ou、attribute 或 group，不能是 %q", c.DepartmentFrom)
	}
	if strings.Contains(c.SyncUserFilter, "{username}") {
		return errors.New("syncUserFilter 不能包含 {username}（同步搜索全部人员）")
	}
	if c.PageSize < 0 || c.PageSize > 1000 {
		return errors.New("pageSize 必须在 1–1000 之间")
	}
	return nil
}
