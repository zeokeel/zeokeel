package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// CloudEvent 是 CloudEvents 1.0.2 结构化 JSON 信封（第 5.7.2 节）。扩展属性 zeokeeldepth 计数流程链深度（第 11.4.3 节）。
type CloudEvent struct {
	SpecVersion     string          `json:"specversion"`
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Subject         string          `json:"subject,omitempty"`
	Time            time.Time       `json:"time"`
	DataContentType string          `json:"datacontenttype,omitempty"`
	Data            json.RawMessage `json:"data,omitempty"`
	Depth           int             `json:"zeokeeldepth,omitempty"`
	// Extensions 是其他扩展属性。
	Extensions map[string]any `json:"-"`
}

// bounded: 只读常量表，初始化后不再写入。
var knownAttrs = map[string]bool{"specversion": true, "id": true, "source": true, "type": true, "subject": true, "time": true,
	"datacontenttype": true, "data": true, "zeokeeldepth": true}

type cloudEventAlias CloudEvent

// MarshalJSON 输出扩展属性为顶层属性。
func (e CloudEvent) MarshalJSON() ([]byte, error) {
	a := cloudEventAlias(e)
	if a.SpecVersion == "" {
		a.SpecVersion = "1.0"
	}
	b, err := json.Marshal(a)
	if err != nil || len(e.Extensions) == 0 {
		return b, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for k, v := range e.Extensions {
		if !knownAttrs[k] {
			m[k] = v
		}
	}
	return json.Marshal(m)
}

// UnmarshalJSON 读取扩展属性。
func (e *CloudEvent) UnmarshalJSON(b []byte) error {
	var a cloudEventAlias
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	*e = CloudEvent(a)
	for k, v := range m {
		if !knownAttrs[k] {
			if e.Extensions == nil {
				e.Extensions = map[string]any{}
			}
			e.Extensions[k] = v
		}
	}
	return nil
}

// App 返回 subject 中的应用 key（<key>/<名称>）。
func (e *CloudEvent) App() string {
	app, _, _ := strings.Cut(e.Subject, "/")
	return app
}

// generic 返回事件的通用 JSON 表示（map）。
func (e *CloudEvent) generic() map[string]any {
	b, _ := json.Marshal(e)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

// EventFilter 是 listen.to / schedule.on 中一个过滤器的 with（第 11.3 节）：
// 上下文属性相等匹配，data 子集匹配（对象递归，数组整体相等）。
type EventFilter map[string]any

// Matches 报告事件是否匹配。
func (f EventFilter) Matches(e *CloudEvent) bool {
	if len(f) == 0 {
		return true
	}
	g := e.generic()
	for k, want := range f {
		got, ok := g[k]
		if !ok {
			return false
		}
		if k == "data" {
			if !subsetMatch(want, got) {
				return false
			}
			continue
		}
		if !jsonEqual(want, got) {
			return false
		}
	}
	return true
}

func subsetMatch(want, got any) bool {
	wm, ok := want.(map[string]any)
	if !ok {
		return jsonEqual(want, got)
	}
	gm, ok := got.(map[string]any)
	if !ok {
		return false
	}
	for k, wv := range wm {
		gv, ok := gm[k]
		if !ok || !subsetMatch(wv, gv) {
			return false
		}
	}
	return true
}

// jsonEqual 比较两个通用 JSON 值（数字按 float64 比较）。
func jsonEqual(a, b any) bool {
	return reflect.DeepEqual(normalizeJSON(a), normalizeJSON(b))
}

func normalizeJSON(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// EventTypePrefix 返回反转的 API 组名（zeokeel.com → com.zeokeel），事件类型以它为前缀（第 5.7.2 节）。
func EventTypePrefix(apiGroup string) string { return contract.ReverseAPIGroup(apiGroup) }

// NewEvent 构造平台事件：id 为 UUIDv7，source = zeokeel://<部署 ID>/<key>（第 5.7.2 节）。
func NewEvent(deploymentID, app, typ, subject string, data any, now time.Time) (*CloudEvent, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return &CloudEvent{SpecVersion: "1.0", ID: uuid.Must(uuid.NewV7()).String(), Source: brand.EventSourceScheme + deploymentID + "/" + appKey(app),
		Type: typ, Subject: subject, Time: now.UTC(), DataContentType: "application/json", Data: b}, nil
}

// WriteOutbox 在业务事务中写入 outbox 并 NOTIFY zeokeel_outbox '<key>'（随提交送达，第 11.2 节）。tx 为 zeokeel_app_<key>_rw 事务。
func WriteOutbox(ctx context.Context, tx store.DBTX, app string, e *CloudEvent) error {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(e.ID)
	if err != nil {
		return fmt.Errorf("outbox 事件 id 必须是 UUID: %w", err)
	}
	if d := contract.ChainDepth(ctx); d > e.Depth {
		e.Depth = d // 流程发起的写入：事件带链深度（第 11.4.3 节）
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, sqlq("outbox_insert", n), id, b); err != nil {
		return fmt.Errorf("写入 outbox: %w", err)
	}
	return store.Notify(ctx, tx, store.ChannelOutbox, app)
}
