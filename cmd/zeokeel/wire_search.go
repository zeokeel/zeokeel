package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/search/semantic"
	"github.com/zeokeel/zeokeel/internal/workflow"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 检索索引任务（第 13.2.2 节）与语义检索（第 13.3 节）的接入。

const (
	searchIndexJobKind      = "search.index"
	semanticBackfillJobKind = "search.semantic_backfill"
	semanticBackfillBatch   = 200
)

// searchIndexPayload 是 search.index 任务的载荷：处理器重新读取记录当前值，不使用事件中的记录内容。
type searchIndexPayload struct {
	App    string    `json:"app"`
	Object string    `json:"object"`
	ID     uuid.UUID `json:"id"`
}

// searchIndexSubscriber 是 outbox 分发器中的 search.index 订阅者（第 11.3 节）。
func searchIndexSubscriber(prefix string) workflow.EventSubscriber {
	types := map[string]bool{}
	for _, t := range []string{"created", "updated", "transitioned", "deleted", "restored"} {
		types[prefix+".record."+t] = true
	}
	parse := func(ev *workflow.CloudEvent) (searchIndexPayload, bool) {
		var d struct {
			Record struct {
				ID uuid.UUID `json:"id"`
			} `json:"record"`
		}
		app, obj, _ := strings.Cut(ev.Subject, "/")
		if json.Unmarshal(ev.Data, &d) != nil || d.Record.ID == uuid.Nil || obj == "" {
			return searchIndexPayload{}, false
		}
		return searchIndexPayload{App: app, Object: obj, ID: d.Record.ID}, true
	}
	return workflow.EventSubscriber{Name: searchIndexJobKind, Queue: queue.QueueDefault, Kind: searchIndexJobKind,
		Match: func(ev *workflow.CloudEvent) bool {
			if !types[ev.Type] {
				return false
			}
			_, ok := parse(ev)
			return ok
		},
		Payload: func(app string, ev *workflow.CloudEvent) any {
			p, _ := parse(ev)
			if app != "" {
				p.App = app // 分发的应用引用：测试环境为 "<key>@test"，主题中只有 key（第 6.20.4 节）
			}
			return p
		}}
}

type recordIndexer interface {
	Reindex(ctx context.Context, app, objectID string, recordID uuid.UUID) error
}

type vectorSyncer interface {
	Sync(ctx context.Context, app, objectID string, recordID uuid.UUID) error
}

// runSearchIndex 执行 search.index：重建全文索引，语义检索开启时再同步向量。对象已不在当前快照中时跳过。
func runSearchIndex(ctx context.Context, payload []byte, objectID func(app, name string) (string, bool), idx recordIndexer, vec vectorSyncer) error {
	var p searchIndexPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("解析 search.index 载荷: %w", err)
	}
	oid, ok := objectID(p.App, p.Object)
	if !ok {
		return nil
	}
	if err := idx.Reindex(ctx, p.App, oid, p.ID); err != nil {
		return err
	}
	if vec == nil {
		return nil
	}
	return vec.Sync(ctx, p.App, oid, p.ID)
}

// objectID 按应用当前快照把对象名换成稳定 ID。
func (w *wiring) objectID(app, name string) (string, bool) {
	m, err := w.dataModel(context.Background(), app)
	if err != nil {
		return "", false
	}
	for _, o := range m.Objects {
		if o.Name == name {
			return o.ID, true
		}
	}
	return "", false
}

// openSemantic 在配置了嵌入接口时创建语义检索服务（第 13.3 节）；未配置或全文检索不可用时保持关闭。
func (w *wiring) openSemantic(env *serveEnv) error {
	ec := env.cfg.Search.Embedding
	if !ec.Enabled() || w.search == nil {
		return nil
	}
	var key string
	if ec.APIKeyFile != "" {
		var err error
		if key, err = config.ReadSecretFile(ec.APIKeyFile); err != nil {
			return fmt.Errorf("读取 search.embedding.api_key_file: %w", err)
		}
	}
	emb, err := semantic.NewOpenAI(env.outbound, semantic.OpenAIConfig{BaseURL: ec.BaseURL, Model: ec.Model, APIKey: key, Dimensions: ec.Dimensions})
	if err != nil {
		return fmt.Errorf("嵌入接口: %w", err)
	}
	w.sem, err = semantic.New(semantic.Deps{DB: w.pools.Runtime, Search: w.search, Embedder: emb, Logger: env.log})
	if err != nil {
		return fmt.Errorf("语义检索: %w", err)
	}
	w.semDims = ec.Dimensions
	return nil
}

// provisionSemanticTable 是 app.provision 建系统表之后的步骤（schema.Deps.AfterSystemTables，第 13.3 节）：
// 配置了嵌入接口（semDims > 0）时建语义检索向量表；未配置或 pgvector 不可用时为空操作。
func (w *wiring) provisionSemanticTable(ctx context.Context, key string) error {
	if w.semDims == 0 {
		return nil
	}
	return semantic.EnsureTable(ctx, w.pools.Migrator, key, w.semDims)
}

// searchSpec 返回 <app>.search：语义检索开启时为混合检索，否则为全文检索。
func (w *wiring) searchSpec(app string) contract.CapabilitySpec {
	if w.sem != nil {
		return w.sem.Spec(app)
	}
	return w.search.Spec(app)
}

// searchSpecTier 使 <app>.search 的层级与 dsl.App.Tools() 一致（ADR-103）。
func searchSpecTier(spec contract.CapabilitySpec, a *dsl.App) contract.CapabilitySpec {
	if a.SearchTier() != dsl.TierCore {
		spec.Tier = contract.TierExtended
	}
	return spec
}

// startSearchIndex 登记 search.index 订阅者与处理器；语义检索开启时另登记每小时的向量回填
// （EnsureTable 建表后 Backfill：覆盖新建应用、开启语义检索与更换模型，第 13.3 节）。
func (w *wiring) startSearchIndex() {
	if w.search == nil {
		return
	}
	var vec vectorSyncer
	if w.sem != nil {
		vec = w.sem
	}
	w.wf.AddSubscriber(searchIndexSubscriber(workflow.EventTypePrefix(w.apiGroup)))
	w.worker.Handle(searchIndexJobKind, queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		return queue.Outcome{}, runSearchIndex(ctx, j.Payload, w.objectID, w.search, vec)
	}})
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskSearchIndexGaps, Cron: "*/15 * * * *", Run: w.enqueueSearchIndexGaps})
	if w.sem == nil {
		return
	}
	var ensured sync.Map
	w.worker.Handle(semanticBackfillJobKind, queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
		app := j.AppKey
		if _, ok := ensured.Load(app); !ok {
			if err := semantic.EnsureTable(ctx, w.pools.Migrator, app, w.semDims); err != nil {
				return queue.Outcome{}, fmt.Errorf("建向量表（%s）: %w", app, err)
			}
			ensured.Store(app, true)
		}
		for {
			n, err := w.sem.Backfill(ctx, app, semanticBackfillBatch)
			if err != nil || n == 0 {
				return queue.Outcome{}, err
			}
		}
	}})
	w.wf.AddSystemTask(workflow.SystemTask{Name: "semantic_backfill", Cron: "15 * * * *", Run: func(ctx context.Context) error {
		return w.enqueuePerApp(ctx, queue.QueueBackfill, semanticBackfillJobKind, func(app string) any { return map[string]string{"app": app} })
	}})
}

// taskSearchIndexGaps 是检索索引缺口检查的系统任务名（ADR-103）。
const taskSearchIndexGaps = "search_index_gaps"

// enqueueSearchIndexGaps 为有缺口的 active 应用入队 app.search_reindex（ADR-103）：对象有检索字段、已有记录
// 却没有任何索引行——升级后以标题与编号兜底检索的对象、旧版本未建索引的数据。已排队的重建不重复入队。
func (w *wiring) enqueueSearchIndexGaps(ctx context.Context) error {
	apps, err := w.activeApps(ctx)
	if err != nil {
		return err
	}
	hasRecs := func(ctx context.Context, m *model.App, objectID string) (bool, error) {
		ids, err := w.data.RecordIDs(ctx, m, objectID, uuid.Nil, 1)
		return len(ids) > 0, err
	}
	var errs []error
	for _, app := range apps {
		m, err := w.dataModel(ctx, app)
		if err != nil {
			continue // 快照尚未加载（应用刚上线）：下一轮再检查
		}
		gap, err := searchIndexGap(ctx, m, w.search.HasDocs, hasRecs)
		if err == nil && gap {
			err = w.enqueueAppReindex(ctx, app)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", app, err))
		}
	}
	return errors.Join(errs...)
}

// searchIndexGap 报告应用中是否有对象需要重建索引：有检索字段（含兜底）、有记录、却没有任何索引行。
func searchIndexGap(ctx context.Context, m *model.App,
	hasDocs func(ctx context.Context, app, objectID string) (bool, error),
	hasRecords func(ctx context.Context, m *model.App, objectID string) (bool, error)) (bool, error) {
	for _, o := range m.Objects {
		if len(o.SearchFields) == 0 {
			continue
		}
		ok, err := hasDocs(ctx, m.Ref(), o.ID)
		if err != nil {
			return false, err
		}
		if ok {
			continue
		}
		if ok, err = hasRecords(ctx, m, o.ID); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}
