package orgsync_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
)

// ADR-085：飞书通讯录 fake + Syncer 全流程（新建、离职停用、im_user_id）。
func TestFeishuSyncEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	p := newPG(t)
	ctx := context.Background()
	sfx := fmt.Sprintf("fs%d", pseq.Add(1))
	lead, dev := "Lead"+sfx, "Dev"+sfx
	resigned := false
	mux := http.NewServeMux()
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "tenant_access_token": "TENANT", "expire": 7200})
	})
	mux.HandleFunc("GET /open-apis/contact/v3/departments/{id}/children", func(w http.ResponseWriter, r *http.Request) {
		items := []any{}
		if r.PathValue("id") == "0" {
			items = append(items, map[string]any{"name": "研发部", "open_department_id": "od-" + sfx, "parent_department_id": "0", "leader_user_id": lead})
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"items": items}})
	})
	mux.HandleFunc("GET /open-apis/contact/v3/users/find_by_department", func(w http.ResponseWriter, r *http.Request) {
		items := []any{}
		if r.URL.Query().Get("department_id") == "od-"+sfx {
			items = append(items,
				map[string]any{"user_id": lead, "name": "组长", "department_ids": []string{"od-" + sfx}, "status": map[string]any{}},
				map[string]any{"user_id": dev, "name": "开发", "department_ids": []string{"od-" + sfx}, "leader_user_id": lead,
					"status": map[string]any{"is_resigned": resigned}})
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"items": items}})
	})
	srv, c := fakeAPI(t, mux)
	cl := imapi.New(c)
	cl.SetBaseURLs(srv.URL)

	idp := uuid.Must(uuid.NewV7())
	p.query(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.idp SET sync = NULL WHERE sync->>'provider' = 'feishu'`)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO platform.idp (id, kind, name, config, secret, enabled, sync)
VALUES ($1, 'feishu', $2, '{"clientId":"cli_fake","domain":"feishu","subjectField":"user_id"}', 'enc', true, '{"provider":"feishu","enabled":true}')`,
			idp, "飞书-"+sfx)
		return err
	})
	ps := &orgsync.PlatformStore{P: p.svc}
	s := &orgsync.Syncer{Sources: []platform.DirectorySource{&orgsync.Feishu{API: cl.Feishu}}, Creds: ps, Writer: ps}
	r, err := s.Sync(ctx, idp)
	if err != nil {
		t.Fatal(err)
	}
	if r.UsersCreated != 2 || r.DepartmentsCreated != 1 || len(r.Errors) != 0 {
		t.Fatalf("报告: %+v", r)
	}
	if n := p.count(t, `SELECT count(*) FROM platform.user_identity i JOIN platform.users u ON u.id = i.user_id
 WHERE i.idp_id = $1 AND i.subject = $2 AND i.im_user_id = $2 AND u.username = lower($2)`, idp, dev); n != 1 {
		t.Fatal("应以 user_id 为 subject 建立身份并写入 im_user_id")
	}
	if n := p.count(t, `SELECT count(*) FROM platform.users u JOIN platform.users m ON m.id = u.manager_id WHERE u.username = lower($1) AND m.username = lower($2)`, dev, lead); n != 1 {
		t.Fatal("直属上级")
	}
	if n := p.count(t, `SELECT count(*) FROM platform.department d JOIN platform.users l ON l.id = d.leader_id WHERE d.code = $1 AND l.username = lower($2)`,
		"feishu:od-"+sfx, lead); n != 1 {
		t.Fatal("部门负责人")
	}
	resigned = true
	r, err = s.Sync(ctx, idp)
	if err != nil {
		t.Fatal(err)
	}
	if r.UsersDisabled != 1 || len(r.Departed) != 1 {
		t.Fatalf("离职应停用: %+v", r)
	}
	if n := p.count(t, `SELECT count(*) FROM platform.users WHERE username = lower($1) AND status = 'disabled' AND left_at IS NOT NULL`, dev); n != 1 {
		t.Fatal("离职人员应停用并记录离职时间")
	}
}
