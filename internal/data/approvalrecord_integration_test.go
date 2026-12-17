package data

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// memAuditor 记录读审计（测试用）。
type memAuditor struct {
	mu    sync.Mutex
	items []ReadAudit
}

func (m *memAuditor) Record(a ReadAudit) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items = append(m.items, a)
}

func (m *memAuditor) all() []ReadAudit {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]ReadAudit(nil), m.items...)
}

// 审批关联记录的摘要按可见范围裁剪（第 11.5.2 节第 10 条）。
func TestApprovalRecordViews(t *testing.T) {
	e := newTestEnv(t)
	aud := &memAuditor{}
	e.svc.d.ReadAudit = aud
	ctx := context.Background()
	opp := e.app.Object("opportunity")
	id := e.seed(t, "opportunity", salesA, rec{"name": "大单", "secret": "内部", "score": 7})

	// assignee：salesB 对该记录本无读权限，仍可看到除敏感字段外的全部字段。
	m, err := e.svc.ApprovalRecord(ctx, principal(salesB), e.key, opp.ID, id, RecordViewAssignee)
	if err != nil {
		t.Fatal(err)
	}
	if m["name"] != "大单" || m["id"] != id.String() {
		t.Fatalf("assignee 摘要 = %v", m)
	}
	if _, ok := m["secret"]; ok {
		t.Fatalf("assignee 不应看到敏感字段：%v", m)
	}
	if _, ok := m["score"]; !ok {
		t.Fatalf("assignee 应看到非敏感字段：%v", m)
	}

	// title：只有 id 与 titleField。
	m, err = e.svc.ApprovalRecord(ctx, principal(salesB), e.key, opp.ID, id, RecordViewTitle)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || m["name"] != "大单" || m["id"] != id.String() {
		t.Fatalf("title 摘要 = %v", m)
	}

	// self：按查看者自身读权限——salesB 不可读 → not_found；salesA（负责人）可读，读条目 deny secret。
	if _, err := e.svc.ApprovalRecord(ctx, principal(salesB), e.key, opp.ID, id, RecordViewSelf); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("self 不可读应 not_found：%v", err)
	}
	m, err = e.svc.ApprovalRecord(ctx, principal(salesA), e.key, opp.ID, id, RecordViewSelf)
	if err != nil {
		t.Fatal(err)
	}
	if m["name"] != "大单" {
		t.Fatalf("self 摘要 = %v", m)
	}
	if _, ok := m["secret"]; ok {
		t.Fatalf("self 应按字段读规则隐藏 secret：%v", m)
	}

	// admin：全部（含敏感字段）。
	m, err = e.svc.ApprovalRecord(ctx, principal(adminUser), e.key, opp.ID, id, RecordViewAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if m["secret"] != "内部" {
		t.Fatalf("admin 应看到全部字段：%v", m)
	}

	// 每次成功读取写一条审计（admin 读到的敏感字段记入 FieldReads）。
	got := aud.all()
	if len(got) != 4 {
		t.Fatalf("审计条数 = %d，期望 4", len(got))
	}
	for _, a := range got {
		if a.App != e.key || a.ObjectID != opp.ID || len(a.RecordIDs) != 1 || a.RecordIDs[0] != id || a.CapabilityID != e.key+".approval.get" {
			t.Fatalf("审计内容 = %+v", a)
		}
	}
	if last := got[3]; last.UserID != adminUser || len(last.FieldReads) != 1 || last.FieldReads[0] != "fld_01JF8Z6X3T8ZK4MNT9Q2W7E007" {
		t.Fatalf("admin 审计 = %+v", last)
	}
}

func TestApprovalRecordNotFound(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	opp := e.app.Object("opportunity")

	// 记录不存在。
	if _, err := e.svc.ApprovalRecord(ctx, principal(adminUser), e.key, opp.ID, uuid.Must(uuid.NewV7()), RecordViewAdmin); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("不存在的记录应 not_found：%v", err)
	}
	// 已删除。
	id := e.seed(t, "opportunity", salesA, rec{"name": "x"})
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE app_`+e.key+`.opportunity SET deleted_at = $2, deleted_by = $3 WHERE id = $1`, id, time.Now(), salesA)
		return err
	})
	if _, err := e.svc.ApprovalRecord(ctx, principal(salesB), e.key, opp.ID, id, RecordViewAssignee); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("已删除的记录应 not_found：%v", err)
	}
	// 对象不存在。
	if _, err := e.svc.ApprovalRecord(ctx, principal(adminUser), e.key, "obj_nope", id, RecordViewAdmin); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("不存在的对象应 not_found：%v", err)
	}
	// 未知视图。
	if _, err := e.svc.ApprovalRecord(ctx, principal(adminUser), e.key, opp.ID, id, RecordView("x")); err == nil {
		t.Fatal("未知视图应报错")
	}
}
