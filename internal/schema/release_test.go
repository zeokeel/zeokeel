package schema_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
)

// 回滚到历史版本（第 6.21 节、ADR-097）：历史原文存为草稿并给出计划；之后新增的字段在计划中进入回收站；发布后字段可从回收站恢复。
func TestRollbackToVersion(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	v2 := a.publish(v1Src, schema.PublishOptions{}) // 新增 phone
	cur, err := a.svc.GetDSL(ctx, a.key, 0)
	if err != nil || cur.VersionNo == nil {
		t.Fatal(err)
	}
	first := *cur.VersionNo - 1
	_ = v2

	if _, err := a.svc.Rollback(ctx, a.key, 999, a.actor, false); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("不存在的版本应返回 not_found: %v", err)
	}
	if _, err := a.svc.Rollback(ctx, a.key, *cur.VersionNo, a.actor, false); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("回滚到当前版本应返回 invalid_input: %v", err)
	}

	out, err := a.svc.Rollback(ctx, a.key, first, a.actor, false)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Draft.Valid || out.Plan == nil || out.Plan.Risk != "high" || !strings.Contains(out.Plan.Text, "进入回收站") || out.TrashDays != 30 {
		t.Fatalf("回滚结果 = %+v plan = %+v", out.Draft, out.Plan)
	}
	if out.Plan.ContentHash != out.Draft.ContentHash {
		t.Fatalf("计划与草稿的 contentHash 不一致: %s / %s", out.Plan.ContentHash, out.Draft.ContentHash)
	}

	// 已有内容不同的草稿：不覆盖（conflict），replaceDraft 时覆盖。
	if _, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, v1Src+"\n"))); err != nil {
		t.Fatal(err)
	}
	other := st.Join(st.Application, st.Customer+"      email: {type: string, title: 邮箱}\n")
	if _, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, other))); err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.Rollback(ctx, a.key, first, a.actor, false); !isCode(err, contract.CodeConflict) {
		t.Fatalf("已有草稿时应返回 conflict: %v", err)
	}
	out, err = a.svc.Rollback(ctx, a.key, first, a.actor, true)
	if err != nil || !out.Draft.Valid {
		t.Fatalf("replaceDraft: %v %+v", err, out)
	}
	// 与回滚结果相同的草稿不算冲突（重复请求）。
	if _, err := a.svc.Rollback(ctx, a.key, first, a.actor, false); err != nil {
		t.Fatalf("重复回滚: %v", err)
	}

	pub, err := a.svc.Publish(ctx, a.key, a.actor, out.Draft.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.RunMigration(ctx, a.key, pub.MigrationID); err != nil {
		t.Fatal(err)
	}
	items, err := a.svc.ListTrash(ctx, a.key, "trashed")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range items {
		found = found || (it.Kind == "column" && it.OriginalName == "phone")
	}
	if !found {
		t.Fatalf("回滚后 phone 应进入回收站: %+v", items)
	}
}

// 升级导入（第 6.19 节、ADR-097）：导出包的 DSL 存为目标应用的草稿并给出计划；Application 稳定 ID 不同的包被拒绝。
func TestImportDraft(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})

	src := appSource(t, a.svc, a.key, v1Src)
	out, err := a.svc.ImportDraft(ctx, a.key, []byte(src), a.actor, false)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Draft.Valid || out.Plan == nil || len(out.Plan.Changes) != 1 || out.Plan.Changes[0].Change != "modified" {
		t.Fatalf("升级导入 = %+v plan = %+v", out.Draft, out.Plan)
	}
	// 重复导入同一份内容不算冲突
	if _, err := a.svc.ImportDraft(ctx, a.key, []byte(src), a.actor, false); err != nil {
		t.Fatalf("重复导入: %v", err)
	}
	other := appSource(t, a.svc, a.key, st.Join(st.Application, st.Customer+"      email: {type: string, title: 邮箱}\n"))
	if _, err := a.svc.ImportDraft(ctx, a.key, []byte(other), a.actor, false); !isCode(err, contract.CodeConflict) {
		t.Fatalf("已有不同草稿时应返回 conflict: %v", err)
	}
	if out, err = a.svc.ImportDraft(ctx, a.key, []byte(other), a.actor, true); err != nil || !out.Draft.Valid {
		t.Fatalf("replaceDraft: %v", err)
	}

	foreign := st.ForKey(v1Src, a.key) // 夹具的 Application ID，不是本应用的
	_, err = a.svc.ImportDraft(ctx, a.key, []byte(foreign), a.actor, true)
	if !isCode(err, contract.CodeValidationFailed) || !strings.Contains(err.Error(), "导出包不是该应用的版本") {
		t.Fatalf("来源不同的导出包应被拒绝: %v", err)
	}
}

// 回滚预览（ADR-104）：只读给出与 Rollback 相同的计划，不写草稿；已有内容不同的草稿时标记 replacesDraft（不报冲突）。
func TestRollbackPreview(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	a.publish(v1Src, schema.PublishOptions{}) // 新增 phone
	cur, err := a.svc.GetDSL(ctx, a.key, 0)
	if err != nil || cur.VersionNo == nil {
		t.Fatal(err)
	}
	first := *cur.VersionNo - 1

	if _, err := a.svc.RollbackPreview(ctx, a.key, *cur.VersionNo); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("预览当前版本应返回 invalid_input: %v", err)
	}
	out, err := a.svc.RollbackPreview(ctx, a.key, first)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Draft.Valid || out.Plan == nil || out.Plan.Risk != "high" || !strings.Contains(out.Plan.Text, "进入回收站") || out.ReplacesDraft {
		t.Fatalf("预览 = %+v plan = %+v", out.Draft, out.Plan)
	}
	if _, err := a.svc.GetDraft(ctx, a.key); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("预览不应写草稿: %v", err)
	}

	other := st.Join(st.Application, st.Customer+"      email: {type: string, title: 邮箱}\n")
	saved, err := a.svc.SaveDraft(ctx, a.key, a.actor, []byte(appSource(t, a.svc, a.key, other)))
	if err != nil {
		t.Fatal(err)
	}
	out, err = a.svc.RollbackPreview(ctx, a.key, first)
	if err != nil || !out.ReplacesDraft {
		t.Fatalf("已有草稿时预览应标记 replacesDraft: %v %+v", err, out)
	}
	if d, err := a.svc.GetDraft(ctx, a.key); err != nil || d.ContentHash != saved.ContentHash {
		t.Fatalf("预览不应改动已有草稿: %v", err)
	}
}

// dsl.rollback 的 dryRun（ADR-104）：只返回预览，不写草稿；replaceDraft 被忽略。
func TestRollbackDryRunCapability(t *testing.T) {
	a := newSvcApp(t)
	ctx := context.Background()
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	a.publish(v1Src, schema.PublishOptions{})
	cur, err := a.svc.GetDSL(ctx, a.key, 0)
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.invoke("dsl.rollback", fmt.Sprintf(`{"toVersion":%d,"dryRun":true}`, *cur.VersionNo-1))
	if err != nil {
		t.Fatal(err)
	}
	if m["plan"] == nil {
		t.Fatalf("dryRun 应返回计划: %v", m)
	}
	if _, err := a.svc.GetDraft(ctx, a.key); !isCode(err, contract.CodeNotFound) {
		t.Fatalf("dryRun 不应写草稿: %v", err)
	}
}
