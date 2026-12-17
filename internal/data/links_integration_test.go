package data

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeLinker 记录调用；fail 中的文件校验失败。
type fakeLinker struct {
	mu       sync.Mutex
	checks   []string
	released []uuid.UUID
	fail     map[uuid.UUID]bool
}

func (l *fakeLinker) CheckFiles(_ context.Context, _ pgx.Tx, app, objectID, fieldID string, userID uuid.UUID, ids []uuid.UUID) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range ids {
		if l.fail[id] {
			return contract.Errorf(contract.CodeValidationFailed, "文件 %s 不可关联", id)
		}
	}
	l.checks = append(l.checks, fmt.Sprintf("%s/%s/%d", objectID, fieldID, len(ids)))
	return nil
}

func (l *fakeLinker) ReleaseUnlinked(_ context.Context, _ pgx.Tx, _ string, ids []uuid.UUID) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.released = append(l.released, ids...)
	return nil
}

func (e *testEnv) seedFile(t *testing.T, owner uuid.UUID, fieldID string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO app_`+e.key+`_sys.files (id, sha256, size, mime, name, object_id, field_id, backend, status, uploaded_by, created_at)
VALUES ($1, 'x', 1, 'application/pdf', 'a.pdf', $2, $3, 'local', 'ready', $4, now())`, id, e.app.Object("deal").ID, fieldID, owner)
		return err
	})
	return id
}

func sortedIDs(ids ...uuid.UUID) []any {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = id.String()
	}
	sort.Strings(s)
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func TestMultirefAndFileLinks(t *testing.T) {
	e := newTestEnv(t)
	lk := &fakeLinker{fail: map[uuid.UUID]bool{}}
	e.svc.d.Linker = lk
	deal := e.app.Object("deal")
	fFile, fMulti := deal.Field("contract_file").ID, deal.Field("attachments").ID
	c1 := e.seed(t, "customer", salesA, rec{"name": "c1"})
	c2 := e.seed(t, "customer", salesA, rec{"name": "c2"})
	f1, f2, f3 := e.seedFile(t, salesA, fFile), e.seedFile(t, salesA, fMulti), e.seedFile(t, salesA, fMulti)

	res := e.mustInvoke(t, salesA, "deal", "create", fmt.Sprintf(`{"name":"d","contacts":["%s","%s","%s"],"contract_file":"%s","attachments":["%s","%s"]}`, c2, c1, c2, f1, f2, f3))
	id := res["id"].(string)
	links := e.sysRows(t, `SELECT to_jsonb(l) FROM SYS.file_link l WHERE record_id = $1`, id)
	if len(links) != 3 {
		t.Fatalf("file_link: %v", links)
	}
	m2m := e.sysRows(t, `SELECT to_jsonb(m) FROM app_`+e.key+`.m2m_deal_contacts m WHERE source_id = $1`, id)
	if len(m2m) != 2 {
		t.Fatalf("m2m: %v", m2m)
	}
	if !slices.Contains(lk.checks, deal.ID+"/"+fFile+"/1") || !slices.Contains(lk.checks, deal.ID+"/"+fMulti+"/2") {
		t.Fatalf("CheckFiles: %v", lk.checks)
	}
	got := e.mustInvoke(t, salesA, "deal", "get", `{"id":"`+id+`"}`)
	if fmt.Sprint(got["contacts"]) != fmt.Sprint(sortedIDs(c1, c2)) || fmt.Sprint(got["attachments"]) != fmt.Sprint(sortedIDs(f2, f3)) ||
		got["contract_file"] != f1.String() {
		t.Fatalf("get: %v", got)
	}
	items := items(e.mustInvoke(t, salesA, "deal", "query", `{"fields":["contacts","attachments"]}`))
	if len(items) != 1 || fmt.Sprint(items[0]["contacts"]) != fmt.Sprint(sortedIDs(c1, c2)) {
		t.Fatalf("query: %v", items)
	}
	// 差异更新：移除 f2、c1，替换 contract_file
	f4 := e.seedFile(t, salesA, fFile)
	e.mustInvoke(t, salesA, "deal", "update", fmt.Sprintf(`{"id":"%s","row_version":1,"contacts":["%s"],"attachments":["%s"],"contract_file":"%s"}`, id, c2, f3, f4))
	links = e.sysRows(t, `SELECT to_jsonb(l.file_id) FROM SYS.file_link l WHERE record_id = $1`, id)
	if len(links) != 2 {
		t.Fatalf("file_link after update: %v", links)
	}
	if fmt.Sprint(sortedIDs(lk.released...)) != fmt.Sprint(sortedIDs(f1, f2)) {
		t.Fatalf("ReleaseUnlinked: %v", lk.released)
	}
	h := e.sysRows(t, `SELECT to_jsonb(h) FROM SYS.record_history h WHERE record_id = $1 AND action = 'update'`, id)
	ch := h[0]["changes"].(map[string]any)
	if fmt.Sprint(ch[deal.Field("contacts").ID]) != fmt.Sprint([]any{sortedIDs(c1, c2), []any{c2.String()}}) {
		t.Fatalf("history: %v", ch)
	}
	// 超过 maxCount
	_, err := e.invoke(t, salesA, "deal", "update", fmt.Sprintf(`{"id":"%s","row_version":2,"attachments":["%s","%s","%s"]}`, id, f2, f3, f1))
	if ce := contract.AsError(err); ce.Code != contract.CodeValidationFailed || len(ce.FieldErrors) == 0 || ce.FieldErrors[0].Field != "attachments" {
		t.Fatalf("maxCount: %v", err)
	}
	// Linker 拒绝
	f5 := e.seedFile(t, salesB, fMulti)
	lk.fail[f5] = true
	if _, err := e.invoke(t, salesA, "deal", "update", fmt.Sprintf(`{"id":"%s","row_version":2,"attachments":["%s"]}`, id, f5)); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("linker: %v", err)
	}
	// 引用不存在的记录
	if _, err := e.invoke(t, salesA, "deal", "update", fmt.Sprintf(`{"id":"%s","row_version":2,"contacts":["%s"]}`, id, uuid.New())); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("multiref FK: %v", err)
	}
	// 没有 Linker 时附件写入不可用
	e.svc.d.Linker = nil
	if _, err := e.invoke(t, salesA, "deal", "update", fmt.Sprintf(`{"id":"%s","row_version":2,"attachments":[]}`, id)); codeOf(err) != contract.CodeUnavailable {
		t.Fatalf("no linker: %v", err)
	}
	// 不涉及附件的写入不需要 Linker
	e.mustInvoke(t, salesA, "deal", "update", fmt.Sprintf(`{"id":"%s","row_version":2,"name":"d2"}`, id))
	_ = time.Now
}
