package orgsync

import (
	"context"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/go-ldap/ldap/v3"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// LDAP 是 LDAP / AD 目录的组织同步适配器（第 9.4.1 节，ADR-078）。
type LDAP struct {
	// RootCAs 校验 LDAP 服务器证书（ldaps:// 与 StartTLS）；nil 使用系统根证书。
	RootCAs *x509.CertPool
	// Dial 连接并绑定目录；为空时用 dialLDAP（测试中替换为接口桩）。
	Dial func(ctx context.Context, cfg platform.LDAPConfig, secret string) (LDAPSearcher, error)
}

var _ platform.DirectorySource = (*LDAP)(nil)

// Provider 实现 platform.DirectorySource。
func (*LDAP) Provider() string { return platform.SyncProviderLDAP }

// normDN 把 DN 规范化为小写、无多余空格的形式（DN → subject 映射与部门编码使用）；无法解析时原样小写。
func normDN(dn string) string {
	p, err := ldap.ParseDN(dn)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(dn))
	}
	return dnString(p.RDNs)
}

func dnString(rdns []*ldap.RelativeDN) string {
	parts := make([]string, 0, len(rdns))
	for _, r := range rdns {
		as := make([]string, 0, len(r.Attributes))
		for _, a := range r.Attributes {
			as = append(as, strings.ToLower(a.Type)+"="+strings.ToLower(a.Value))
		}
		parts = append(parts, strings.Join(as, "+"))
	}
	return strings.Join(parts, ",")
}

// ldapFetch 是一次同步读取的上下文。
type ldapFetch struct {
	cfg  platform.LDAPConfig
	conn LDAPSearcher
	base string
}

func (f *ldapFetch) search(filter string, attrs []string) ([]*ldap.Entry, error) {
	req := ldap.NewSearchRequest(f.base, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 0, int(ldapTimeout.Seconds()), false, filter, attrs, nil)
	res, err := f.conn.SearchWithPaging(req, f.cfg.Page())
	if err != nil {
		return nil, fmt.Errorf("LDAP 搜索 %s: %w", filter, err)
	}
	return res.Entries, nil
}

func attr(e *ldap.Entry, name string) string { return e.GetEqualFoldAttributeValue(name) }

// subject 按 IdP 的标识属性取外部身份（与 LDAP 登录相同：dn 用条目 DN，AD 二进制属性存为十六进制）。
func (f *ldapFetch) subject(e *ldap.Entry) string {
	switch sa := f.cfg.SubjectAttr(); {
	case strings.EqualFold(sa, "dn"):
		return e.DN
	case strings.EqualFold(sa, "objectGUID") || strings.EqualFold(sa, "objectSid"):
		return hex.EncodeToString(e.GetEqualFoldRawAttributeValue(sa))
	default:
		return attr(e, sa)
	}
}

// disabled 识别 AD 的 userAccountControl 0x2（ACCOUNTDISABLE）、389-DS / OpenLDAP 的 nsAccountLock，
// 以及配置的 attributes.disabled（值为 true / 1 / yes）。
func (f *ldapFetch) disabled(e *ldap.Entry) bool {
	if v := attr(e, "userAccountControl"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n&0x2 != 0 {
			return true
		}
	}
	if strings.EqualFold(attr(e, "nsAccountLock"), "true") {
		return true
	}
	if a := f.cfg.Attributes.Disabled; a != "" {
		switch strings.ToLower(strings.TrimSpace(attr(e, a))) {
		case "true", "1", "yes":
			return true
		}
	}
	return false
}

// Fetch 实现 platform.DirectorySource：服务账号绑定 → 分页搜索人员（及 OU / 组）→ 组装目录。
// 搜索失败时整次同步失败，不写入任何数据（第 9.4.1 节）。
func (l *LDAP) Fetch(ctx context.Context, cred platform.IdPCredentials) (*platform.Directory, error) {
	var cfg platform.LDAPConfig
	raw, err := json.Marshal(cred.Config)
	if err != nil {
		return nil, fmt.Errorf("LDAP 配置无效: %w", err)
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("LDAP 配置无效: %w", err)
	}
	if cfg.URL == "" || cfg.BaseDN == "" {
		return nil, errors.New("LDAP 同步缺少 url 或 baseDn")
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("LDAP 配置无效: %w", err)
	}
	dial := l.Dial
	if dial == nil {
		dial = func(ctx context.Context, c platform.LDAPConfig, secret string) (LDAPSearcher, error) {
			return dialLDAP(ctx, c, secret, l.RootCAs)
		}
	}
	conn, err := dial(ctx, cfg, cred.Secret)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	f := &ldapFetch{cfg: cfg, conn: conn, base: cfg.BaseDN}
	if cred.Sync.RootDepartment != "" {
		f.base = cred.Sync.RootDepartment // 只同步该 DN 及其下级
	}
	return f.fetch()
}

func (f *ldapFetch) fetch() (*platform.Directory, error) {
	attrs := []string{f.cfg.UsernameAttr(), f.cfg.EmailAttr(), f.cfg.NameAttr(), f.cfg.ManagerAttr(), f.cfg.TitleAttr(),
		"userAccountControl", "nsAccountLock", "telephoneNumber", "mobile"}
	if f.cfg.Attributes.Disabled != "" {
		attrs = append(attrs, f.cfg.Attributes.Disabled)
	}
	if sa := f.cfg.SubjectAttr(); !strings.EqualFold(sa, "dn") {
		attrs = append(attrs, sa)
	}
	if f.cfg.DeptFrom() == platform.LDAPDeptFromAttribute {
		attrs = append(attrs, f.cfg.DeptAttr())
	}
	entries, err := f.search(f.cfg.SyncFilter(), attrs)
	if err != nil {
		return nil, err
	}
	// 先建立 DN → subject 映射（上级、负责人按 DN 引用人员）
	subByDN := map[string]string{}
	var people []*ldap.Entry
	for _, e := range entries {
		sub := f.subject(e)
		if sub == "" {
			continue // 缺少标识属性的条目无法与登录身份对应，跳过
		}
		subByDN[normDN(e.DN)] = sub
		people = append(people, e)
	}
	dir := &platform.Directory{PositionsMapped: len(f.cfg.PositionMap) > 0}
	members := map[string][]platform.DirectoryMembership{} // subject → 成员关系
	switch f.cfg.DeptFrom() {
	case platform.LDAPDeptFromOU:
		err = f.ouDepartments(dir, people, subByDN, members)
	case platform.LDAPDeptFromAttribute:
		f.attrDepartments(dir, people, subByDN, members)
	case platform.LDAPDeptFromGroup:
		err = f.groupDepartments(dir, subByDN, members)
	}
	if err != nil {
		return nil, err
	}
	for _, e := range people {
		sub := subByDN[normDN(e.DN)]
		phone := attr(e, "mobile")
		if phone == "" {
			phone = attr(e, "telephoneNumber")
		}
		u := platform.DirectoryUser{Subject: sub, Username: strings.ToLower(attr(e, f.cfg.UsernameAttr())),
			DisplayName: attr(e, f.cfg.NameAttr()), Email: attr(e, f.cfg.EmailAttr()), Phone: phone,
			ManagerSub: subByDN[normDN(attr(e, f.cfg.ManagerAttr()))], Active: !f.disabled(e)}
		if u.DisplayName == "" {
			u.DisplayName = u.Username
		}
		title := attr(e, f.cfg.TitleAttr())
		for i, m := range members[sub] {
			m.Primary = i == 0
			m.Title = title
			m.PositionCode = f.cfg.PositionMap[title]
			u.Departments = append(u.Departments, m)
		}
		dir.Users = append(dir.Users, u)
	}
	return dir, nil
}

// ouDepartments：部门为 OU（含没有人员的 OU），上级为最近的上层 OU；人员属于其 DN 中最近的 OU。
func (f *ldapFetch) ouDepartments(dir *platform.Directory, people []*ldap.Entry, subByDN map[string]string, members map[string][]platform.DirectoryMembership) error {
	ous, err := f.search("(objectClass=organizationalUnit)", []string{"ou", f.cfg.LeaderAttr()})
	if err != nil {
		return err
	}
	type ou struct {
		name, leader string
	}
	known := map[string]*ou{}
	var order []string
	add := func(dn, name, leader string) {
		if _, ok := known[dn]; ok {
			return
		}
		known[dn] = &ou{name: name, leader: leader}
		order = append(order, dn)
	}
	for _, e := range ous {
		p, err := ldap.ParseDN(e.DN)
		if err != nil || len(p.RDNs) == 0 || !isOU(p.RDNs[0]) {
			continue
		}
		name := attr(e, "ou")
		if name == "" {
			name = p.RDNs[0].Attributes[0].Value
		}
		add(dnString(p.RDNs), name, subByDN[normDN(attr(e, f.cfg.LeaderAttr()))])
	}
	// 人员 DN 路径中出现、但 OU 搜索未返回的 OU（权限不足等）同样作为部门
	ouOf := func(dn string) []*ldap.RelativeDN {
		p, err := ldap.ParseDN(dn)
		if err != nil {
			return nil
		}
		for i := 1; i < len(p.RDNs); i++ {
			if isOU(p.RDNs[i]) {
				return p.RDNs[i:]
			}
		}
		return nil
	}
	for _, e := range people {
		if rdns := ouOf(e.DN); rdns != nil {
			code := dnString(rdns)
			add(code, rdns[0].Attributes[0].Value, "")
			members[subByDN[normDN(e.DN)]] = []platform.DirectoryMembership{{Code: DeptCode(platform.SyncProviderLDAP, code)}}
		}
	}
	for _, dn := range order {
		parent := ""
		if p, err := ldap.ParseDN(dn); err == nil {
			for i := 1; i < len(p.RDNs); i++ {
				if pd := dnString(p.RDNs[i:]); isOU(p.RDNs[i]) && known[pd] != nil {
					parent = DeptCode(platform.SyncProviderLDAP, pd)
					break
				}
			}
		}
		dir.Departments = append(dir.Departments, platform.DirectoryDepartment{Code: DeptCode(platform.SyncProviderLDAP, dn),
			ParentCode: parent, Name: known[dn].name, LeaderSub: known[dn].leader})
	}
	return nil
}

func isOU(r *ldap.RelativeDN) bool {
	return len(r.Attributes) > 0 && strings.EqualFold(r.Attributes[0].Type, "ou")
}

// attrDepartments：部门取人员的部门属性值（扁平），编码为 ldap:attr:<值>。
func (f *ldapFetch) attrDepartments(dir *platform.Directory, people []*ldap.Entry, subByDN map[string]string, members map[string][]platform.DirectoryMembership) {
	seen := map[string]bool{}
	for _, e := range people {
		name := strings.TrimSpace(attr(e, f.cfg.DeptAttr()))
		if name == "" {
			continue
		}
		code := DeptCode(platform.SyncProviderLDAP, "attr:"+name)
		if !seen[code] {
			seen[code] = true
			dir.Departments = append(dir.Departments, platform.DirectoryDepartment{Code: code, Name: name})
		}
		members[subByDN[normDN(e.DN)]] = []platform.DirectoryMembership{{Code: code}}
	}
}

// groupDepartments：部门为 groupFilter 下的组，组成员中的组为下级部门（取第一个包含它的组为上级）；
// 人员可属于多个组，按部门编码排序后第一个为主部门。
func (f *ldapFetch) groupDepartments(dir *platform.Directory, subByDN map[string]string, members map[string][]platform.DirectoryMembership) error {
	groups, err := f.search(f.cfg.GroupsFilter(), []string{"cn", "member", "uniqueMember", f.cfg.LeaderAttr()})
	if err != nil {
		return err
	}
	isGroup := map[string]bool{}
	for _, g := range groups {
		isGroup[normDN(g.DN)] = true
	}
	slices.SortFunc(groups, func(a, b *ldap.Entry) int { return strings.Compare(normDN(a.DN), normDN(b.DN)) })
	parent := map[string]string{}
	for _, g := range groups {
		gdn := normDN(g.DN)
		for _, m := range append(g.GetEqualFoldAttributeValues("member"), g.GetEqualFoldAttributeValues("uniqueMember")...) {
			mdn := normDN(m)
			if isGroup[mdn] {
				if _, ok := parent[mdn]; !ok && mdn != gdn {
					parent[mdn] = gdn
				}
				continue
			}
			if sub := subByDN[mdn]; sub != "" {
				code := DeptCode(platform.SyncProviderLDAP, gdn)
				if !slices.ContainsFunc(members[sub], func(x platform.DirectoryMembership) bool { return x.Code == code }) {
					members[sub] = append(members[sub], platform.DirectoryMembership{Code: code})
				}
			}
		}
	}
	for _, g := range groups {
		gdn := normDN(g.DN)
		name := attr(g, "cn")
		if name == "" {
			name = gdn
		}
		d := platform.DirectoryDepartment{Code: DeptCode(platform.SyncProviderLDAP, gdn), Name: name,
			LeaderSub: subByDN[normDN(attr(g, f.cfg.LeaderAttr()))]}
		if p, ok := parent[gdn]; ok {
			d.ParentCode = DeptCode(platform.SyncProviderLDAP, p)
		}
		dir.Departments = append(dir.Departments, d)
	}
	for sub, ms := range members {
		slices.SortFunc(ms, func(a, b platform.DirectoryMembership) int { return strings.Compare(a.Code, b.Code) })
		members[sub] = ms
	}
	return nil
}
