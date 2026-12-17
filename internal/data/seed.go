package data

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/store"
)

// SeedClientID 是示例数据写入在审计中的客户端标识（第 6.20.5 节）。
const SeedClientID = "zeokeel:testenv.seed"

// SeedWriter 把示例数据经写入管道（第 7.5 节：校验规则、计算、自动编号生效）以系统上下文写入应用（测试环境，第 6.20.5 节第 3 条）：
// created_by / owner_id 为调用者；events = false 时不写 outbox（不触发自动化与审批）。实现 sample.Writer。
type SeedWriter struct {
	s      *Service
	app    *model.App
	actor  uuid.UUID
	events bool
}

// SeedWriter 返回 app 的示例数据写入器；runAutomations 为 false 时本批写入不产生 outbox 事件。
func (s *Service) SeedWriter(app *model.App, actor uuid.UUID, runAutomations bool) *SeedWriter {
	return &SeedWriter{s: s, app: app, actor: actor, events: runAutomations}
}

func (w *SeedWriter) object(name string) (*model.Object, error) {
	o := w.app.Object(name)
	if o == nil || o.IsExternal() {
		return nil, contract.Errorf(contract.CodeNotFound, "对象 %s 不存在或不能写入", name)
	}
	return o, nil
}

func (w *SeedWriter) call(o *model.Object, verb string, values map[string]any) *contract.Call {
	args, _ := json.Marshal(values)
	return &contract.Call{CapabilityID: w.app.Key + "." + o.Name + "." + verb, Args: args,
		Principal: &contract.Principal{UserID: w.actor, ClientID: SeedClientID, Channel: contract.ChannelWorkflow, Env: w.app.Env}}
}

func (w *SeedWriter) sys() *sysRun {
	return &sysRun{initiator: w.actor, audit: map[string]any{"seed": true}, noEvents: !w.events}
}

// Create 新建一条记录（先按 create inputSchema 校验），返回记录 ID。
func (w *SeedWriter) Create(ctx context.Context, object string, values map[string]any) (uuid.UUID, error) {
	o, err := w.object(object)
	if err != nil {
		return uuid.Nil, err
	}
	if len(o.CreateInput) > 0 {
		if err := w.s.validateDoc(&o.CreateInput, "urn:zeokeel:create:"+o.ID, o.CreateInput, values, "示例数据"); err != nil {
			return uuid.Nil, err
		}
	}
	res, err := w.s.writeWith(ctx, w.app, o, w.call(o, "create", values), w.sys(), func(ctx context.Context, wc *wctx) (any, error) {
		return w.s.opCreate(ctx, wc, copyRec(values))
	})
	if err != nil {
		return uuid.Nil, err
	}
	out, ok := res.Value.(*mutationOut)
	if !ok {
		return uuid.Nil, fmt.Errorf("新建结果类型 %T", res.Value)
	}
	return uuid.Parse(out.ID)
}

// Update 修改一条记录（回填环形引用；不检查 row_version）。
func (w *SeedWriter) Update(ctx context.Context, object string, id uuid.UUID, values map[string]any) error {
	o, err := w.object(object)
	if err != nil {
		return err
	}
	vals := copyRec(values)
	args := copyRec(values)
	args["id"] = id.String()
	_, err = w.s.writeWith(ctx, w.app, o, w.call(o, "update", args), w.sys(), func(ctx context.Context, wc *wctx) (any, error) {
		return w.s.opUpdate(ctx, wc, id, nil, vals)
	})
	return err
}

// IDs 返回对象中未删除记录的 ID（按 ID 升序，最多 limit 个）。
func (w *SeedWriter) IDs(ctx context.Context, object string, limit int) ([]uuid.UUID, error) {
	o, err := w.object(object)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	err = store.InTx(ctx, w.s.d.DB, store.TxOptions{Role: w.app.RWRole(), Session: store.SystemSession(""), ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, "SELECT id FROM "+query.Ident(w.app.Schema(), o.Name)+" WHERE deleted_at IS NULL ORDER BY id LIMIT $1", limit)
			if err != nil {
				return err
			}
			ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			return err
		})
	if err != nil {
		return nil, fmt.Errorf("读取 %s 的记录 ID: %w", o.Name, err)
	}
	return ids, nil
}
