package main

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/dsl/templates"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/search"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 企业分词词典与业务词（第 13.2.1 节、ADR-057）。

func testDictSegmenter(t *testing.T) *search.Segmenter {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	seg, err := search.NewSegmenter(filepath.Join(filepath.Dir(file), "..", "..", "dict", "dict.txt"))
	require.NoError(t, err)
	return seg
}

func templateApp(t *testing.T, name string) *dsl.App {
	t.Helper()
	src, err := templates.Source(name)
	require.NoError(t, err)
	src, _, ds := dsl.AssignIDs(src)
	require.False(t, ds.HasErrors(), ds.Error())
	r := dsl.ValidateSource(src, dsl.Options{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll})
	require.NotNil(t, r.App, r.Diagnostics.Error())
	return r.App
}

func TestBusinessWords(t *testing.T) {
	words := businessWords(templateApp(t, "crm"))
	for _, w := range []string{"客户", "客户名称", "信息技术", "政府与公共事业", "商机"} {
		assert.Contains(t, words, w)
	}
	for _, w := range words {
		assert.True(t, search.ValidCustomWord(w), w)
		assert.NotContains(t, w, " ", "含空白的显示名不作为词")
		assert.True(t, hasHan(w), "只取含汉字的显示名：%q", w)
	}
	assert.NotContains(t, words, "A 重点客户")
	assert.True(t, slices.IsSorted(words))
	assert.Empty(t, businessWords(nil))
}

func TestDictStateApply(t *testing.T) {
	d := newDictState(testDictSegmenter(t))
	if slices.Contains(d.seg.QueryTokens("智链云平台"), "智链云") {
		t.Skip("词典中已有该词")
	}
	assert.True(t, d.setApp("crm", []string{"智链云商机"}), "首次加入业务词")
	assert.False(t, d.setApp("crm", []string{"智链云商机"}), "业务词不变")
	d.setCustom([]string{"智链云"})
	require.NoError(t, d.apply())
	assert.Equal(t, []string{"智链云", "智链云商机"}, d.seg.Words())
	assert.True(t, d.takeGrown("crm"))
	assert.False(t, d.takeGrown("crm"), "取走后清除")

	assert.True(t, d.setApp("crm", []string{"智链云商机", "华东大区"}), "业务词增加")
	assert.False(t, d.setApp("crm", []string{"华东大区"}), "只减少不算增加")
	d.removeApp("crm")
	d.setCustom(nil)
	require.NoError(t, d.apply())
	assert.Empty(t, d.seg.Words())
	d.clearGrown()
	assert.False(t, d.takeGrown("crm"))
}

// search.custom_words 修改后经 settings_changed 在各实例重新加载（第 13.2.1 节、第 15.1.2 节）。
func TestSettingsChanged_CustomWords(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	rt, err := pgxpool.New(ctx, d.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close()
	w := &wiring{pools: &store.Pools{Runtime: rt}}
	w.dict = newDictState(testDictSegmenter(t))
	if slices.Contains(w.dict.seg.QueryTokens("智链云平台"), "智链云") {
		t.Skip("词典中已有该词")
	}
	const upsert = `INSERT INTO platform.setting (key, value, updated_at) VALUES ($1, $2::jsonb, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`
	superExec(t, d, upsert, platform.SettingSearchCustomWords, `["智链云"]`)
	defer superExec(t, d, `DELETE FROM platform.setting WHERE key = $1`, platform.SettingSearchCustomWords)

	w.settingsChanged(ctx, "ratelimit.read_rps")
	assert.Empty(t, w.dict.seg.Words(), "与词典无关的键不重新读取")
	w.settingsChanged(ctx, platform.SettingSearchCustomWords)
	assert.Equal(t, []string{"智链云"}, w.dict.seg.Words())
	assert.Equal(t, []string{"智链云", "的", "合同"}, w.dict.seg.QueryTokens("智链云的合同"))

	superExec(t, d, `DELETE FROM platform.setting WHERE key = $1`, platform.SettingSearchCustomWords)
	w.settingsChanged(ctx, "") // 重连后全部重新读取
	assert.Empty(t, w.dict.seg.Words(), "设置删除后移除企业词")
}

// 发布使应用的业务词增加时为该应用入队检索重建；业务词不变时不入队（第 13.2.1 节）。
func TestDictPublishedEnqueuesReindex(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	rt, err := pgxpool.New(ctx, d.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close()
	w := &wiring{pools: &store.Pools{Runtime: rt}}
	w.dict = newDictState(testDictSegmenter(t))
	const app = "dictpub"
	jobs := func() int {
		return superQuery[int](t, d, `SELECT count(*) FROM platform.job WHERE kind = $1 AND app_key = $2`, platform.SearchReindexJobKind, app)
	}
	defer superExec(t, d, `DELETE FROM platform.job WHERE kind = $1 AND app_key = $2`, platform.SearchReindexJobKind, app)

	w.dict.setApp(app, []string{"智链云商机"})
	w.dictAppChanged(ctx, app, false) // 快照加载（非发布）：只更新分词器（后台）
	w.dict.wait()
	assert.Equal(t, 0, jobs())
	assert.Contains(t, w.dict.seg.Words(), "智链云商机")

	w.dict.setApp(app, []string{"智链云商机", "智链云线索"})
	w.dictAppChanged(ctx, app, true)
	assert.Equal(t, 1, jobs(), "发布增加了业务词")
	w.dict.setApp(app, []string{"智链云商机", "智链云线索"})
	w.dictAppChanged(ctx, app, true)
	assert.Equal(t, 1, jobs(), "业务词不变：不再入队")
}

// 分词器重建约 1 秒：快照加载 / 发布时在后台进行，不阻塞事件分发（否则其后的测试环境、其他应用的能力注册被推迟）；
// 重建期间的再次变化合并为完成后再重建一次，最终使用最新词集。
func TestDictAppChangedAppliesInBackground(t *testing.T) {
	d := newDictState(testDictSegmenter(t))
	release := make(chan struct{})
	var mu sync.Mutex
	var applied [][]string
	d.setWords = func(words []string) error {
		<-release
		mu.Lock()
		defer mu.Unlock()
		applied = append(applied, slices.Sorted(slices.Values(words)))
		return nil
	}
	w := &wiring{dict: d}
	ctx := context.Background()

	d.setApp("crm", []string{"智链云商机"})
	returned := make(chan struct{})
	run.Go(ctx, "dictAppChanged", func(ctx context.Context) error {
		w.dictAppChanged(ctx, "crm", false)
		d.setApp("crm", []string{"智链云商机", "华东大区"})
		w.dictAppChanged(ctx, "crm", false) // 重建进行中：合并
		w.dictAppChanged(ctx, "crm", false)
		close(returned)
		return nil
	}, nil)
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("dictAppChanged 等待分词器重建，阻塞了事件分发")
	}
	close(release)
	d.wait()
	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, applied)
	assert.LessOrEqual(t, len(applied), 2, "重建期间的多次变化合并")
	assert.Equal(t, []string{"华东大区", "智链云商机"}, applied[len(applied)-1], "最终使用最新词集")
}
