package orgsync

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// feishuRootDept 是飞书的根部门 ID。
const feishuRootDept = "0"

// Feishu 是飞书通讯录适配器（第 9.4.1 节，ADR-085）；协议实现在 internal/outbound/imapi。
type Feishu struct {
	API *imapi.Feishu
}

var _ platform.DirectorySource = (*Feishu)(nil)

// Provider 实现 platform.DirectorySource。
func (*Feishu) Provider() string { return platform.SyncProviderFeishu }

func cfgString(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// Fetch 实现 platform.DirectorySource：从 rootDepartment（默认根部门 0）逐层读取部门，再按部门读取直属人员。
func (f *Feishu) Fetch(ctx context.Context, cred platform.IdPCredentials) (*platform.Directory, error) {
	if cred.Secret == "" {
		return nil, errors.New("飞书同步缺少应用 Secret")
	}
	domain := cfgString(cred.Config, "domain")
	subjectField := cfgString(cred.Config, "subjectField")
	root := cred.Sync.RootDepartment
	if root == "" {
		root = feishuRootDept
	}
	var depts []imapi.FeishuDept
	if root != feishuRootDept {
		d, err := f.API.Department(ctx, domain, cred.ClientID, cred.Secret, root)
		if err != nil {
			return nil, err
		}
		if d.OpenDepartmentID == "" {
			d.OpenDepartmentID = root
		}
		depts = append(depts, d)
	}
	children, err := f.API.Departments(ctx, domain, cred.ClientID, cred.Secret, root)
	if err != nil {
		return nil, err
	}
	depts = append(depts, children...)

	p := platform.SyncProviderFeishu
	code := func(id string) string { return DeptCode(p, id) }
	inScope := map[string]bool{}
	for _, d := range depts {
		inScope[d.OpenDepartmentID] = true
	}

	// 人员：根部门本身（root 为 0 时）与范围内的每个部门，按 user_id 去重
	visit := []string{}
	if root == feishuRootDept {
		visit = append(visit, feishuRootDept)
	}
	for _, d := range depts {
		visit = append(visit, d.OpenDepartmentID)
	}
	var users []imapi.FeishuUser
	seen := map[string]bool{}
	for _, id := range visit {
		us, err := f.API.UsersByDepartment(ctx, domain, cred.ClientID, cred.Secret, id)
		if err != nil {
			return nil, err
		}
		for _, u := range us {
			key := "u:" + u.UserID
			if u.UserID == "" {
				key = "n:" + u.UnionID + "\x00" + u.OpenID
			}
			if seen[key] || (u.UserID == "" && u.UnionID == "" && u.OpenID == "") {
				continue
			}
			seen[key] = true
			users = append(users, u)
		}
	}
	subjectOf := func(u imapi.FeishuUser) string {
		switch subjectField {
		case platform.FeishuSubjectUnionID:
			return u.UnionID
		case platform.FeishuSubjectOpenID:
			return u.OpenID
		}
		return u.UserID
	}
	// leader_user_id 为 user_id 类型，换算为 subject
	byUserID := map[string]string{}
	for _, u := range users {
		if u.UserID != "" {
			byUserID[u.UserID] = subjectOf(u)
		}
	}

	dir := &platform.Directory{Departments: []platform.DirectoryDepartment{}, Users: []platform.DirectoryUser{}}
	for _, d := range depts {
		dd := platform.DirectoryDepartment{Code: code(d.OpenDepartmentID), Name: d.Name, Sort: int(d.Order), LeaderSub: byUserID[d.LeaderUserID]}
		if d.OpenDepartmentID != root && inScope[d.ParentDepartmentID] && d.ParentDepartmentID != d.OpenDepartmentID {
			dd.ParentCode = code(d.ParentDepartmentID)
		}
		dir.Departments = append(dir.Departments, dd)
	}
	for _, u := range users {
		sub := subjectOf(u)
		if sub == "" {
			continue
		}
		email := u.EnterpriseEmail
		if email == "" {
			email = u.Email
		}
		name := u.UserID
		if name == "" {
			name = sub
		}
		du := platform.DirectoryUser{Subject: sub, Username: strings.ToLower(name), DisplayName: u.Name, Email: email, Phone: u.Mobile,
			ManagerSub: byUserID[u.LeaderUserID], Active: !u.Status.IsResigned && !u.Status.IsFrozen, IMUserID: u.UserID}
		var ids []string
		for _, id := range u.DepartmentIDs {
			if inScope[id] && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		for i, id := range ids {
			du.Departments = append(du.Departments, platform.DirectoryMembership{Code: code(id), Primary: i == 0, Title: u.JobTitle})
		}
		dir.Users = append(dir.Users, du)
	}
	return dir, nil
}
