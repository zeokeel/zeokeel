package orgsync

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// WeComBaseURL 是企业微信 API 的默认地址。
const WeComBaseURL = "https://qyapi.weixin.qq.com"

// WeCom 是企业微信通讯录适配器（第 9.4.1 节）。
type WeCom struct {
	Client  *outbound.Client
	BaseURL string // 为空时为 WeComBaseURL（测试中指向伪造服务）
}

var _ platform.DirectorySource = (*WeCom)(nil)

// Provider 实现 platform.DirectorySource。
func (*WeCom) Provider() string { return platform.SyncProviderWeCom }

func (w *WeCom) base() string {
	if w.BaseURL == "" {
		return WeComBaseURL
	}
	return strings.TrimRight(w.BaseURL, "/")
}

// DeptCode 返回提供方部门 ID 对应的 department.code（<provider>:<外部 ID>）。
func DeptCode(provider, id string) string { return provider + ":" + id }

type wecomDept struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	ParentID int64    `json:"parentid"`
	Order    int64    `json:"order"`
	Leaders  []string `json:"department_leader"`
}

type wecomUser struct {
	UserID       string   `json:"userid"`
	Name         string   `json:"name"`
	Department   []int64  `json:"department"`
	MainDept     int64    `json:"main_department"`
	Position     string   `json:"position"`
	Mobile       string   `json:"mobile"`
	Email        string   `json:"email"`
	BizMail      string   `json:"biz_mail"`
	Status       int      `json:"status"`
	DirectLeader []string `json:"direct_leader"`
}

// Fetch 实现 platform.DirectorySource。
func (w *WeCom) Fetch(ctx context.Context, cred platform.IdPCredentials) (*platform.Directory, error) {
	if cred.Sync.CorpID == "" {
		return nil, fmt.Errorf("企业微信同步缺少 corpId")
	}
	var tok struct {
		apiError
		AccessToken string `json:"access_token"`
	}
	q := url.Values{"corpid": {cred.Sync.CorpID}, "corpsecret": {cred.Secret}}
	if err := callJSON(ctx, w.Client, "GET", w.base()+"/cgi-bin/gettoken?"+q.Encode(), nil, &tok); err != nil {
		return nil, err
	}
	if err := tok.check("gettoken"); err != nil {
		return nil, err
	}
	q = url.Values{"access_token": {tok.AccessToken}}
	if cred.Sync.RootDepartment != "" {
		q.Set("id", cred.Sync.RootDepartment)
	}
	var dl struct {
		apiError
		Department []wecomDept `json:"department"`
	}
	if err := callJSON(ctx, w.Client, "GET", w.base()+"/cgi-bin/department/list?"+q.Encode(), nil, &dl); err != nil {
		return nil, err
	}
	if err := dl.check("department/list"); err != nil {
		return nil, err
	}
	p := platform.SyncProviderWeCom
	code := func(id int64) string { return DeptCode(p, strconv.FormatInt(id, 10)) }
	inScope := map[int64]bool{}
	for _, d := range dl.Department {
		inScope[d.ID] = true
	}
	dir := &platform.Directory{Departments: []platform.DirectoryDepartment{}, Users: []platform.DirectoryUser{}}
	for _, d := range dl.Department {
		dd := platform.DirectoryDepartment{Code: code(d.ID), Name: d.Name, Sort: int(d.Order)}
		if inScope[d.ParentID] && d.ParentID != d.ID {
			dd.ParentCode = code(d.ParentID)
		}
		if len(d.Leaders) > 0 {
			dd.LeaderSub = d.Leaders[0]
		}
		dir.Departments = append(dir.Departments, dd)
	}
	seen := map[string]bool{}
	for _, d := range dl.Department {
		var ul struct {
			apiError
			UserList []wecomUser `json:"userlist"`
		}
		q := url.Values{"access_token": {tok.AccessToken}, "department_id": {strconv.FormatInt(d.ID, 10)}}
		if err := callJSON(ctx, w.Client, "GET", w.base()+"/cgi-bin/user/list?"+q.Encode(), nil, &ul); err != nil {
			return nil, err
		}
		if err := ul.check("user/list"); err != nil {
			return nil, err
		}
		for _, u := range ul.UserList {
			if u.UserID == "" || seen[u.UserID] {
				continue
			}
			seen[u.UserID] = true
			dir.Users = append(dir.Users, wecomToUser(u, inScope, code))
		}
	}
	return dir, nil
}

func wecomToUser(u wecomUser, inScope map[int64]bool, code func(int64) string) platform.DirectoryUser {
	email := u.Email
	if email == "" {
		email = u.BizMail
	}
	du := platform.DirectoryUser{Subject: u.UserID, Username: strings.ToLower(u.UserID), IMUserID: u.UserID, DisplayName: u.Name, Email: email,
		Phone: u.Mobile, Active: u.Status == 1 || u.Status == 4}
	if len(u.DirectLeader) > 0 {
		du.ManagerSub = u.DirectLeader[0]
	}
	main := u.MainDept
	if !inScope[main] {
		main = 0
	}
	for _, id := range u.Department {
		if !inScope[id] {
			continue
		}
		if main == 0 {
			main = id
		}
		du.Departments = append(du.Departments, platform.DirectoryMembership{Code: code(id), Primary: id == main, Title: u.Position})
	}
	return du
}
