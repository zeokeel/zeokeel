// Package history 写入字段级变更历史（规格第 7.9 节）。
package history

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Masked 是敏感字段在历史中的占位值。
const Masked = "***"

// tracked 是记入历史的系统列。
var tracked = []string{"owner_id", "deleted_at"}

// Changes 返回 {字段稳定 ID: [旧值, 新值]}，只含值发生变化的业务字段与 owner_id、deleted_at；
// old 为 nil 表示新建。mask 为 true 时敏感字段的值保存为 "***"（配置 history.mask_sensitive）。
func Changes(o *model.Object, old, cur map[string]any, mask bool) map[string][2]any {
	out := map[string][2]any{}
	check := func(f *model.Field) {
		ov, nv := old[f.Name], cur[f.Name]
		if equal(ov, nv) {
			return
		}
		if (mask && f.Sensitive) || f.Encrypted { // 加密字段一律掩码（第 5.5.10 节）
			ov, nv = Masked, Masked
			if old == nil {
				ov = nil
			}
		}
		out[f.ID] = [2]any{ov, nv}
	}
	for _, f := range o.Fields {
		check(f)
	}
	for _, n := range tracked {
		check(o.Field(n))
	}
	return out
}

func equal(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	if err1 != nil || err2 != nil {
		return reflect.DeepEqual(a, b)
	}
	return string(ja) == string(jb)
}

// ByName 把以稳定 ID 为键的变更转换为以字段名为键（事件 data.changes）。
func ByName(o *model.Object, ch map[string][2]any) map[string][2]any {
	out := make(map[string][2]any, len(ch))
	for _, f := range o.AllFields() {
		if v, ok := ch[f.ID]; ok {
			out[f.Name] = v
		}
	}
	return out
}

// Entry 是 record_history 的一行。
type Entry struct {
	ID         uuid.UUID
	ObjectID   string
	RecordID   uuid.UUID
	At         time.Time
	ActorID    uuid.UUID
	ClientID   string
	Action     string // create | update | delete | restore | assign | transition | action | recalc
	Transition string
	Changes    map[string][2]any
	TraceID    string
}

// Insert 写入一条变更历史（app_<key>_sys.record_history，rw 只有 INSERT 与 SELECT）。
func Insert(ctx context.Context, q store.DBTX, sysSchema string, e Entry) error {
	ch, err := json.Marshal(e.Changes)
	if err != nil {
		return fmt.Errorf("编码变更: %w", err)
	}
	var client, transition, trace *string
	if e.ClientID != "" {
		client = &e.ClientID
	}
	if e.Transition != "" {
		transition = &e.Transition
	}
	if e.TraceID != "" {
		trace = &e.TraceID
	}
	_, err = q.Exec(ctx, "INSERT INTO "+pgx.Identifier{sysSchema, "record_history"}.Sanitize()+
		" (id, object_id, record_id, at, actor_id, client_id, action, transition, changes, trace_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)",
		e.ID, e.ObjectID, e.RecordID, e.At, e.ActorID, client, e.Action, transition, ch, trace)
	if err != nil {
		return fmt.Errorf("写入变更历史: %w", err)
	}
	return nil
}
