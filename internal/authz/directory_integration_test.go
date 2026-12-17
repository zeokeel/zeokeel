package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// 组织目录（第 7.12.1、7.12.2 节，ADR-053）：导入时按用户名 / 邮箱 / 姓名 / 部门名称与路径解析，导出时给出可读名称。
func TestIntegrationDirectory(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	ctx := context.Background()
	r := uuid.NewString()[:8] // 共享数据库中可重复运行：名称带随机后缀
	id := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	zs1, zs2, ls1, ls2, ww, svc := id(), id(), id(), id(), id(), id()
	root, sales, mkt, eastS, eastM := id(), id(), id(), id(), id()
	conn, err := pgx.Connect(ctx, env.SuperuserDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		for _, u := range []struct {
			id                     uuid.UUID
			user, name, email, sts string
			service                bool
		}{
			{zs1, "zs1" + r, "张三" + r, "ZS1" + r + "@Example.com", "active", false},
			{zs2, "zs2" + r, "张三" + r, "", "active", false},
			{ls1, "ls1" + r, "李四" + r, "", "disabled", false},
			{ls2, "ls2" + r, "李四" + r, "", "active", false},
			{ww, "ww" + r, "王五" + r, "", "disabled", false},
			{svc, "svc" + r, "机器人" + r, "", "active", true},
		} {
			var email any
			if u.email != "" {
				email = u.email
			}
			if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, email, status, is_service, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, now(), now())`, u.id, u.user, u.name, email, u.sts, u.service); err != nil {
				return err
			}
		}
		for _, d := range []struct {
			id     uuid.UUID
			parent any
			name   string
			code   any
		}{
			{root, nil, "总部" + r, nil},
			{sales, root, "销售部" + r, "S" + r},
			{mkt, root, "市场部" + r, nil},
			{eastS, sales, "华东" + r, nil},
			{eastM, mkt, "华东" + r, "EM" + r},
		} {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.department (id, parent_id, name, code, status) VALUES ($1, $2, $3, $4, 'active')`,
				d.id, d.parent, d.name, d.code); err != nil {
				return errors.Join(err, errors.New(d.name))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := NewDirectory(env.Runtime)

	users, err := dir.MatchUsers(ctx, []string{
		"zs1" + r, "zs1" + r + "@example.com", "张三" + r, "张三" + r + "（zs2" + r + "）", "张三" + r + "(zs1" + r + ")",
		"李四" + r, "王五" + r, "机器人" + r, "svc" + r, "没有" + r, zs2.String(), "张三" + r + "（ls1" + r + "）",
	})
	if err != nil {
		t.Fatal(err)
	}
	wantU := map[string][]uuid.UUID{
		"zs1" + r:                   {zs1},
		"zs1" + r + "@example.com":  {zs1}, // 邮箱不区分大小写
		"张三" + r + "（zs2" + r + "）": {zs2},
		"张三" + r + "(zs1" + r + ")": {zs1},
		"李四" + r:                    {ls2}, // 重名时只有一位在职 → 取在职者
		"王五" + r:                    {ww},  // 已停用也能匹配（迁移历史数据）
		zs2.String():                {zs2},
	}
	for k, want := range wantU {
		if got := users[k]; len(got) != 1 || got[0] != want[0] {
			t.Errorf("MatchUsers[%s] = %v，期望 %v", k, got, want)
		}
	}
	if got := users["张三"+r]; len(got) != 2 {
		t.Errorf("重名应返回两位：%v", got)
	}
	for _, k := range []string{"机器人" + r, "svc" + r, "没有" + r, "张三" + r + "（ls1" + r + "）"} {
		if got := users[k]; len(got) != 0 {
			t.Errorf("MatchUsers[%s] 应为空（服务账号、不存在、姓名与用户名不符）：%v", k, got)
		}
	}

	depts, err := dir.MatchDepartments(ctx, []string{
		"销售部" + r, "华东" + r, "销售部" + r + "/华东" + r, "总部" + r + "／市场部" + r + "／华东" + r, "S" + r, "EM" + r,
		eastS.String(), "财务部" + r, "市场部" + r + "/销售部" + r,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantD := map[string]uuid.UUID{
		"销售部" + r: sales, "销售部" + r + "/华东" + r: eastS, "总部" + r + "／市场部" + r + "／华东" + r: eastM,
		"S" + r: sales, "EM" + r: eastM, eastS.String(): eastS,
	}
	for k, want := range wantD {
		if got := depts[k]; len(got) != 1 || got[0] != want {
			t.Errorf("MatchDepartments[%s] = %v，期望 %v", k, got, want)
		}
	}
	if got := depts["华东"+r]; len(got) != 2 {
		t.Errorf("重名部门应返回两个：%v", got)
	}
	for _, k := range []string{"财务部" + r, "市场部" + r + "/销售部" + r} {
		if got := depts[k]; len(got) != 0 {
			t.Errorf("MatchDepartments[%s] 应为空：%v", k, got)
		}
	}

	ul, err := dir.UserLabels(ctx, []uuid.UUID{zs1, ls2, ww, id()})
	if err != nil {
		t.Fatal(err)
	}
	if ul[zs1] != "张三"+r+"（zs1"+r+"）" || ul[ls2] != "李四"+r+"（ls2"+r+"）" || ul[ww] != "王五"+r || len(ul) != 3 {
		t.Fatalf("UserLabels = %v", ul)
	}
	dl, err := dir.DepartmentLabels(ctx, []uuid.UUID{sales, eastS, eastM, id()})
	if err != nil {
		t.Fatal(err)
	}
	if dl[sales] != "销售部"+r || dl[eastS] != "销售部"+r+"/华东"+r || dl[eastM] != "市场部"+r+"/华东"+r || len(dl) != 3 {
		t.Fatalf("DepartmentLabels = %v", dl)
	}
	// 导出的名称可原样导入（往返）
	back, err := dir.MatchUsers(ctx, []string{ul[zs1], ul[ls2], ul[ww]})
	if err != nil || len(back[ul[zs1]]) != 1 || back[ul[zs1]][0] != zs1 || back[ul[ls2]][0] != ls2 || back[ul[ww]][0] != ww {
		t.Fatalf("用户往返：%v %v", back, err)
	}
	dback, err := dir.MatchDepartments(ctx, []string{dl[eastS], dl[eastM]})
	if err != nil || dback[dl[eastS]][0] != eastS || dback[dl[eastM]][0] != eastM {
		t.Fatalf("部门往返：%v %v", dback, err)
	}
}
