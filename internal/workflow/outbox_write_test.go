package workflow

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/store"
)

// execRecorder 记录 Exec 的语句与参数。
type execRecorder struct {
	sqls []string
	args [][]any
}

func (r *execRecorder) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	r.sqls = append(r.sqls, sql)
	r.args = append(r.args, args)
	return pgconn.CommandTag{}, nil
}
func (r *execRecorder) Query(context.Context, string, ...any) (pgx.Rows, error) {
	panic("不应查询")
}
func (r *execRecorder) QueryRow(context.Context, string, ...any) pgx.Row { panic("不应查询") }

// 写 outbox 与 NOTIFY 是同一条语句（ADR-537）。
func TestWriteOutboxSingleStatement(t *testing.T) {
	r := &execRecorder{}
	ev := &CloudEvent{ID: uuid.Must(uuid.NewV7()).String(), Type: "x"}
	if err := WriteOutbox(context.Background(), r, "crm", ev); err != nil {
		t.Fatal(err)
	}
	if len(r.sqls) != 1 || !strings.Contains(r.sqls[0], "outbox") || !strings.Contains(r.sqls[0], "pg_notify") {
		t.Fatalf("语句：%q", r.sqls)
	}
	a := r.args[0]
	if a[len(a)-2] != store.ChannelOutbox || a[len(a)-1] != "crm" {
		t.Fatalf("参数：%v", a)
	}
}
