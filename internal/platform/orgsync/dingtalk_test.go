package orgsync_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
)

func dingCred() platform.IdPCredentials {
	return platform.IdPCredentials{IdPID: "idp2", Kind: platform.IdPKindOIDC, ClientID: "appkey", Secret: "appsecret",
		Sync: platform.OrgSyncConfig{Provider: platform.SyncProviderDingTalk, Enabled: true}}
}

type dingReq struct {
	DeptID int64 `json:"dept_id"`
	Cursor int64 `json:"cursor"`
	Size   int64 `json:"size"`
}

// dingServer 伪造钉钉 API：部门 1 → 2 → 3；部门 3 的人员分两页。
func dingServer(t *testing.T) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1.0/oauth2/accessToken", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ AppKey, AppSecret string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.AppKey != "appkey" || in.AppSecret != "appsecret" {
			w.WriteHeader(400)
			writeJSON(w, map[string]any{"code": "invalidClientIdOrSecret", "message": "无效的 appKey"})
			return
		}
		writeJSON(w, map[string]any{"accessToken": "DTOKEN", "expireIn": 7200})
	})
	depts := map[int64]map[string]any{
		1: {"dept_id": 1, "name": "公司", "parent_id": 0, "order": 0},
		2: {"dept_id": 2, "name": "销售部", "parent_id": 1, "order": 5, "dept_manager_userid_list": []string{"u1"}},
		3: {"dept_id": 3, "name": "华东", "parent_id": 2, "order": 6},
	}
	children := map[int64][]int64{1: {2}, 2: {3}}
	check := func(w http.ResponseWriter, r *http.Request) (dingReq, bool) {
		var in dingReq
		_ = json.NewDecoder(r.Body).Decode(&in)
		if r.URL.Query().Get("access_token") != "DTOKEN" {
			writeJSON(w, map[string]any{"errcode": 88, "errmsg": "invalid token"})
			return in, false
		}
		return in, true
	}
	mux.HandleFunc("POST /topapi/v2/department/get", func(w http.ResponseWriter, r *http.Request) {
		if in, ok := check(w, r); ok {
			if d := depts[in.DeptID]; d != nil {
				writeJSON(w, map[string]any{"errcode": 0, "result": d})
			} else {
				writeJSON(w, map[string]any{"errcode": 60003, "errmsg": "部门不存在"})
			}
		}
	})
	mux.HandleFunc("POST /topapi/v2/department/listsubid", func(w http.ResponseWriter, r *http.Request) {
		if in, ok := check(w, r); ok {
			writeJSON(w, map[string]any{"errcode": 0, "result": map[string]any{"dept_id_list": children[in.DeptID]}})
		}
	})
	u1 := map[string]any{"userid": "u1", "unionid": "UN1", "name": "赵一", "mobile": "139", "email": "", "org_email": "z1@corp.com", "title": "总监", "dept_id_list": []int{2}}
	u2 := map[string]any{"userid": "U2", "unionid": "UN2", "name": "钱二", "title": "销售", "dept_id_list": []int{3, 2}, "manager_userid": "u1"}
	u3 := map[string]any{"userid": "u3", "unionid": "UN3", "name": "孙三", "dept_id_list": []int{3}}
	mux.HandleFunc("POST /topapi/v2/user/list", func(w http.ResponseWriter, r *http.Request) {
		in, ok := check(w, r)
		if !ok {
			return
		}
		if in.Size != 100 {
			t.Errorf("size = %d", in.Size)
		}
		res := map[string]any{"has_more": false, "list": []any{}}
		switch {
		case in.DeptID == 2:
			res["list"] = []any{u1, u2}
		case in.DeptID == 3 && in.Cursor == 0:
			res = map[string]any{"has_more": true, "next_cursor": 1, "list": []any{u2}}
		case in.DeptID == 3 && in.Cursor == 1:
			res["list"] = []any{u3}
		}
		writeJSON(w, map[string]any{"errcode": 0, "result": res})
	})
	return mux
}

func TestDingTalkFetch(t *testing.T) {
	srv, c := fakeAPI(t, dingServer(t))
	src := &orgsync.DingTalk{Client: c, APIBaseURL: srv.URL, OAPIBaseURL: srv.URL}
	if src.Provider() != platform.SyncProviderDingTalk {
		t.Fatal("Provider")
	}
	dir, err := src.Fetch(context.Background(), dingCred())
	if err != nil {
		t.Fatal(err)
	}
	wantDepts := []platform.DirectoryDepartment{
		{Code: "dingtalk:1", Name: "公司"},
		{Code: "dingtalk:2", ParentCode: "dingtalk:1", Name: "销售部", Sort: 5, LeaderSub: "UN1"},
		{Code: "dingtalk:3", ParentCode: "dingtalk:2", Name: "华东", Sort: 6},
	}
	if !reflect.DeepEqual(dir.Departments, wantDepts) {
		t.Errorf("部门 = %+v", dir.Departments)
	}
	wantUsers := []platform.DirectoryUser{
		{Subject: "UN1", Username: "u1", IMUserID: "u1", DisplayName: "赵一", Email: "z1@corp.com", Phone: "139", Active: true,
			Departments: []platform.DirectoryMembership{{Code: "dingtalk:2", Primary: true, Title: "总监"}}},
		{Subject: "UN2", Username: "u2", IMUserID: "U2", DisplayName: "钱二", ManagerSub: "UN1", Active: true,
			Departments: []platform.DirectoryMembership{{Code: "dingtalk:3", Primary: true, Title: "销售"}, {Code: "dingtalk:2", Title: "销售"}}},
		{Subject: "UN3", Username: "u3", IMUserID: "u3", DisplayName: "孙三", Active: true,
			Departments: []platform.DirectoryMembership{{Code: "dingtalk:3", Primary: true}}},
	}
	if !reflect.DeepEqual(dir.Users, wantUsers) {
		t.Errorf("人员 =\n%+v\nwant\n%+v", dir.Users, wantUsers)
	}
}

func TestDingTalkRootDepartment(t *testing.T) {
	srv, c := fakeAPI(t, dingServer(t))
	cred := dingCred()
	cred.Sync.RootDepartment = "2"
	dir, err := (&orgsync.DingTalk{Client: c, APIBaseURL: srv.URL, OAPIBaseURL: srv.URL}).Fetch(context.Background(), cred)
	if err != nil {
		t.Fatal(err)
	}
	if len(dir.Departments) != 2 || dir.Departments[0].ParentCode != "" {
		t.Errorf("部门 = %+v", dir.Departments)
	}
}

func TestDingTalkErrors(t *testing.T) {
	srv, c := fakeAPI(t, dingServer(t))
	cred := dingCred()
	cred.Secret = "bad"
	if _, err := (&orgsync.DingTalk{Client: c, APIBaseURL: srv.URL, OAPIBaseURL: srv.URL}).Fetch(context.Background(), cred); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("令牌错误：%v", err)
	}
	cred = dingCred()
	cred.Sync.RootDepartment = "99"
	if _, err := (&orgsync.DingTalk{Client: c, APIBaseURL: srv.URL, OAPIBaseURL: srv.URL}).Fetch(context.Background(), cred); err == nil || !strings.Contains(err.Error(), "60003") {
		t.Fatalf("errcode 应报错：%v", err)
	}
	cred.Sync.RootDepartment = "x"
	if _, err := (&orgsync.DingTalk{Client: c, APIBaseURL: srv.URL, OAPIBaseURL: srv.URL}).Fetch(context.Background(), cred); err == nil {
		t.Fatal("非数字的 rootDepartment 应报错")
	}
	if orgsync.DingTalkAPIBaseURL != "https://api.dingtalk.com" || orgsync.DingTalkOAPIBaseURL != "https://oapi.dingtalk.com" {
		t.Fatal("默认地址")
	}
}
