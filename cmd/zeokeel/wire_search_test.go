package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// 第 13.2.2 节：记录的 create / update / 流转 / delete / restore 事件由 search.index 订阅者处理。
func TestSearchIndexSubscriber(t *testing.T) {
	s := searchIndexSubscriber("com.example.paas")
	id := uuid.New()
	for _, typ := range []string{"created", "updated", "transitioned", "deleted", "restored"} {
		ev := &workflow.CloudEvent{Type: "com.example.paas.record." + typ, Subject: "crm/customer",
			Data: json.RawMessage(`{"record":{"id":"` + id.String() + `"}}`)}
		require.True(t, s.Match(ev), typ)
		assert.Equal(t, searchIndexPayload{App: "crm", Object: "customer", ID: id}, s.Payload("crm", ev))
	}
	assert.False(t, s.Match(&workflow.CloudEvent{Type: "com.example.paas.comment.created", Subject: "crm/customer"}))
	assert.False(t, s.Match(&workflow.CloudEvent{Type: "com.example.paas.record.created", Subject: "crm/customer",
		Data: json.RawMessage(`{"record":{}}`)}), "没有记录 ID 的事件不入队")
	assert.Equal(t, "search.index", s.Kind)
	// v2：测试环境的事件（主题仍为 <key>/<对象>）按分发的应用引用索引到测试环境（第 6.20.4 节）
	ev := &workflow.CloudEvent{Type: "com.example.paas.record.created", Subject: "crm/customer",
		Data: json.RawMessage(`{"record":{"id":"` + id.String() + `"}}`)}
	assert.Equal(t, searchIndexPayload{App: "crm@test", Object: "customer", ID: id}, s.Payload("crm@test", ev))
}

type fakeIndexer struct{ calls []string }

func (f *fakeIndexer) Reindex(_ context.Context, app, obj string, id uuid.UUID) error {
	f.calls = append(f.calls, "reindex "+app+" "+obj+" "+id.String())
	return nil
}

func (f *fakeIndexer) Sync(_ context.Context, app, obj string, id uuid.UUID) error {
	f.calls = append(f.calls, "sync "+app+" "+obj+" "+id.String())
	return nil
}

// Reindex 之后调用语义检索 Sync（第 13.3 节）；对象名按当前快照换成稳定 ID；对象已不存在时跳过。
func TestRunSearchIndex(t *testing.T) {
	f := &fakeIndexer{}
	id := uuid.New()
	ids := func(app, name string) (string, bool) {
		return map[string]string{"customer": "obj_1"}[name], name == "customer"
	}
	p, _ := json.Marshal(searchIndexPayload{App: "crm", Object: "customer", ID: id})
	require.NoError(t, runSearchIndex(context.Background(), p, ids, f, f))
	assert.Equal(t, []string{"reindex crm obj_1 " + id.String(), "sync crm obj_1 " + id.String()}, f.calls)

	f.calls = nil
	require.NoError(t, runSearchIndex(context.Background(), p, ids, f, nil), "未开启语义检索时只重建全文索引")
	assert.Equal(t, []string{"reindex crm obj_1 " + id.String()}, f.calls)

	f.calls = nil
	p, _ = json.Marshal(searchIndexPayload{App: "crm", Object: "gone", ID: id})
	require.NoError(t, runSearchIndex(context.Background(), p, ids, f, f))
	assert.Empty(t, f.calls)
}

// searchIndexGap：有检索字段、已有记录但还没有任何索引行的对象需要重建（升级后标题/编号兜底的对象、
// 旧版本未建索引的数据，ADR-103）；没有记录或已有索引的对象不需要。
func TestSearchIndexGap(t *testing.T) {
	m := &model.App{Key: "crm", Objects: []*model.Object{
		{ID: "obj_a", Name: "a", SearchFields: []string{"name"}},
		{ID: "obj_b", Name: "b"},
		{ID: "obj_c", Name: "c", SearchFields: []string{"code"}},
	}}
	ctx := context.Background()
	docs := map[string]bool{"obj_a": true}
	recs := map[string]bool{"obj_a": true, "obj_b": true, "obj_c": false}
	hasDocs := func(_ context.Context, _ string, obj string) (bool, error) { return docs[obj], nil }
	hasRecs := func(_ context.Context, _ *model.App, obj string) (bool, error) { return recs[obj], nil }
	gap, err := searchIndexGap(ctx, m, hasDocs, hasRecs)
	require.NoError(t, err)
	assert.False(t, gap, "a 已有索引，b 不参与检索，c 没有记录")
	recs["obj_c"] = true
	gap, err = searchIndexGap(ctx, m, hasDocs, hasRecs)
	require.NoError(t, err)
	assert.True(t, gap, "c 有记录却没有索引")
}

// searchSpecTier：只有兜底检索的应用，<app>.search 在 extended 层（与 dsl.App.Tools() 一致，ADR-103）。
func TestSearchSpecTier(t *testing.T) {
	o := &dsl.Object{Spec: dsl.ObjectSpec{TitleField: "name"}}
	spec := contract.CapabilitySpec{ID: "crm.search", Tier: contract.TierCore}
	assert.Equal(t, contract.TierExtended, searchSpecTier(spec, &dsl.App{Objects: []*dsl.Object{o}}).Tier)
	o.Spec.Search = &dsl.ObjectSearch{Fields: []string{"name"}}
	assert.Equal(t, contract.TierCore, searchSpecTier(spec, &dsl.App{Objects: []*dsl.Object{o}}).Tier)
}
