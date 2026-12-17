package orgsync_test

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
)

// 飞书通讯录协议 fake（ADR-085），全部为测试假值。
func feishuServer(t *testing.T) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "tenant_access_token": "TENANT", "expire": 7200})
	})
	children := map[string][]map[string]any{
		"0":     {{"name": "研发部", "open_department_id": "od-rd", "parent_department_id": "0", "leader_user_id": "lead", "order": "10"}},
		"od-rd": {{"name": "测试组", "open_department_id": "od-qa", "parent_department_id": "od-rd", "order": "5"}},
	}
	mux.HandleFunc("GET /open-apis/contact/v3/departments/{id}/children", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer TENANT" {
			writeJSON(w, map[string]any{"code": 99991663, "msg": "invalid token"})
			return
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": children[r.PathValue("id")]}})
	})
	mux.HandleFunc("GET /open-apis/contact/v3/departments/{id}", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"department": map[string]any{"name": "研发部", "open_department_id": "od-rd",
			"parent_department_id": "0", "leader_user_id": "lead", "order": "10"}}})
	})
	users := map[string][]map[string]any{
		"0": {{"user_id": "boss", "union_id": "on_boss", "open_id": "ou_boss", "name": "老板", "department_ids": []string{"0"},
			"status": map[string]any{"is_resigned": false}}},
		"od-rd": {
			{"user_id": "lead", "union_id": "on_lead", "open_id": "ou_lead", "name": "组长", "enterprise_email": "lead@corp.example.com",
				"mobile": "+8613800000001", "department_ids": []string{"od-rd"}, "job_title": "经理", "leader_user_id": "boss",
				"status": map[string]any{"is_resigned": false, "is_frozen": false}},
			{"user_id": "Dev1", "union_id": "on_dev1", "open_id": "ou_dev1", "name": "开发一", "email": "dev1@example.com",
				"department_ids": []string{"od-qa", "od-rd"}, "job_title": "工程师", "leader_user_id": "lead", "status": map[string]any{}},
		},
		"od-qa": {
			{"user_id": "Dev1", "union_id": "on_dev1", "name": "开发一", "department_ids": []string{"od-qa", "od-rd"}, "status": map[string]any{}},
			{"user_id": "gone", "union_id": "on_gone", "name": "离职者", "department_ids": []string{"od-qa"}, "status": map[string]any{"is_resigned": true}},
			{"user_id": "frozen", "union_id": "on_frozen", "name": "冻结者", "department_ids": []string{"od-qa"}, "status": map[string]any{"is_frozen": true}},
		},
	}
	mux.HandleFunc("GET /open-apis/contact/v3/users/find_by_department", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "items": users[r.URL.Query().Get("department_id")]}})
	})
	return mux
}

func feishuCred() platform.IdPCredentials {
	return platform.IdPCredentials{IdPID: "idp-fs", Kind: platform.IdPKindFeishu, ClientID: "cli_fake", Secret: "fake-secret",
		Config: map[string]any{"clientId": "cli_fake", "domain": "feishu", "subjectField": "user_id"},
		Sync:   platform.OrgSyncConfig{Provider: platform.SyncProviderFeishu, Enabled: true}}
}

func newFeishuSource(t *testing.T) *orgsync.Feishu {
	srv, c := fakeAPI(t, feishuServer(t))
	cl := imapi.New(c)
	cl.SetBaseURLs(srv.URL)
	return &orgsync.Feishu{API: cl.Feishu}
}

func TestFeishuFetch(t *testing.T) {
	src := newFeishuSource(t)
	if src.Provider() != platform.SyncProviderFeishu {
		t.Fatal("Provider")
	}
	dir, err := src.Fetch(context.Background(), feishuCred())
	if err != nil {
		t.Fatal(err)
	}
	wantDepts := []platform.DirectoryDepartment{
		{Code: "feishu:od-rd", Name: "研发部", Sort: 10, LeaderSub: "lead"},
		{Code: "feishu:od-qa", ParentCode: "feishu:od-rd", Name: "测试组", Sort: 5},
	}
	if !reflect.DeepEqual(dir.Departments, wantDepts) {
		t.Errorf("部门 = %+v", dir.Departments)
	}
	wantUsers := []platform.DirectoryUser{
		{Subject: "boss", Username: "boss", DisplayName: "老板", Active: true, IMUserID: "boss"},
		{Subject: "lead", Username: "lead", DisplayName: "组长", Email: "lead@corp.example.com", Phone: "+8613800000001", ManagerSub: "boss",
			Active: true, IMUserID: "lead", Departments: []platform.DirectoryMembership{{Code: "feishu:od-rd", Primary: true, Title: "经理"}}},
		{Subject: "Dev1", Username: "dev1", DisplayName: "开发一", Email: "dev1@example.com", ManagerSub: "lead", Active: true, IMUserID: "Dev1",
			Departments: []platform.DirectoryMembership{{Code: "feishu:od-qa", Primary: true, Title: "工程师"}, {Code: "feishu:od-rd", Title: "工程师"}}},
		{Subject: "gone", Username: "gone", DisplayName: "离职者", Active: false, IMUserID: "gone",
			Departments: []platform.DirectoryMembership{{Code: "feishu:od-qa", Primary: true}}},
		{Subject: "frozen", Username: "frozen", DisplayName: "冻结者", Active: false, IMUserID: "frozen",
			Departments: []platform.DirectoryMembership{{Code: "feishu:od-qa", Primary: true}}},
	}
	if !reflect.DeepEqual(dir.Users, wantUsers) {
		t.Errorf("人员 =\n%+v\nwant\n%+v", dir.Users, wantUsers)
	}
}

// subjectField = union_id：subject、上级与负责人都按 union_id 对齐，im_user_id 仍为 user_id。
func TestFeishuFetchUnionSubject(t *testing.T) {
	src := newFeishuSource(t)
	cred := feishuCred()
	cred.Config["subjectField"] = "union_id"
	dir, err := src.Fetch(context.Background(), cred)
	if err != nil {
		t.Fatal(err)
	}
	if dir.Departments[0].LeaderSub != "on_lead" {
		t.Errorf("负责人应映射为 union_id: %+v", dir.Departments[0])
	}
	var lead platform.DirectoryUser
	for _, u := range dir.Users {
		if u.IMUserID == "lead" {
			lead = u
		}
	}
	if lead.Subject != "on_lead" || lead.ManagerSub != "on_boss" || lead.Username != "lead" {
		t.Errorf("人员: %+v", lead)
	}
}

func TestFeishuRootDepartment(t *testing.T) {
	src := newFeishuSource(t)
	cred := feishuCred()
	cred.Sync.RootDepartment = "od-rd"
	dir, err := src.Fetch(context.Background(), cred)
	if err != nil {
		t.Fatal(err)
	}
	if len(dir.Departments) != 2 || dir.Departments[0].Code != "feishu:od-rd" || dir.Departments[0].ParentCode != "" {
		t.Errorf("根部门作为顶级：%+v", dir.Departments)
	}
	for _, u := range dir.Users {
		if u.Subject == "boss" {
			t.Errorf("范围外的人员不应同步：%+v", u)
		}
	}
}

func TestFeishuErrors(t *testing.T) {
	bad := http.NewServeMux()
	bad.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 10014, "msg": "app secret invalid"})
	})
	srv, c := fakeAPI(t, bad)
	cl := imapi.New(c)
	cl.SetBaseURLs(srv.URL)
	if _, err := (&orgsync.Feishu{API: cl.Feishu}).Fetch(context.Background(), feishuCred()); err == nil {
		t.Fatal("错误码应返回错误")
	}
	cred := feishuCred()
	cred.Secret = ""
	if _, err := newFeishuSource(t).Fetch(context.Background(), cred); err == nil {
		t.Fatal("缺少密钥应报错")
	}
}
