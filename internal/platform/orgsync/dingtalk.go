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

// 钉钉 API 的默认地址。
const (
	DingTalkAPIBaseURL  = "https://api.dingtalk.com"
	DingTalkOAPIBaseURL = "https://oapi.dingtalk.com"
)

// dingRootDept 是钉钉的根部门 ID。
const dingRootDept = "1"

// dingPageSize 是 /topapi/v2/user/list 的分页大小。
const dingPageSize = 100

// DingTalk 是钉钉通讯录适配器（第 9.4.1 节）。
type DingTalk struct {
	Client      *outbound.Client
	APIBaseURL  string // 新版 API（令牌），为空时为 DingTalkAPIBaseURL
	OAPIBaseURL string // 旧版 API（通讯录），为空时为 DingTalkOAPIBaseURL
}

var _ platform.DirectorySource = (*DingTalk)(nil)

// Provider 实现 platform.DirectorySource。
func (*DingTalk) Provider() string { return platform.SyncProviderDingTalk }

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return strings.TrimRight(s, "/")
}

type dingDept struct {
	DeptID   int64    `json:"dept_id"`
	Name     string   `json:"name"`
	ParentID int64    `json:"parent_id"`
	Order    int64    `json:"order"`
	Managers []string `json:"dept_manager_userid_list"`
}

type dingUser struct {
	UserID     string  `json:"userid"`
	UnionID    string  `json:"unionid"`
	Name       string  `json:"name"`
	Mobile     string  `json:"mobile"`
	Email      string  `json:"email"`
	OrgEmail   string  `json:"org_email"`
	Title      string  `json:"title"`
	DeptIDList []int64 `json:"dept_id_list"`
	Manager    string  `json:"manager_userid"`
}

// Fetch 实现 platform.DirectorySource。
func (d *DingTalk) Fetch(ctx context.Context, cred platform.IdPCredentials) (*platform.Directory, error) {
	rootS := cred.Sync.RootDepartment
	if rootS == "" {
		rootS = dingRootDept
	}
	root, err := strconv.ParseInt(rootS, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("钉钉 rootDepartment 必须是数字部门 ID: %q", rootS)
	}
	var tok struct {
		AccessToken string `json:"accessToken"`
	}
	if err := callJSON(ctx, d.Client, "POST", orDefault(d.APIBaseURL, DingTalkAPIBaseURL)+"/v1.0/oauth2/accessToken",
		map[string]string{"appKey": cred.ClientID, "appSecret": cred.Secret}, &tok); err != nil {
		return nil, err
	}
	if tok.AccessToken == "" {
		return nil, fmt.Errorf("钉钉 accessToken 为空")
	}
	oapi := orDefault(d.OAPIBaseURL, DingTalkOAPIBaseURL)
	call := func(path string, body, out any) error {
		return callJSON(ctx, d.Client, "POST", oapi+path+"?"+url.Values{"access_token": {tok.AccessToken}}.Encode(), body, out)
	}
	// 部门：自根部门广度优先。
	var depts []dingDept
	queue := []int64{root}
	visited := map[int64]bool{}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if visited[id] {
			continue
		}
		visited[id] = true
		var g struct {
			apiError
			Result dingDept `json:"result"`
		}
		if err := call("/topapi/v2/department/get", map[string]int64{"dept_id": id}, &g); err != nil {
			return nil, err
		}
		if err := g.check("department/get"); err != nil {
			return nil, err
		}
		depts = append(depts, g.Result)
		var s struct {
			apiError
			Result struct {
				IDs []int64 `json:"dept_id_list"`
			} `json:"result"`
		}
		if err := call("/topapi/v2/department/listsubid", map[string]int64{"dept_id": id}, &s); err != nil {
			return nil, err
		}
		if err := s.check("department/listsubid"); err != nil {
			return nil, err
		}
		queue = append(queue, s.Result.IDs...)
	}
	// 人员：每个部门分页读取，按 userid 去重。
	var users []dingUser
	seen := map[string]bool{}
	for _, dp := range depts {
		var cursor int64
		for {
			var l struct {
				apiError
				Result struct {
					HasMore    bool       `json:"has_more"`
					NextCursor int64      `json:"next_cursor"`
					List       []dingUser `json:"list"`
				} `json:"result"`
			}
			if err := call("/topapi/v2/user/list", map[string]int64{"dept_id": dp.DeptID, "cursor": cursor, "size": dingPageSize}, &l); err != nil {
				return nil, err
			}
			if err := l.check("user/list"); err != nil {
				return nil, err
			}
			for _, u := range l.Result.List {
				if u.UserID != "" && u.UnionID != "" && !seen[u.UserID] {
					seen[u.UserID] = true
					users = append(users, u)
				}
			}
			if !l.Result.HasMore || l.Result.NextCursor == cursor {
				break
			}
			cursor = l.Result.NextCursor
		}
	}
	return dingDirectory(depts, users), nil
}

func dingDirectory(depts []dingDept, users []dingUser) *platform.Directory {
	p := platform.SyncProviderDingTalk
	code := func(id int64) string { return DeptCode(p, strconv.FormatInt(id, 10)) }
	union := map[string]string{} // userid → unionid
	for _, u := range users {
		union[u.UserID] = u.UnionID
	}
	inScope := map[int64]bool{}
	for _, d := range depts {
		inScope[d.DeptID] = true
	}
	dir := &platform.Directory{Departments: []platform.DirectoryDepartment{}, Users: []platform.DirectoryUser{}}
	for _, d := range depts {
		dd := platform.DirectoryDepartment{Code: code(d.DeptID), Name: d.Name, Sort: int(d.Order)}
		if inScope[d.ParentID] && d.ParentID != d.DeptID {
			dd.ParentCode = code(d.ParentID)
		}
		if len(d.Managers) > 0 {
			dd.LeaderSub = union[d.Managers[0]]
		}
		dir.Departments = append(dir.Departments, dd)
	}
	for _, u := range users {
		email := u.Email
		if email == "" {
			email = u.OrgEmail
		}
		du := platform.DirectoryUser{Subject: u.UnionID, Username: strings.ToLower(u.UserID), IMUserID: u.UserID, DisplayName: u.Name, Email: email,
			Phone: u.Mobile, ManagerSub: union[u.Manager], Active: true}
		first := true
		for _, id := range u.DeptIDList {
			if !inScope[id] {
				continue
			}
			du.Departments = append(du.Departments, platform.DirectoryMembership{Code: code(id), Primary: first, Title: u.Title})
			first = false
		}
		dir.Users = append(dir.Users, du)
	}
	return dir
}
