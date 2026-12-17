package orgsync_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/go-ldap/ldap/v3"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
)

// fakeDirectory 是 LDAP 搜索的接口桩：按过滤器返回条目，记录请求与分页大小（不连接真实目录）。
type fakeDirectory struct {
	users, ous, groups []*ldap.Entry
	reqs               []*ldap.SearchRequest
	pages              []uint32
	closed             bool
	err                error
}

func (f *fakeDirectory) SearchWithPaging(req *ldap.SearchRequest, size uint32) (*ldap.SearchResult, error) {
	f.reqs = append(f.reqs, req)
	f.pages = append(f.pages, size)
	if f.err != nil {
		return nil, f.err
	}
	switch {
	case strings.Contains(req.Filter, "organizationalUnit"):
		return &ldap.SearchResult{Entries: f.ous}, nil
	case strings.Contains(req.Filter, "group"):
		return &ldap.SearchResult{Entries: f.groups}, nil
	}
	return &ldap.SearchResult{Entries: f.users}, nil
}

func (f *fakeDirectory) Close() error { f.closed = true; return nil }

type dialRecord struct {
	cfg    platform.LDAPConfig
	secret string
}

func ldapSource(f *fakeDirectory, rec *dialRecord) *orgsync.LDAP {
	return &orgsync.LDAP{Dial: func(_ context.Context, cfg platform.LDAPConfig, secret string) (orgsync.LDAPSearcher, error) {
		if rec != nil {
			*rec = dialRecord{cfg: cfg, secret: secret}
		}
		return f, nil
	}}
}

func ldapCred(extra map[string]any) platform.IdPCredentials {
	cfg := map[string]any{"url": "ldaps://ldap.corp.example", "baseDn": "dc=corp,dc=example", "bindDn": "cn=svc,dc=corp,dc=example"}
	for k, v := range extra {
		cfg[k] = v
	}
	return platform.IdPCredentials{IdPID: "idp-ldap", Kind: platform.IdPKindLDAP, Secret: "fake-bind-pass", Config: cfg,
		Sync: platform.OrgSyncConfig{Provider: platform.SyncProviderLDAP, Enabled: true}}
}

func person(dn, uid, uuid string, extra map[string][]string) *ldap.Entry {
	a := map[string][]string{"uid": {uid}, "entryUUID": {uuid}, "displayName": {strings.ToUpper(uid)}, "mail": {strings.ToLower(uid) + "@corp.example"}}
	for k, v := range extra {
		a[k] = v
	}
	return ldap.NewEntry(dn, a)
}

func deptByCode(d *platform.Directory, code string) *platform.DirectoryDepartment {
	for i := range d.Departments {
		if d.Departments[i].Code == code {
			return &d.Departments[i]
		}
	}
	return nil
}

func userBySub(d *platform.Directory, sub string) *platform.DirectoryUser {
	for i := range d.Users {
		if d.Users[i].Subject == sub {
			return &d.Users[i]
		}
	}
	return nil
}

// 第 9.4.1 节 LDAP：部门按 OU 构造树，上级与部门负责人按 DN 解析，禁用位、分页、岗位映射。
func TestLDAPFetchOU(t *testing.T) {
	const tech, dev = "ou=Tech,dc=corp,dc=example", "ou=Dev,ou=Tech,dc=corp,dc=example"
	f := &fakeDirectory{
		ous: []*ldap.Entry{
			ldap.NewEntry(tech, map[string][]string{"ou": {"Tech"}, "managedBy": {"uid=alice," + tech}}),
			ldap.NewEntry(dev, map[string][]string{"ou": {"Dev"}}),
		},
		users: []*ldap.Entry{
			person("uid=alice,"+tech, "Alice", "u-alice", map[string][]string{"title": {"技术总监"}}),
			person("uid=bob,"+dev, "bob", "u-bob", map[string][]string{"manager": {"UID=alice," + strings.ToUpper(tech)}, "title": {"工程师"}}),
			person("uid=carol,"+dev, "carol", "u-carol", map[string][]string{"userAccountControl": {"514"}}),
			person("uid=dave,"+dev, "dave", "u-dave", map[string][]string{"nsAccountLock": {"TRUE"}}),
			person("cn=nouuid,"+dev, "nouuid", "", nil),
			person("uid=frank,"+dev, "frank", "u-frank", map[string][]string{"employeeLeft": {"yes"}}),
			person("uid=erin,cn=users,dc=corp,dc=example", "erin", "u-erin", map[string][]string{"userAccountControl": {"512"}}),
		},
	}
	var rec dialRecord
	src := ldapSource(f, &rec)
	if src.Provider() != platform.SyncProviderLDAP {
		t.Fatalf("provider = %q", src.Provider())
	}
	dir, err := src.Fetch(context.Background(), ldapCred(map[string]any{"positionMap": map[string]any{"技术总监": "CTO"}, "attributes": map[string]any{"disabled": "employeeLeft"}}))
	if err != nil {
		t.Fatal(err)
	}
	if rec.secret != "fake-bind-pass" || rec.cfg.BaseDN != "dc=corp,dc=example" {
		t.Fatalf("拨号参数 %+v", rec)
	}
	if !f.closed {
		t.Fatal("连接未关闭")
	}
	for _, p := range f.pages {
		if p != 500 {
			t.Fatalf("分页大小 %v，应为默认 500", f.pages)
		}
	}
	techCode, devCode := orgsync.DeptCode("ldap", strings.ToLower(tech)), orgsync.DeptCode("ldap", strings.ToLower(dev))
	td, dd := deptByCode(dir, techCode), deptByCode(dir, devCode)
	if td == nil || dd == nil {
		t.Fatalf("部门 %+v", dir.Departments)
	}
	if td.Name != "Tech" || td.ParentCode != "" || td.LeaderSub != "u-alice" {
		t.Fatalf("Tech = %+v", td)
	}
	if dd.Name != "Dev" || dd.ParentCode != techCode || dd.LeaderSub != "" {
		t.Fatalf("Dev = %+v", dd)
	}
	if len(dir.Users) != 6 {
		t.Fatalf("人员 %d（缺少标识的条目应跳过）", len(dir.Users))
	}
	a := userBySub(dir, "u-alice")
	if a.Username != "alice" || a.DisplayName != "ALICE" || a.Email != "alice@corp.example" || !a.Active {
		t.Fatalf("alice = %+v", a)
	}
	if !dir.PositionsMapped {
		t.Fatal("配置了 positionMap 时目录应标记 PositionsMapped")
	}
	if len(a.Departments) != 1 || a.Departments[0] != (platform.DirectoryMembership{Code: techCode, Primary: true, Title: "技术总监", PositionCode: "CTO"}) {
		t.Fatalf("alice 部门 %+v", a.Departments)
	}
	b := userBySub(dir, "u-bob")
	if b.ManagerSub != "u-alice" || b.Departments[0].Code != devCode || b.Departments[0].PositionCode != "" {
		t.Fatalf("bob = %+v", b)
	}
	if userBySub(dir, "u-carol").Active || userBySub(dir, "u-dave").Active || userBySub(dir, "u-frank").Active {
		t.Fatal("禁用位未识别")
	}
	if e := userBySub(dir, "u-erin"); !e.Active || len(e.Departments) != 0 {
		t.Fatalf("不在 OU 中的人员 = %+v", e)
	}
}

// AD：objectGUID 按十六进制编码；部门取 department 属性。
func TestLDAPFetchADAttribute(t *testing.T) {
	guid := string([]byte{0x01, 0xab, 0xff})
	f := &fakeDirectory{users: []*ldap.Entry{
		ldap.NewEntry("CN=Zhang San,OU=Staff,DC=corp,DC=example", map[string][]string{"objectGUID": {guid}, "sAMAccountName": {"ZhangSan"},
			"displayName": {"张三"}, "department": {"财务部"}, "userAccountControl": {"66048"}}),
	}}
	cred := ldapCred(map[string]any{"departmentFrom": "attribute"})
	cred.Config["attributes"] = map[string]any{"subject": "objectGUID", "username": "sAMAccountName"}
	dir, err := ldapSource(f, nil).Fetch(context.Background(), cred)
	if err != nil {
		t.Fatal(err)
	}
	if dir.PositionsMapped {
		t.Fatal("未配置 positionMap 时不应标记 PositionsMapped")
	}
	u := userBySub(dir, "01abff")
	if u == nil || u.Username != "zhangsan" || !u.Active {
		t.Fatalf("人员 %+v", dir.Users)
	}
	code := orgsync.DeptCode("ldap", "attr:财务部")
	if d := deptByCode(dir, code); d == nil || d.Name != "财务部" || len(dir.Departments) != 1 {
		t.Fatalf("部门 %+v", dir.Departments)
	}
	if len(u.Departments) != 1 || u.Departments[0].Code != code || !u.Departments[0].Primary {
		t.Fatalf("成员关系 %+v", u.Departments)
	}
	for _, r := range f.reqs {
		if strings.Contains(r.Filter, "organizationalUnit") {
			t.Fatal("attribute 模式不应搜索 OU")
		}
	}
}

// group 模式：组即部门，组嵌套构成上级关系，managedBy 为负责人。
func TestLDAPFetchGroups(t *testing.T) {
	const all, fin = "cn=all,ou=groups,dc=corp,dc=example", "cn=fin,ou=groups,dc=corp,dc=example"
	alice, bob := "uid=alice,ou=people,dc=corp,dc=example", "uid=bob,ou=people,dc=corp,dc=example"
	f := &fakeDirectory{
		users: []*ldap.Entry{person(alice, "alice", "u-a", nil), person(bob, "bob", "u-b", nil)},
		groups: []*ldap.Entry{
			ldap.NewEntry(all, map[string][]string{"cn": {"全体"}, "member": {fin, alice}}),
			ldap.NewEntry(fin, map[string][]string{"cn": {"财务"}, "member": {bob, alice}, "managedBy": {bob}}),
		},
	}
	dir, err := ldapSource(f, nil).Fetch(context.Background(), ldapCred(map[string]any{"departmentFrom": "group", "pageSize": 100}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.pages, []uint32{100, 100}) {
		t.Fatalf("分页 %v", f.pages)
	}
	allCode, finCode := orgsync.DeptCode("ldap", all), orgsync.DeptCode("ldap", fin)
	if d := deptByCode(dir, finCode); d == nil || d.ParentCode != allCode || d.Name != "财务" || d.LeaderSub != "u-b" {
		t.Fatalf("财务 = %+v", d)
	}
	if d := deptByCode(dir, allCode); d == nil || d.ParentCode != "" {
		t.Fatalf("全体 = %+v", d)
	}
	a := userBySub(dir, "u-a")
	if len(a.Departments) != 2 || !a.Departments[0].Primary || a.Departments[1].Primary {
		t.Fatalf("alice 成员关系 %+v", a.Departments)
	}
	if b := userBySub(dir, "u-b"); len(b.Departments) != 1 || b.Departments[0].Code != finCode {
		t.Fatalf("bob 成员关系 %+v", b.Departments)
	}
}

func TestLDAPFetchErrors(t *testing.T) {
	f := &fakeDirectory{err: errors.New("服务器忙")}
	if _, err := ldapSource(f, nil).Fetch(context.Background(), ldapCred(nil)); err == nil || !f.closed {
		t.Fatalf("搜索失败应返回错误并关闭连接: %v", err)
	}
	bad := ldapCred(map[string]any{"departmentFrom": "nope"})
	if _, err := ldapSource(&fakeDirectory{}, nil).Fetch(context.Background(), bad); err == nil {
		t.Fatal("未知的部门来源应报错")
	}
	noBase := ldapCred(nil)
	delete(noBase.Config, "baseDn")
	if _, err := ldapSource(&fakeDirectory{}, nil).Fetch(context.Background(), noBase); err == nil {
		t.Fatal("缺少 baseDn 应报错")
	}
}
