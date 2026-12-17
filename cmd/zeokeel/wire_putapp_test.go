package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zeokeel/zeokeel/internal/store"
)

type putAppStatesFake struct{ events []store.Event }

func (f *putAppStatesFake) HandleEvent(ev store.Event) { f.events = append(f.events, ev) }

type putAppMCPFake struct {
	refs []string
	nos  []int64
}

func (f *putAppMCPFake) SnapshotChanged(_ context.Context, ref string, no int64) {
	f.refs = append(f.refs, ref)
	f.nos = append(f.nos, no)
}

// putApp 的通知接线：正式版先使应用状态缓存失效，能力放入注册表后通知 MCP（ref 为应用 key）；
// 测试环境（"<key>@test"）不动正式版的状态缓存，MCP 通知带测试环境引用（只影响测试端点）。
func TestPutAppNotify(t *testing.T) {
	st, m := &putAppStatesFake{}, &putAppMCPFake{}
	after := putAppNotify(st, m, "crm@test", 7)
	assert.Empty(t, st.events)
	assert.Empty(t, m.refs, "MCP 通知在注册表更新之后")
	after()
	assert.Equal(t, []string{"crm@test"}, m.refs)
	assert.Equal(t, []int64{7}, m.nos)

	st, m = &putAppStatesFake{}, &putAppMCPFake{}
	putAppNotify(st, m, "crm", 8)()
	assert.Equal(t, []store.Event{{Type: store.EventSnapshotChanged, App: "crm"}}, st.events)
	assert.Equal(t, []string{"crm"}, m.refs)

	// MCP 未启用（nil）时不通知
	putAppNotify(st, nil, "crm", 9)()
}
