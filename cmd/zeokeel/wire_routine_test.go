package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

type fakeRoutineTicker struct {
	calls int
	err   error
}

func (f *fakeRoutineTicker) RoutineTick(context.Context) (int, error) {
	f.calls++
	return 1, f.err
}

// TestRegisterRoutineTick：登记 agent_routine_tick 系统任务（每分钟，第 21.13 节）；platform 未初始化时跳过执行。
func TestRegisterRoutineTick(t *testing.T) {
	w := &wiring{wf: &workflow.Engine{}}
	w.registerRoutineTick()
	var task *workflow.SystemTask
	for _, st := range w.wf.SystemTasks() {
		if st.Name == taskAgentRoutineTick {
			x := st
			task = &x
		}
	}
	require.NotNil(t, task, "应登记 %s 系统任务", taskAgentRoutineTick)
	assert.Equal(t, "* * * * *", task.Cron)
	require.NoError(t, task.Run(context.Background()))

	f := &fakeRoutineTicker{}
	require.NoError(t, routineTickHook(f)(context.Background()))
	assert.Equal(t, 1, f.calls)
	boom := errors.New("boom")
	f = &fakeRoutineTicker{err: boom}
	require.ErrorIs(t, routineTickHook(f)(context.Background()), boom)
}

// ---- 事件触发的定时任务（第 21.13.2 节，ADR-284） ----

func TestRoutineEventSubscriberMatchesOnlyTargets(t *testing.T) {
	idx := &routineTargetIndex{}
	sub := routineEventSubscriber("com.example.paas", idx)
	assert.Equal(t, routineEventJobKind, sub.Name)
	rec := uuid.Must(uuid.NewV7())
	ev := &workflow.CloudEvent{ID: "e1", Type: "com.example.paas.record.updated", Subject: "crm/contract",
		Data: json.RawMessage(`{"record":{"id":"` + rec.String() + `","row_version":2},"changes":{"stage":["a","b"],"amount":[1,2]}}`)}
	idx.set(nil)
	assert.False(t, sub.Match(ev), "没有关注该对象的定时任务时不入队")
	idx.set([]string{"crm/contract"})
	assert.True(t, sub.Match(ev))
	ev2 := *ev
	ev2.Type = "com.example.paas.record.deleted"
	assert.False(t, sub.Match(&ev2), "删除事件不触发")
	ev3 := *ev
	ev3.Extensions = map[string]any{"zeokeelnoautomation": true}
	assert.False(t, sub.Match(&ev3), "导入时选择不触发自动化")
	ev4 := *ev
	ev4.Subject = "crm/customer"
	assert.False(t, sub.Match(&ev4))

	p, ok := sub.Payload("crm", ev).(routineEventPayload)
	require.True(t, ok)
	got := p.event()
	assert.Equal(t, "crm", got.App)
	assert.Equal(t, "contract", got.Object)
	assert.Equal(t, "updated", got.Type)
	assert.Equal(t, rec, got.RecordID)
	assert.ElementsMatch(t, []string{"stage", "amount"}, got.Changed)
	assert.Equal(t, "e1", got.EventID)
	// 测试环境的应用引用原样带上，平台据 "@" 跳过
	p2 := sub.Payload("crm@test", ev).(routineEventPayload)
	assert.Equal(t, "crm@test", p2.event().App)
}

type fakeQueryInvoker struct {
	id   string
	args json.RawMessage
	p    *contract.Principal
	res  *contract.Result
	err  error
}

func (f *fakeQueryInvoker) Invoke(_ context.Context, p *contract.Principal, id string, args json.RawMessage) (*contract.Result, error) {
	f.id, f.args, f.p = id, args, p
	return f.res, f.err
}

func TestRoutineRecordsQueryAsEmployee(t *testing.T) {
	r1 := uuid.Must(uuid.NewV7())
	inv := &fakeQueryInvoker{res: &contract.Result{Value: map[string]any{"items": []any{map[string]any{"id": r1.String(), "title": "华东项目合同"}}}}}
	m := &model.App{Objects: []*model.Object{{Name: "contract", Title: "合同", TitleField: "title"}}}
	src := routineRecords{invoker: func() contract.Invoker { return inv }, model: func(context.Context, string) (*model.App, error) { return m, nil }}
	p := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelAgent}
	objTitle, recs, err := src.QueryRecords(context.Background(), p, "crm", "contract", json.RawMessage(`{"field":"id","op":"eq","value":"x"}`), 1)
	require.NoError(t, err)
	assert.Equal(t, "合同", objTitle)
	require.Len(t, recs, 1)
	assert.Equal(t, r1, recs[0].ID)
	assert.Equal(t, "华东项目合同", recs[0].Title)
	assert.Equal(t, "crm.contract.query", inv.id)
	assert.Same(t, p, inv.p)
	assert.JSONEq(t, `{"filter":{"field":"id","op":"eq","value":"x"},"limit":1,"fields":["title"]}`, string(inv.args))

	// 对象不存在：not_found（平台视为不可读）
	_, _, err = src.QueryRecords(context.Background(), p, "crm", "nope", nil, 1)
	var ce *contract.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, contract.CodeNotFound, ce.Code)
}

// 审计 6.3-11：匹配清单尚未加载（启动初期）时放行，不能把事件丢掉（平台侧会再按定时任务过滤）。
func TestRoutineTargetIndexUnloadedPasses(t *testing.T) {
	idx := &routineTargetIndex{}
	assert.True(t, idx.has("crm/contract"), "未加载时应放行")
	idx.set(nil)
	assert.False(t, idx.has("crm/contract"))
}

// 审计 6.3-10：只有应用确实不存在时才返回 not_found；读取数据模型的其他错误是暂时错误（事件任务会重试）。
func TestRoutineRecordsModelErrorMapping(t *testing.T) {
	p := &contract.Principal{UserID: uuid.New(), Channel: contract.ChannelAgent}
	src := routineRecords{invoker: func() contract.Invoker { return &fakeQueryInvoker{} },
		model: func(context.Context, string) (*model.App, error) { return nil, errors.New("数据库连接中断") }}
	_, _, err := src.QueryRecords(context.Background(), p, "crm", "contract", nil, 1)
	require.Error(t, err)
	assert.NotEqual(t, contract.CodeNotFound, contract.AsError(err).Code)
	src.model = func(context.Context, string) (*model.App, error) {
		return nil, fmt.Errorf("加载: %w", store.ErrNotFound)
	}
	_, _, err = src.QueryRecords(context.Background(), p, "crm", "contract", nil, 1)
	assert.Equal(t, contract.CodeNotFound, contract.AsError(err).Code)
}
