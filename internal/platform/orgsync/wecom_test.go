package orgsync_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
)

func wecomCred() platform.IdPCredentials {
	return platform.IdPCredentials{IdPID: "idp1", Kind: platform.IdPKindOIDC, ClientID: "agent", Secret: "s3cret",
		Sync: platform.OrgSyncConfig{Provider: platform.SyncProviderWeCom, Enabled: true, CorpID: "ww123"}}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// wecomServer 伪造企业微信通讯录 API。
func wecomServer(t *testing.T, users map[string][]map[string]any) (*http.ServeMux, *atomic.Int32) {
	mux := http.NewServeMux()
	var calls atomic.Int32
	mux.HandleFunc("GET /cgi-bin/gettoken", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("corpid") != "ww123" || r.URL.Query().Get("corpsecret") != "s3cret" {
			writeJSON(w, map[string]any{"errcode": 40001, "errmsg": "invalid credential"})
			return
		}
		writeJSON(w, map[string]any{"errcode": 0, "access_token": "TOKEN", "expires_in": 7200})
	})
	mux.HandleFunc("GET /cgi-bin/department/list", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("access_token") != "TOKEN" {
			writeJSON(w, map[string]any{"errcode": 40014, "errmsg": "invalid access_token"})
			return
		}
		all := []map[string]any{
			{"id": 1, "name": "总部", "parentid": 0, "order": 100},
			{"id": 2, "name": "研发部", "parentid": 1, "order": 90, "department_leader": []string{"ZhangSan"}},
			{"id": 3, "name": "测试组", "parentid": 2, "order": 80},
		}
		if r.URL.Query().Get("id") == "2" {
			all = all[1:]
		}
		writeJSON(w, map[string]any{"errcode": 0, "department": all})
	})
	mux.HandleFunc("GET /cgi-bin/user/list", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"errcode": 0, "userlist": users[r.URL.Query().Get("department_id")]})
	})
	return mux, &calls
}

func defaultWeComUsers() map[string][]map[string]any {
	zhang := map[string]any{"userid": "ZhangSan", "name": "张三", "department": []int{2, 1}, "main_department": 2, "position": "经理",
		"mobile": "13800000001", "email": "zs@example.com", "status": 1}
	li := map[string]any{"userid": "lisi", "name": "李四", "department": []int{3}, "position": "工程师", "status": 4, "direct_leader": []string{"ZhangSan"}}
	wang := map[string]any{"userid": "wangwu", "name": "王五", "department": []int{3}, "status": 5}
	return map[string][]map[string]any{"1": {zhang}, "2": {zhang}, "3": {li, wang}}
}

func TestWeComFetch(t *testing.T) {
	mux, _ := wecomServer(t, defaultWeComUsers())
	srv, c := fakeAPI(t, mux)
	src := &orgsync.WeCom{Client: c, BaseURL: srv.URL}
	if src.Provider() != platform.SyncProviderWeCom {
		t.Fatal("Provider")
	}
	dir, err := src.Fetch(context.Background(), wecomCred())
	if err != nil {
		t.Fatal(err)
	}
	wantDepts := []platform.DirectoryDepartment{
		{Code: "wecom:1", Name: "总部", Sort: 100},
		{Code: "wecom:2", ParentCode: "wecom:1", Name: "研发部", Sort: 90, LeaderSub: "ZhangSan"},
		{Code: "wecom:3", ParentCode: "wecom:2", Name: "测试组", Sort: 80},
	}
	if !reflect.DeepEqual(dir.Departments, wantDepts) {
		t.Errorf("部门 = %+v", dir.Departments)
	}
	wantUsers := []platform.DirectoryUser{
		{Subject: "ZhangSan", Username: "zhangsan", IMUserID: "ZhangSan", DisplayName: "张三", Email: "zs@example.com", Phone: "13800000001", Active: true,
			Departments: []platform.DirectoryMembership{{Code: "wecom:2", Primary: true, Title: "经理"}, {Code: "wecom:1", Title: "经理"}}},
		{Subject: "lisi", Username: "lisi", IMUserID: "lisi", DisplayName: "李四", ManagerSub: "ZhangSan", Active: true,
			Departments: []platform.DirectoryMembership{{Code: "wecom:3", Primary: true, Title: "工程师"}}},
		{Subject: "wangwu", Username: "wangwu", IMUserID: "wangwu", DisplayName: "王五", Active: false,
			Departments: []platform.DirectoryMembership{{Code: "wecom:3", Primary: true}}},
	}
	if !reflect.DeepEqual(dir.Users, wantUsers) {
		t.Errorf("人员 =\n%+v\nwant\n%+v", dir.Users, wantUsers)
	}
}

func TestWeComRootDepartment(t *testing.T) {
	mux, _ := wecomServer(t, defaultWeComUsers())
	srv, c := fakeAPI(t, mux)
	cred := wecomCred()
	cred.Sync.RootDepartment = "2"
	dir, err := (&orgsync.WeCom{Client: c, BaseURL: srv.URL}).Fetch(context.Background(), cred)
	if err != nil {
		t.Fatal(err)
	}
	if len(dir.Departments) != 2 || dir.Departments[0].Code != "wecom:2" || dir.Departments[0].ParentCode != "" {
		t.Errorf("根部门作为顶级：%+v", dir.Departments)
	}
	for _, u := range dir.Users {
		for _, m := range u.Departments {
			if m.Code == "wecom:1" {
				t.Errorf("范围外的成员关系应去掉：%+v", u)
			}
		}
	}
}

func TestWeComErrors(t *testing.T) {
	mux, _ := wecomServer(t, defaultWeComUsers())
	srv, c := fakeAPI(t, mux)
	cred := wecomCred()
	cred.Secret = "wrong"
	if _, err := (&orgsync.WeCom{Client: c, BaseURL: srv.URL}).Fetch(context.Background(), cred); err == nil || !strings.Contains(err.Error(), "40001") {
		t.Fatalf("错误码应返回错误：%v", err)
	}
	cred = wecomCred()
	cred.Sync.CorpID = ""
	if _, err := (&orgsync.WeCom{Client: c, BaseURL: srv.URL}).Fetch(context.Background(), cred); err == nil {
		t.Fatal("缺少 corpId 应报错")
	}
	bad := http.NewServeMux()
	bad.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 500) })
	srv2, c2 := fakeAPI(t, bad)
	if _, err := (&orgsync.WeCom{Client: c2, BaseURL: srv2.URL}).Fetch(context.Background(), wecomCred()); err == nil {
		t.Fatal("HTTP 500 应报错")
	}
}

// 内网部署的企业微信代理等 http 地址不需要出站白名单（第 16.6 节、ADR-027）。
func TestWeComInternalHTTPAllowed(t *testing.T) {
	mux, _ := wecomServer(t, defaultWeComUsers())
	srv, _ := fakeAPI(t, mux)
	plain, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&orgsync.WeCom{Client: plain, BaseURL: srv.URL}).Fetch(context.Background(), wecomCred()); err != nil {
		t.Fatalf("内网 http 地址应可访问：%v", err)
	}
}

func TestWeComDefaultBaseURL(t *testing.T) {
	if orgsync.WeComBaseURL != "https://qyapi.weixin.qq.com" {
		t.Fatal(orgsync.WeComBaseURL)
	}
}
