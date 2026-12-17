package platform

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

func TestRuntimeStateTransitions(t *testing.T) {
	t.Parallel()
	allowed := [][2]RuntimeState{
		{RuntimeStateAbsent, RuntimeStateCreating}, {RuntimeStateCreating, RuntimeStateRunning},
		{RuntimeStateCreating, RuntimeStateFailed}, {RuntimeStateCreating, RuntimeStateStopped},
		{RuntimeStateRunning, RuntimeStateStopped}, {RuntimeStateRunning, RuntimeStateResetting},
		{RuntimeStateRunning, RuntimeStateFailed}, {RuntimeStateResetting, RuntimeStateRunning},
		{RuntimeStateResetting, RuntimeStateFailed}, {RuntimeStateStopped, RuntimeStateResetting},
		{RuntimeStateFailed, RuntimeStateResetting}, {RuntimeStateStopped, RuntimeStateStopped}, // 同态幂等
	}
	for _, p := range allowed {
		if !runtimeCanTransition(p[0], p[1]) {
			t.Errorf("%s → %s 应为合法迁移", p[0], p[1])
		}
	}
	forbidden := [][2]RuntimeState{
		{RuntimeStateRunning, RuntimeStateCreating}, {RuntimeStateStopped, RuntimeStateRunning},
		{RuntimeStateFailed, RuntimeStateRunning}, {RuntimeStateAbsent, RuntimeStateRunning},
		{RuntimeStateCreating, RuntimeStateResetting},
	}
	for _, p := range forbidden {
		if runtimeCanTransition(p[0], p[1]) {
			t.Errorf("%s → %s 应为非法迁移", p[0], p[1])
		}
	}
	for _, s := range []RuntimeState{RuntimeStateAbsent, RuntimeStateCreating, RuntimeStateRunning, RuntimeStateStopped, RuntimeStateResetting, RuntimeStateFailed} {
		if !s.Valid() {
			t.Errorf("%s 应为合法状态", s)
		}
	}
	if RuntimeState("bogus").Valid() {
		t.Error("bogus 不应为合法状态")
	}
	if !RuntimeStateRunning.active() || !RuntimeStateCreating.active() || !RuntimeStateResetting.active() {
		t.Error("creating/running/resetting 应为占用 uid 的活跃状态")
	}
	for _, s := range []RuntimeState{RuntimeStateStopped, RuntimeStateFailed, RuntimeStateAbsent} {
		if s.active() {
			t.Errorf("%s 不应为活跃状态", s)
		}
		if !s.terminal() {
			t.Errorf("%s 应为终态", s)
		}
	}
}

func TestAllocateRuntimeUID(t *testing.T) {
	t.Parallel()
	b := sandbox.UIDBounds{Min: 100, Max: 103}
	// 顺序分配
	u, ok := allocateRuntimeUID(b, map[uint32]bool{}, nil)
	if !ok || u != 100 {
		t.Fatalf("空池应分配 100，实际 %d ok=%v", u, ok)
	}
	// 跳过已占用
	u, ok = allocateRuntimeUID(b, map[uint32]bool{100: true, 101: true}, nil)
	if !ok || u != 102 {
		t.Fatalf("应跳过占用分配 102，实际 %d ok=%v", u, ok)
	}
	// 重置：排除旧 uid（优先换新 uid）
	u, ok = allocateRuntimeUID(b, map[uint32]bool{100: true}, map[uint32]bool{101: true})
	if !ok || u != 102 {
		t.Fatalf("重置应排除旧 uid 101 分配 102，实际 %d ok=%v", u, ok)
	}
	// 重置：区间内只有旧 uid 空闲时回退复用旧 uid
	u, ok = allocateRuntimeUID(sandbox.UIDBounds{Min: 100, Max: 101}, map[uint32]bool{100: true}, map[uint32]bool{101: true})
	if !ok || u != 101 {
		t.Fatalf("无其他空闲 uid 时应复用旧 uid 101，实际 %d ok=%v", u, ok)
	}
	// 耗尽
	if _, ok := allocateRuntimeUID(sandbox.UIDBounds{Min: 100, Max: 101}, map[uint32]bool{100: true, 101: true}, nil); ok {
		t.Fatal("池满应返回 false")
	}
	// 单点区间
	if u, ok := allocateRuntimeUID(sandbox.UIDBounds{Min: 7, Max: 7}, nil, nil); !ok || u != 7 {
		t.Fatalf("单点区间应分配 7，实际 %d ok=%v", u, ok)
	}
}

func TestResolveRuntimeBaseImage(t *testing.T) {
	t.Parallel()
	sha := runtimeFakeBaseImage
	dir := t.TempDir()
	st := DefaultRuntimeSettings()
	st.RootfsDir = dir
	if _, err := resolveRuntimeBaseImage(st, ""); err == nil {
		t.Fatal("空 rootfs_dir 应报错（未找到基础镜像）")
	}
	if err := os.MkdirAll(filepath.Join(dir, sha), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := resolveRuntimeBaseImage(st, "")
	if err != nil || got != sha {
		t.Fatalf("应自动发现唯一基础镜像，实际 %q err=%v", got, err)
	}
	// 显式给出优先
	other := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	got, err = resolveRuntimeBaseImage(st, other)
	if err != nil || got != other {
		t.Fatalf("显式 baseImage 应优先，实际 %q err=%v", got, err)
	}
	if _, err := resolveRuntimeBaseImage(st, "sha256:"+sha); err == nil {
		t.Fatal("非法 baseImage 应报错")
	}
	// 多个基础镜像且未显式指定 → 报错（要求 runtime.base_image）
	if err := os.MkdirAll(filepath.Join(dir, other), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveRuntimeBaseImage(st, ""); err == nil {
		t.Fatal("多个基础镜像且未指定应报错")
	}
	// settings.BaseImage 优先于自动发现
	st.BaseImage = other
	if got, err := resolveRuntimeBaseImage(st, ""); err != nil || got != other {
		t.Fatalf("settings.BaseImage 应优先，实际 %q err=%v", got, err)
	}
}

func TestRuntimeCursorCodec(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 9, 0, 0, 123456789, time.UTC)
	id := uuid.MustParse(exRuntimeRunning)
	c := encodeRuntimeCursor(at, id)
	gotAt, gotID, err := decodeRuntimeCursor(c)
	if err != nil || !gotAt.Equal(at) || gotID != id {
		t.Fatalf("运行时游标编解码不一致: at=%v id=%v err=%v", gotAt, gotID, err)
	}
	if _, _, err := decodeRuntimeCursor("not-base64"); err == nil {
		t.Fatal("非法运行时游标应报错")
	}
	ec := encodeRuntimeEgressCursor(runtimeEgressCursor{At: at, TaskID: id, Host: "api.example.com", Port: 443})
	dec, err := decodeRuntimeEgressCursor(ec)
	if err != nil || !dec.At.Equal(at) || dec.TaskID != id || dec.Host != "api.example.com" || dec.Port != 443 {
		t.Fatalf("出网游标编解码不一致: %+v err=%v", dec, err)
	}
	if _, err := decodeRuntimeEgressCursor(encodeRuntimeEgressCursor(runtimeEgressCursor{})); err == nil {
		t.Fatal("空出网游标应报错")
	}
}

func TestRuntimeHelpers(t *testing.T) {
	t.Parallel()
	// 命令摘要截断且不含环境变量
	long := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		long = append(long, string(make([]byte, 1024)))
	}
	s := summarizeRuntimeCommand(append([]string{"bash", "-c"}, string(make([]byte, 3000))))
	if len(s) > 2100 || s == "" {
		t.Fatalf("命令摘要应截断到约 2048 字节，实际 %d", len(s))
	}
	if got := summarizeRuntimeCommand(nil); got != "" {
		t.Fatalf("空命令摘要应为空: %q", got)
	}
	// UTF-8 边界截断不产生非法编码
	u := truncateRuntimeText("你好世界", 4)
	if u != "你…" {
		t.Fatalf("UTF-8 截断异常: %q", u)
	}
	// 事件 detail 序列化
	if b, err := jsonOrNil(map[string]any{"a": 1}); err != nil || len(b) == 0 {
		t.Fatalf("jsonOrNil 异常: %s %v", b, err)
	}
	if b, err := jsonOrNil(nil); err != nil || b != nil {
		t.Fatalf("nil detail 应返回 nil: %v %v", b, err)
	}
	// 设置默认/校验
	st := RuntimeSettings{}.Normalize()
	if st.UIDBounds != sandbox.DefaultUIDBounds() || st.RootfsDir == "" || st.EgressRetentionDays != 180 || st.SessionTTL != RuntimeSessionTTL {
		t.Fatalf("RuntimeSettings.Normalize 异常: %+v", st)
	}
	if err := st.Validate(); err != nil {
		t.Fatalf("默认设置应通过校验: %v", err)
	}
	bad := st
	bad.EgressMode = "direct"
	if err := bad.Validate(); err == nil {
		t.Fatal("egress mode 非 proxy 应校验失败")
	}
	bad = st
	bad.UIDBounds = sandbox.UIDBounds{Min: 5, Max: 1}
	if err := bad.Validate(); err == nil {
		t.Fatal("非法 uid 区间应校验失败")
	}
}

func TestRuntimeFakeEngineIsRuntimeEgress(t *testing.T) {
	t.Parallel()
	var eng RuntimeEngine = newRuntimeFakeEngine()
	if _, ok := eng.(RuntimeEgress); !ok {
		t.Fatal("fake 引擎应实现 RuntimeEgress（用于出网测试）")
	}
	var noEgress RuntimeEngine = &fakeNoEgressEngine{eng: newRuntimeFakeEngine()}
	if _, ok := noEgress.(RuntimeEgress); ok {
		t.Fatal("fakeNoEgressEngine 不应实现 RuntimeEgress")
	}
}
