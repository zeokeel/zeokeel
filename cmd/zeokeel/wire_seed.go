package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/sample"
	"github.com/zeokeel/zeokeel/internal/schema/testenv"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 测试环境示例数据（v2，第 6.20.5 节）：任务 testenv.seed 的处理器。读取测试环境快照的数据模型（"<key>@test"）、
// 模板示例数据（origin = template:<名>）、人员与部门候选，由 internal/data/sample 经 data.SeedWriter（写入管道）写入。

// seedTestEnv 实现 testenv.Deps.Seed（reset {seed: true}）：以默认参数入队 testenv.seed。
func (w *wiring) seedTestEnv(ctx context.Context, app string, actor uuid.UUID) error {
	_, err := w.testEnvManager().EnqueueSeed(ctx, app, actor, testenv.SeedPayload{})
	return err
}

// runSeed 处理 testenv.seed；结果为 sample.Result。生成过程中的致命错误不重试（已写入的数据不能安全地重复写入）。
func (w *wiring) runSeed(ctx context.Context, payload []byte) (json.RawMessage, error) {
	p, err := testenv.ParseSeedPayload(payload)
	if err != nil {
		return nil, queue.Permanent(err)
	}
	if w.data == nil {
		return nil, errors.New("数据服务未初始化")
	}
	app, err := w.dataModel(ctx, store.AppRef(p.App, contract.EnvTest))
	if err != nil {
		return nil, fmt.Errorf("读取测试环境 %s 的快照: %w", p.App, err)
	}
	actor := p.CreatedBy
	if actor == uuid.Nil {
		actor = contract.SystemUserID
	}
	now := time.Now()
	var origin string
	if err := w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT origin FROM platform.app WHERE key = $1`, p.App).Scan(&origin)
	}); err != nil {
		return nil, fmt.Errorf("读取应用来源: %w", err)
	}
	recs, err := templateSamples(origin, now, app.Location())
	if err != nil {
		return nil, queue.Permanent(err)
	}
	users, depts, err := w.seedPeople(ctx, p.App, actor)
	if err != nil {
		return nil, err
	}
	res, err := sample.Run(ctx, app, w.data.SeedWriter(app, actor, p.RunAutomations), recs,
		sample.Env{Now: now, Users: users, Departments: depts},
		sample.Options{Objects: p.Objects, PerObject: p.PerObject, RunAutomations: p.RunAutomations})
	if err != nil {
		return nil, queue.Permanent(err)
	}
	return json.Marshal(res)
}

// seedPeople 返回人员字段的候选（调用者在前，其后为测试环境中直接绑定的用户）与部门候选（这些人所在的部门；
// 都没有部门时取任意启用的部门，最多 20 个）。
func (w *wiring) seedPeople(ctx context.Context, app string, actor uuid.UUID) ([]uuid.UUID, []uuid.UUID, error) {
	users := []uuid.UUID{actor}
	n, err := store.AppNamesForEnv(app, contract.EnvTest)
	if err != nil {
		return nil, nil, err
	}
	err = store.InTx(ctx, w.pools.Runtime, store.TxOptions{Role: n.RWRole, Session: store.SystemSession(""), ReadOnly: true}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT subject_id FROM `+pgx.Identifier{n.SysSchema, "role_binding"}.Sanitize()+
			` WHERE subject_type = 'user' ORDER BY subject_id LIMIT 50`)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		for _, id := range ids {
			if !slices.Contains(users, id) {
				users = append(users, id)
			}
		}
		return err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("读取测试环境成员: %w", err)
	}
	var depts []uuid.UUID
	err = w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ud.dept_id FROM platform.user_department ud JOIN platform.department d ON d.id = ud.dept_id
 WHERE ud.user_id = ANY ($1) AND d.status = 'active' ORDER BY 1`, users)
		if err != nil {
			return err
		}
		if depts, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil || len(depts) > 0 {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id FROM platform.department WHERE status = 'active' ORDER BY sort, id LIMIT 20`)
		if err != nil {
			return err
		}
		depts, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("读取部门: %w", err)
	}
	return users, depts, nil
}

// templateSamples 返回应用来源模板的示例数据（第 6.20.5 节第 1 条）；不是来自内置模板或模板没有示例数据时返回 nil。
func templateSamples(origin string, now time.Time, loc *time.Location) (map[string][]sample.Record, error) {
	name, ok := strings.CutPrefix(origin, "template:")
	if !ok || !slices.Contains(templates.Names(), name) {
		return nil, nil
	}
	raw, err := templates.Samples(name)
	if err != nil {
		return nil, fmt.Errorf("读取模板 %s 的示例数据: %w", name, err)
	}
	if len(raw) == 0 {
		return nil, nil
	}
	return sampleRecords(raw, now, loc)
}

// sampleRecords 把模板示例记录转换为生成器的记录：'@<_id>' → sample.Ref，相对时间按应用时区换算（第 14.8.1 节）。
func sampleRecords(in map[string][]templates.Sample, now time.Time, loc *time.Location) (map[string][]sample.Record, error) {
	out := make(map[string][]sample.Record, len(in))
	for obj, list := range in {
		for i, s := range list {
			fields := make(map[string]any, len(s.Fields))
			for k, v := range s.Fields {
				x, err := sampleValue(v, now, loc)
				if err != nil {
					return nil, fmt.Errorf("%s 第 %d 条 %s: %w", obj, i+1, k, err)
				}
				fields[k] = x
			}
			out[obj] = append(out[obj], sample.Record{ID: s.ID, Fields: fields})
		}
	}
	return out, nil
}

func sampleValue(v any, now time.Time, loc *time.Location) (any, error) {
	if id, ok := templates.SampleRef(v); ok {
		return sample.Ref(id), nil
	}
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i := range x {
			r, err := sampleValue(x[i], now, loc)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	case string:
		if x == sample.Me {
			return x, nil
		}
	}
	return templates.ResolveSampleValue(v, now, loc)
}
