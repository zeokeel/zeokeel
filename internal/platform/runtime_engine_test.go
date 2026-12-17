package platform

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// TestSandboxEngineEgressProxy 验证真实 SandboxEngine 的出网接线：每任务分配环回监听端口、经代理转发明文 HTTP、
// 按 (task,host,port) 聚合、StopTaskProxy 时 FlushNow 触发回调落库（平台侧 EgressFlush 再由
// TestRuntimeEgressFlushMappingAndPurge 覆盖写入 DB）。不需要 root/userns/rootfs：代理路径不进入沙箱执行。
func TestSandboxEngineEgressProxy(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	settings := DefaultRuntimeSettings()
	settings.Enabled = true
	settings.RootfsDir = filepath.Join(base, "rootfs")
	settings.UsersDir = filepath.Join(base, "users")
	settings.CgroupRoot = filepath.Join(base, "cgroup")
	settings.BaseImage = runtimeFakeBaseImage
	useTestRuntimeNetwork(&settings) // 独立网段与端口池（ADR-249）
	settings.OwnerInstance = uuid.Must(uuid.NewV7())
	settings.EgressFlushInterval = 50 * time.Millisecond

	var mu sync.Mutex
	var flushed []sandbox.EgressRecord
	flush := func(ctx context.Context, recs []sandbox.EgressRecord) error {
		mu.Lock()
		defer mu.Unlock()
		flushed = append(flushed, recs...)
		return nil
	}
	eng, err := NewSandboxEngine(settings, flush, SandboxEngineOptions{DisableCgroup: true, ListenAddr: "127.0.0.1:0", EgressDenyPolicy: &sandbox.EgressDenyPolicy{}})
	require.NoError(t, err)
	require.NoError(t, eng.Start(ctx))
	t.Cleanup(func() { _ = eng.Close(context.Background()) })

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello-egress")
	}))
	defer upstream.Close()
	u, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	upHost, upPort, err := splitHostPort(u.Host)
	require.NoError(t, err)

	taskID := uuid.Must(uuid.NewV7())
	ep, err := eng.StartTaskProxy(ctx, taskID)
	require.NoError(t, err)
	assert.Equal(t, taskID, ep.TaskID)
	assert.Greater(t, ep.Port, 0)
	assert.Equal(t, "http://127.0.0.1:"+itoa(ep.Port), ep.ProxyURL)
	// 幂等：同一任务重复 Start 返回同一端口（不重复监听）。
	ep2, err := eng.StartTaskProxy(ctx, taskID)
	require.NoError(t, err)
	assert.Equal(t, ep.Port, ep2.Port)

	proxyURL, err := url.Parse(ep.ProxyURL)
	require.NoError(t, err)
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
		Timeout:   10 * time.Second,
	}
	for i := 0; i < 2; i++ {
		resp, err := client.Get(upstream.URL + "/data?x=1")
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		assert.Equal(t, 200, resp.StatusCode)
		assert.Equal(t, "hello-egress", string(body))
	}
	client.CloseIdleConnections()

	// 终态：StopTaskProxy 停止监听并 FlushNow，回调应收到该任务按 (host,port) 聚合的记录。
	require.NoError(t, eng.StopTaskProxy(ctx, taskID))
	mu.Lock()
	recs := append([]sandbox.EgressRecord(nil), flushed...)
	mu.Unlock()
	var taskRecs []sandbox.EgressRecord
	for _, r := range recs {
		if r.TaskID == taskID.String() {
			taskRecs = append(taskRecs, r)
		}
	}
	require.NotEmpty(t, taskRecs, "StopTaskProxy 应强制 flush 聚合记录")
	found := false
	for _, r := range taskRecs {
		if r.Host == upHost && r.Port == upPort {
			found = true
			assert.GreaterOrEqual(t, r.RequestCount, int64(1))
			assert.GreaterOrEqual(t, r.BytesOut, int64(1))
			assert.GreaterOrEqual(t, r.BytesIn, int64(len("hello-egress")))
			assert.False(t, r.FirstAt.IsZero())
			assert.False(t, r.LastAt.IsZero())
		}
	}
	assert.True(t, found, "应记录 %s:%d 的聚合流量，实际 %+v", upHost, upPort, taskRecs)
	// 停止后再 Stop 幂等（不报错）；再次 Start 会分配新端口（旧监听已关闭）。
	require.NoError(t, eng.StopTaskProxy(ctx, taskID))
	ep3, err := eng.StartTaskProxy(ctx, taskID)
	require.NoError(t, err)
	assert.NotEqual(t, ep.Port, ep3.Port, "停止后重新启动应分配新端口")
	require.NoError(t, eng.StopTaskProxy(ctx, taskID))

	// 参数校验。
	_, err = eng.StartTaskProxy(ctx, uuid.Nil)
	require.Error(t, err)

	// 关闭后不可再分配代理。
	require.NoError(t, eng.Close(ctx))
	_, err = eng.StartTaskProxy(ctx, uuid.Must(uuid.NewV7()))
	require.Error(t, err)
}

// TestSandboxEnginePathUsage 验证 PathUsage 的字节统计（普通文件递归求和、不跟随符号链接、不存在返回 exists=false）。
func TestSandboxEnginePathUsage(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	settings := DefaultRuntimeSettings()
	settings.RootfsDir = filepath.Join(base, "rootfs")
	settings.UsersDir = filepath.Join(base, "users")
	settings.CgroupRoot = filepath.Join(base, "cgroup")
	settings.BaseImage = runtimeFakeBaseImage
	useTestRuntimeNetwork(&settings) // 独立网段与端口池（ADR-249）
	eng, err := NewSandboxEngine(settings, nil, SandboxEngineOptions{DisableCgroup: true})
	require.NoError(t, err)
	defer func() { _ = eng.Close(context.Background()) }()

	dir := filepath.Join(base, "sess")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "nested"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.bin"), []byte("12345"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "nested", "b.bin"), []byte("1234567890"), 0o644))
	// 符号链接不计入其目标大小（不跟随）。
	require.NoError(t, os.Symlink("/etc/hostname", filepath.Join(dir, "link")))
	n, exists, err := eng.PathUsage(ctx, dir)
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, int64(15), n, "只统计普通文件：5 + 10")

	// 单个普通文件。
	n, exists, err = eng.PathUsage(ctx, filepath.Join(dir, "a.bin"))
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, int64(5), n)

	// 不存在路径：exists=false 且不报错（GC 据此判断是否计数）。
	n, exists, err = eng.PathUsage(ctx, filepath.Join(base, "missing"))
	require.NoError(t, err)
	assert.False(t, exists)
	assert.Equal(t, int64(0), n)

	// 空路径报错。
	_, _, err = eng.PathUsage(ctx, "")
	require.Error(t, err)
}

func splitHostPort(hostport string) (string, int, error) {
	u, err := url.Parse("http://" + hostport)
	if err != nil {
		return "", 0, err
	}
	port := 0
	for i := len(u.Host) - 1; i >= 0; i-- {
		if u.Host[i] == ':' {
			for _, c := range u.Host[i+1:] {
				port = port*10 + int(c-'0')
			}
			return u.Hostname(), port, nil
		}
	}
	return u.Hostname(), 0, nil
}

// TestRuntimeEgressEndToEndProxyToDB 端到端验证出网链路：真实 SandboxEngine.EgressProxy（每任务端口）→
// 任务代理 HTTP 转发 → FlushTaskEgress/StopTaskEgress 强制 flush → 平台 EgressFlush 写 platform.sandbox_egress →
// platform.runtime.egress 能力聚合读取（按 task/host/port 求和）。不需要 root/userns/rootfs（不进入沙箱执行）。
func TestRuntimeEgressEndToEndProxyToDB(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	base := t.TempDir()
	settings := DefaultRuntimeSettings()
	settings.Enabled = true
	settings.RootfsDir = filepath.Join(base, "rootfs")
	settings.UsersDir = filepath.Join(base, "users")
	settings.CgroupRoot = filepath.Join(base, "cgroup")
	settings.BaseImage = runtimeFakeBaseImage
	useTestRuntimeNetwork(&settings) // 独立网段与端口池（ADR-249）
	settings.OwnerInstance = uuid.Must(uuid.NewV7())
	eng, err := NewSandboxEngine(settings, e.svc.EgressFlush, SandboxEngineOptions{DisableCgroup: true, ListenAddr: "127.0.0.1:0", EgressDenyPolicy: &sandbox.EgressDenyPolicy{}})
	require.NoError(t, err)
	e.svc.SetRuntimeEngine(eng)
	require.NoError(t, eng.Start(ctx))
	t.Cleanup(func() { _ = eng.Close(context.Background()) })

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "egress-e2e-body")
	}))
	defer upstream.Close()
	u, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	upHost, upPort, err := splitHostPort(u.Host)
	require.NoError(t, err)

	user := e.seedUser(t, uniq("rt-eg-e2e"))
	task := e.seedRuntimeTask(t, user, "running")
	ep, err := e.svc.StartTaskEgress(ctx, task)
	require.NoError(t, err)
	assert.Equal(t, user, ep.UserID)
	require.NotEmpty(t, ep.ProxyURL)

	proxyURL, err := url.Parse(ep.ProxyURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}, Timeout: 10 * time.Second}
	get := func() {
		resp, err := client.Get(upstream.URL + "/e2e?x=1")
		require.NoError(t, err)
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		assert.Equal(t, 200, resp.StatusCode)
		assert.Equal(t, "egress-e2e-body", string(b))
	}
	get()
	// 中途强制 flush（不停止监听）：写一行 sandbox_egress。
	require.NoError(t, e.svc.FlushTaskEgress(ctx, task))
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1`, task), "FlushTaskEgress 应把聚合记录落库")
	get()
	// 任务终态 StopTaskEgress：停止监听并强制 flush（FlushNow），再写一行；读取时按 (task,host,port) 求和。
	require.NoError(t, e.svc.StopTaskEgress(ctx, task))
	client.CloseIdleConnections()
	assert.Equal(t, 2, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1`, task), "终态 FlushNow 应把剩余聚合记录落库")

	res, err := e.invokeSpec(t, e.svc.runtimeSpecs(), e.admin, "platform.runtime.egress", map[string]any{"taskId": task.String()})
	require.NoError(t, err)
	got := decodeResult[runtimeEgressResp](t, res)
	require.Len(t, got.Items, 1, "同一 (task,host,port) 的两行应聚合为一项")
	it := got.Items[0]
	assert.Equal(t, task.String(), it.TaskID)
	assert.Equal(t, user.String(), it.UserID)
	assert.Equal(t, upHost, it.Host)
	assert.Equal(t, upPort, it.Port)
	assert.GreaterOrEqual(t, it.RequestCount, int64(2))
	assert.GreaterOrEqual(t, it.BytesIn, int64(len("egress-e2e-body")*2))
	assert.GreaterOrEqual(t, it.BytesOut, int64(1))
	_, perr := time.Parse(time.RFC3339, it.FirstAt)
	assert.NoError(t, perr)
	_, perr = time.Parse(time.RFC3339, it.LastAt)
	assert.NoError(t, perr)
	// 再 Stop 一次幂等（任务终态后重复调用不应报错/不应再产生记录）。
	require.NoError(t, e.svc.StopTaskEgress(ctx, task))
	assert.Equal(t, 2, e.count(t, `SELECT count(*) FROM platform.sandbox_egress WHERE task_id = $1`, task))
}
