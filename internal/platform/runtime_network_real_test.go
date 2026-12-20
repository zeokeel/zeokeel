package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// TestRuntimeRealSandboxNetworkRedirect 端到端验证默认 Exec 的强制出网网络接入（task-20 C 项）：
//
//	ExecRuntime（TaskID，真实 SandboxEngine）→ 每会话 NetPlan/双端口 freebind 监听 → 父进程 veth/宿主侧/nft →
//	init netlink 配置 guest 地址+默认路由 → 沙箱内 helper：
//	  1) 非 HTTP TCP（helper tcpconnect 203.0.113.9:443，忽略 HTTP_PROXY）→ veth → nft REDIRECT → 透明代理
//	     SO_ORIGINAL_DST 恢复目标 → DialContext（测试映射到本地回显）→ 双向隧道 → 聚合；
//	  2) 显式 HTTP 代理：helper httpget http://203.0.113.10:80/hello 读取注入的 HTTP_PROXY（网关:ProxyPort）→
//	     ServeTask 明文代理 → DialContext（映射到本地 HTTP 服务）→ 响应；
//	  3) HTTP_PROXY/HTTPS_PROXY 指向每会话网关:ProxyPort（测试网段 http://10.204.0.1:34000），优先于全局 proxy_url(:3128)；
//	  4) StopRuntime 释放网络监听并 flush 聚合 → DB 计数（platform.runtime.egress：两类目标各 1 次请求、字节数）。
//
// 跳过条件：testing.Short；非 root；helper 构建失败；Probe 不支持（userns/overlay/pivot_root）；无 CAP_NET_ADMIN/ip/nft
// （NetworkAvailable=false，此时默认 Exec 回退环回模式+告警，由平台 fake/真实 bridge 测试覆盖）；容器策略拒绝 veth/nft 时
// 执行失败会明确报错（不静默）。真实网络集成需要本机具备 CAP_NET_ADMIN 且允许在容器 netns 增删 veth/nft 表。
func TestRuntimeRealSandboxNetworkRedirect(t *testing.T) {
	lockHostNetwork(t) // 宿主测试网段跨进程串行（ADR-463 拆分后）
	if testing.Short() {
		t.Skip("short 模式跳过真实默认 Exec 网络接入 E2E")
	}
	if os.Geteuid() != 0 {
		t.Skip("需要 root 才能创建 user namespace/overlay 并执行真实沙箱")
	}
	ctx := context.Background()
	binDir := t.TempDir()
	helperBin := filepath.Join(binDir, "helper")
	build := exec.Command("go", "build", "-trimpath", "-o", helperBin, "../sandbox/testdata/helper")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("构建沙箱 helper 失败（需要 go 工具链与可写 GOCACHE），跳过：%v\n%s", err, out)
	}
	base := runtimeTraversableDir(t)
	shaBytes := sha256.Sum256([]byte("zeokeel-platform-net-real-rootfs-v1"))
	sha := hex.EncodeToString(shaBytes[:])
	lower := filepath.Join(base, "rootfs", sha)
	for _, d := range []string{filepath.Join(lower, "bin"), filepath.Join(lower, "etc")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	realCopyFile(t, helperBin, filepath.Join(lower, "bin", "helper"))
	realWriteFile(t, filepath.Join(lower, "lower.txt"), "lower-net-v1")
	realWriteFile(t, filepath.Join(lower, "etc", "hostname"), "lower-host")

	// 本地回显 TCP 上游 + 本地 HTTP 上游（DialContext 把恢复出的原始目标映射到它们；不依赖外网）。
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer echoLn.Close()
	echoAddr := echoLn.Addr().String()
	run.Go(ctx, "net-e2e-echo", func(ctx context.Context) error {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return nil
			}
			run.Go(ctx, "net-e2e-echo-conn", func(ctx context.Context) error {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				buf := make([]byte, 512)
				n, rerr := c.Read(buf)
				if rerr != nil && n == 0 {
					return nil
				}
				_, _ = c.Write([]byte("echo:" + string(buf[:n])))
				return nil
			}, nil)
		}
	}, nil)
	httpUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "proxy-http-ok")
	}))
	defer httpUp.Close()
	httpAddr := strings.TrimPrefix(httpUp.URL, "http://")

	uidBase := nextRuntimeUIDBase()
	settings := DefaultRuntimeSettings()
	settings.Enabled = true
	settings.UIDBounds = sandbox.UIDBounds{Min: uint32(uidBase), Max: uint32(uidBase + 9)}
	settings.RootfsDir = filepath.Join(base, "rootfs")
	settings.UsersDir = filepath.Join(base, "users")
	settings.CgroupRoot = filepath.Join(base, "cgroup")
	settings.BaseImage = sha
	settings.OwnerInstance = uuid.Must(uuid.NewV7())
	settings.EgressNetworkMode = "auto"
	useTestRuntimeNetwork(&settings)                   // 独立网段与端口池（ADR-249）：同机有试用/正式实例时不冲突
	settings.EgressProxyURL = "http://10.200.0.1:3128" // 全局兜底地址：网络可用时应被每会话网关地址覆盖

	e := newTestEnv(t)
	// 真实引擎 + 真实 EgressFlush（网络聚合记录经 ReleaseRuntimeNetwork → FlushNow → EgressFlush 落库）；
	// DialContext 仅接受预期的两个"原始目标"，映射到本地回显/HTTP 服务，其他目标一律报错（验证 SO_ORIGINAL_DST 恢复正确）。
	eng, err := NewSandboxEngine(settings, e.svc.EgressFlush, SandboxEngineOptions{
		DisableCgroup:  true,
		NetworkNameTag: "pt", // 测试隔离：平台真实用例使用 pt 标签（zeokeel-hpt0000/inet zeokeel_pt_0000），不与默认/沙箱测试对象互删
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			switch addr {
			case "203.0.113.9:443":
				return net.DialTimeout("tcp", echoAddr, 2*time.Second)
			case "203.0.113.10:80":
				return net.DialTimeout("tcp", httpAddr, 2*time.Second)
			default:
				return nil, fmt.Errorf("意外的原始目标 %q（应仅来自 SO_ORIGINAL_DST/显式 HTTP 代理）", addr)
			}
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = eng.Close(context.Background()) })
	if rep := eng.Probe(ctx); !rep.Supported {
		t.Skipf("当前环境不支持真实沙箱（userns/overlay/pivot_root/staging 挂载），跳过：%v", rep.Failed())
	}
	if ok, reason := eng.NetworkAvailable(); !ok {
		t.Skipf("宿主不具备默认 Exec 网络接入前置（root/CAP_NET_ADMIN/ip/nft），跳过真实网络 E2E（回退环回模式由 fake/真实 bridge 测试覆盖）：%s", reason)
	}
	e.svc.SetRuntimeEngine(eng)

	user := e.seedUser(t, uniq("rt-real-net"))
	task := e.seedRuntimeTask(t, user, "running")
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7()), Actor: &user})
	if err != nil {
		if ce, ok := err.(*contract.Error); ok && ce.Code == contract.CodeUnavailable {
			t.Skipf("沙箱执行链当前不可用，跳过：%v", err)
		}
		t.Fatalf("EnsureRuntime 失败: %v", err)
	}
	run := func(args ...string) *RuntimeExecResult {
		t.Helper()
		res, xerr := e.svc.ExecRuntime(ctx, RuntimeExecInput{
			UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user, Command: args, Timeout: 40 * time.Second,
		})
		require.NoError(t, xerr, "命令应成功执行（回退/执行失败应体现为错误或告警）: %v", args)
		require.NotNil(t, res)
		return res
	}

	// 1) 非 HTTP TCP，绕过 HTTP_PROXY（helper tcpconnect 不读代理 env）：仍被 nft REDIRECT 到透明代理并计数。
	res := run("/bin/helper", "tcpconnect", "203.0.113.9:443", "hello-net", "5000")
	assert.Equal(t, 0, res.ExitCode, "guest 经 veth/nft 透明代理连接应成功: stderr=%q", res.StderrHead)
	assert.Contains(t, string(res.StdoutHead), "tcp-recv: echo:hello-net")
	assert.Empty(t, res.Warnings, "网络接入成功时不应有回退告警: %v", res.Warnings)

	// 2) 显式 HTTP 代理：helper httpget 读取注入的 HTTP_PROXY（网关:ProxyPort）→ ServeTask → 上游 HTTP 服务。
	res = run("/bin/helper", "httpget", "http://203.0.113.10:80/hello")
	assert.Equal(t, 0, res.ExitCode, "guest 经 HTTP_PROXY 显式代理请求应成功: stderr=%q", res.StderrHead)
	assert.Contains(t, string(res.StdoutHead), "http-recv: proxy-http-ok")
	assert.Empty(t, res.Warnings)

	// 3) HTTP(S)_PROXY 指向每会话网关:ProxyPort（测试网段 10.204.0.1:34000），而非全局 proxy_url(:3128)。
	res = run("/bin/helper", "env", "HTTP_PROXY")
	assert.Equal(t, 0, res.ExitCode)
	assert.Contains(t, string(res.StdoutHead), "HTTP_PROXY=http://"+testRuntimeGateway+":34000")
	assert.NotContains(t, string(res.StdoutHead), ":3128", "网络可用时每会话网关地址优先于全局 proxy_url")
	res = run("/bin/helper", "env", "HTTPS_PROXY")
	assert.Contains(t, string(res.StdoutHead), "HTTPS_PROXY=http://"+testRuntimeGateway+":34000")
	res = run("/bin/helper", "env", "NO_PROXY")
	assert.Contains(t, string(res.StdoutHead), "NO_PROXY=127.0.0.1,localhost,::1")
	assert.Empty(t, res.Warnings)

	// 3.5) 不带任务的执行（连接器授权等平台自己发起的命令）同样经每会话网关出网。
	resNoTask, xerr := e.svc.ExecRuntime(ctx, RuntimeExecInput{
		UserID: user, RuntimeID: &rt.ID, Actor: &user, Command: []string{"/bin/helper", "httpget", "http://203.0.113.10:80/hello"}, Timeout: 40 * time.Second,
	})
	require.NoError(t, xerr)
	assert.Equal(t, 0, resNoTask.ExitCode, "不带任务的执行也应能经显式代理出网: stderr=%q warnings=%v", resNoTask.StderrHead, resNoTask.Warnings)

	// 4) StopRuntime：释放会话网络监听并 flush 聚合 → platform.sandbox_egress / platform.runtime.egress 计数。
	_, err = e.svc.StopRuntime(ctx, rt.ID, &user)
	require.NoError(t, err)
	assert.Empty(t, eng.ListRuntimeNetworkIDs(), "StopRuntime 应释放会话网络监听/规划")
	// teardown 无残留：每次 Exec 结束已删除宿主 veth 与 nft 表（引擎测试标签 pt；槽 0：zeokeel-hpt0000 / inet zeokeel_pt_0000）。
	if out, ierr := exec.Command("ip", "link", "show", "zeokeel-hpt0000").CombinedOutput(); ierr == nil {
		t.Errorf("Exec 结束后不应残留宿主 veth: %s", out)
	}
	if out, nerr := exec.Command("nft", "list", "table", "inet", "zeokeel_pt_0000").CombinedOutput(); nerr == nil {
		t.Errorf("Exec 结束后不应残留 nft 表: %s", out)
	}

	// 4.5) 安全复核：ReapRuntimeNetworks 清理崩溃残留的孤儿 veth/nft（本实例标签 pt），不误删其它标签（nt）对象。
	runner := &sandbox.ExecNetRunner{Timeout: 10 * time.Second}
	mkOrphan := func(veth, table string) {
		t.Helper()
		// veth 形如 zeokeel-hpt00f1：对端 = zeokeel-gpt00f1（把 zeokeel- 后的 h 换成 g）。
		peer := veth[:len("zeokeel-")] + "g" + veth[len("zeokeel-")+1:]
		if err := runner.Run(ctx, sandbox.NetCommand{Name: "ip", Args: []string{"link", "add", veth, "type", "veth", "peer", "name", peer}, Desc: "创建孤儿 veth"}); err != nil {
			t.Fatalf("创建孤儿 veth %s 失败: %v", veth, err)
		}
		if err := runner.Run(ctx, sandbox.NetCommand{Name: "nft", Args: []string{"add", "table", "inet", table}, Desc: "创建孤儿 nft 表"}); err != nil {
			t.Fatalf("创建孤儿 nft 表 %s 失败: %v", table, err)
		}
	}
	delOrphan := func(veth, table string) {
		_ = runner.Run(context.Background(), sandbox.NetCommand{Name: "ip", Args: []string{"link", "del", veth}, Desc: "清理测试孤儿 veth"})
		_ = runner.Run(context.Background(), sandbox.NetCommand{Name: "nft", Args: []string{"delete", "table", "inet", table}, Desc: "清理测试孤儿 nft 表"})
	}
	ptOrphanVeth, ptOrphanTable := "zeokeel-hpt00f1", "zeokeel_pt_00f1"
	ntOrphanVeth, ntOrphanTable := "zeokeel-hnt00f1", "zeokeel_nt_00f1"
	t.Cleanup(func() {
		delOrphan(ptOrphanVeth, ptOrphanTable)
		delOrphan(ntOrphanVeth, ntOrphanTable)
	})
	delOrphan(ptOrphanVeth, ptOrphanTable)
	delOrphan(ntOrphanVeth, ntOrphanTable)
	mkOrphan(ptOrphanVeth, ptOrphanTable)
	mkOrphan(ntOrphanVeth, ntOrphanTable)
	reaped, rerr := e.svc.ReapRuntimeNetworks(ctx)
	require.NoError(t, rerr, "ReapRuntimeNetworks 应成功清理本实例孤儿网络对象")
	assert.Equal(t, 0, reaped, "已 Stop 的运行时网络已释放；Reap 仅清理孤儿对象")
	stateOut, _ := runner.Output(ctx, sandbox.NetCommand{Name: "ip", Args: []string{"-o", "link", "show", "type", "veth"}})
	if strings.Contains(stateOut, ptOrphanVeth) {
		t.Errorf("Reap 后本实例孤儿 veth 应被清理（pt 标签）:\n%s", stateOut)
	}
	tableOut, _ := runner.Output(ctx, sandbox.NetCommand{Name: "nft", Args: []string{"list", "tables"}})
	if strings.Contains(tableOut, "table inet "+ptOrphanTable) {
		t.Errorf("Reap 后本实例孤儿 nft 表应被清理（pt 标签）:\n%s", tableOut)
	}
	if !strings.Contains(stateOut, ntOrphanVeth) {
		t.Errorf("Reap（pt 标签）不应误删其它标签 nt 的 veth:\n%s", stateOut)
	}
	if !strings.Contains(tableOut, "table inet "+ntOrphanTable) {
		t.Errorf("Reap（pt 标签）不应误删其它标签 nt 的 nft 表:\n%s", tableOut)
	}
	// 其它标签对象由测试自身按精确名清理并断言无残留。
	delOrphan(ntOrphanVeth, ntOrphanTable)
	stateOut, _ = runner.Output(ctx, sandbox.NetCommand{Name: "ip", Args: []string{"-o", "link", "show", "type", "veth"}})
	tableOut, _ = runner.Output(ctx, sandbox.NetCommand{Name: "nft", Args: []string{"list", "tables"}})
	if strings.Contains(stateOut, ntOrphanVeth) || strings.Contains(tableOut, "table inet "+ntOrphanTable) {
		t.Errorf("测试清理后不应残留 nt 孤儿对象")
	}
	resE, err := e.invokeSpec(t, e.svc.runtimeSpecs(), e.admin, "platform.runtime.egress", map[string]any{"taskId": task.String()})
	require.NoError(t, err)
	got := decodeResult[runtimeEgressResp](t, resE)
	assert.Len(t, got.Items, 2, "仅应有两类目标（无意外目标被拨号/记录）: %+v", got.Items)
	seenTCP, seenHTTP := false, false
	for _, it := range got.Items {
		assert.Equal(t, task.String(), it.TaskID)
		assert.Equal(t, user.String(), it.UserID)
		switch fmt.Sprintf("%s:%d", it.Host, it.Port) {
		case "203.0.113.9:443":
			seenTCP = true
			assert.GreaterOrEqual(t, it.RequestCount, int64(1))
			assert.GreaterOrEqual(t, it.BytesOut, int64(len("hello-net")))
			assert.GreaterOrEqual(t, it.BytesIn, int64(len("echo:hello-net")))
		case "203.0.113.10:80":
			seenHTTP = true
			assert.GreaterOrEqual(t, it.RequestCount, int64(1))
			assert.GreaterOrEqual(t, it.BytesIn, int64(len("proxy-http-ok")))
		default:
			t.Errorf("出现意外的出网聚合目标: %+v", it)
		}
	}
	assert.True(t, seenTCP, "透明重定向流量应按 SO_ORIGINAL_DST 恢复的原始目标 203.0.113.9:443 计数: %+v", got.Items)
	assert.True(t, seenHTTP, "显式 HTTP 代理流量应按目标 203.0.113.10:80 计数: %+v", got.Items)
}
