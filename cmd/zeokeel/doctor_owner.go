package main

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/store"
)

// appOwnerStats 是一个应用的负责人统计。
type appOwnerStats struct {
	App, Name string
	Stats     authz.OwnerStats
}

// manyOwnersThreshold：负责人超过该人数时提示改用开发者 / 业务管理员（第 15.2.1 节）。
const manyOwnersThreshold = 3

// appOwnerHygieneCheck：读取全部 active 应用的负责人统计（ADR-227）。
func appOwnerHygieneCheck(ctx context.Context, db store.Beginner) store.Check {
	var apps [][2]string
	err := readOnlyPlatform(ctx, db, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT key, name FROM platform.app WHERE status = 'active' ORDER BY key`)
		if err != nil {
			return err
		}
		var k, n string
		_, err = pgx.ForEachRow(rows, []any{&k, &n}, func() error {
			apps = append(apps, [2]string{k, n})
			return nil
		})
		return err
	})
	if err != nil {
		return store.Check{ID: "app_owner_hygiene", Name: "应用负责人卫生", Status: store.StatusWarning, Message: "读取应用列表失败：" + err.Error()}
	}
	roles := authz.NewRoles(authz.RolesOptions{DB: db})
	var stats []appOwnerStats
	var failed []string
	for _, a := range apps {
		st, err := roles.OwnerStats(ctx, a[0])
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s（%s）：读取负责人失败：%v", a[1], a[0], err))
			continue
		}
		stats = append(stats, appOwnerStats{App: a[0], Name: a[1], Stats: st})
	}
	return ownerHygieneCheck(stats, failed)
}

// ownerHygieneCheck 根据统计生成检查结果：负责人超过 3 人、经用户组或部门授予、没有负责人时警告（逐个应用列出原因）。
func ownerHygieneCheck(stats []appOwnerStats, failed []string) store.Check {
	c := store.Check{ID: "app_owner_hygiene", Name: "应用负责人卫生", Status: store.StatusOK}
	for _, s := range stats {
		label := s.Name
		if label == "" {
			label = s.App
		}
		label += "（" + s.App + "）"
		switch {
		case s.Stats.Count == 0:
			c.Details = append(c.Details, label+"：没有应用负责人，请由平台管理员 \"接管应用\" 指定负责人")
		case s.Stats.Indirect > 0:
			c.Details = append(c.Details, fmt.Sprintf("%s：经用户组或部门授予应用负责人（%d 条，当前 %d 人），将来加入的人也会自动成为负责人，建议改为直接授予个人，其余人改用应用开发者或业务管理员",
				label, s.Stats.Indirect, s.Stats.Count))
		case s.Stats.Count > manyOwnersThreshold:
			c.Details = append(c.Details, fmt.Sprintf("%s：负责人 %d 人，建议只保留少数负责人，其余改用应用开发者或业务管理员", label, s.Stats.Count))
		}
	}
	c.Details = append(c.Details, failed...)
	if len(c.Details) > 0 {
		c.Status, c.Message = store.StatusWarning, "以下应用的负责人设置需要关注"
	} else {
		c.Message = "全部应用的负责人设置正常"
	}
	return c
}
