package files

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeExtractQueue struct {
	mu  sync.Mutex
	ids []uuid.UUID
}

func (q *fakeExtractQueue) enqueue(_ context.Context, tx pgx.Tx, app string, id uuid.UUID) error {
	if tx == nil || app == "" {
		panic("需要事务与应用")
	}
	q.mu.Lock()
	q.ids = append(q.ids, id)
	q.mu.Unlock()
	return nil
}

func (q *fakeExtractQueue) count() int { q.mu.Lock(); defer q.mu.Unlock(); return len(q.ids) }

// 上传完成（可提取类型）时在同一事务入队文本提取（第 13.1.6 节）；extract_text 读到 pending 时补入队。
func TestUploadEnqueuesExtraction(t *testing.T) {
	q := &fakeExtractQueue{}
	f := newFixture(t, nil, func(d *Deps) { d.EnqueueExtraction = q.enqueue })
	ctx := context.Background()
	specs := f.svc.Specs(f.app)
	call := func(id string, args any) (*contract.Result, error) {
		b, _ := json.Marshal(args)
		return specByID(specs, id).Handler(ctx, &contract.Call{CapabilityID: id, Principal: f.principal(f.user), Args: b})
	}
	res, err := call(f.app+".file.upload", map[string]any{"object": "contract", "field": "scan", "name": "a.txt", "size": 12, "mime": "text/plain",
		"contentBase64": "6IO95Yqb5LiK5Lyg"})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Value.(*UploadResult).FileID
	if q.count() != 1 || q.ids[0] != id {
		t.Fatalf("入队 = %v", q.ids)
	}
	// pending 时 extract_text 补入队（任务以 unique_key 去重）
	r, err := call(f.app+".file.extract_text", map[string]any{"fileId": id})
	if err != nil || r.Value.(*TextResult).Status != TextPending || q.count() != 2 {
		t.Fatalf("%+v %v %d", r, err, q.count())
	}
	if err := f.svc.RunExtraction(ctx, f.app, id); err != nil {
		t.Fatal(err)
	}
	if _, err := call(f.app+".file.extract_text", map[string]any{"fileId": id}); err != nil || q.count() != 2 {
		t.Fatalf("已提取不再入队: %v %d", err, q.count())
	}
	// 不支持提取的类型不入队
	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
	if _, err := call(f.app+".file.upload", map[string]any{"object": "contract", "field": "scan", "name": "a.png", "size": 70, "mime": "image/png",
		"contentBase64": png}); err != nil {
		t.Fatal(err)
	}
	if q.count() != 2 {
		t.Fatalf("图片不应入队: %d", q.count())
	}
}
