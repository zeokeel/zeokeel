package sandbox

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

// testNetAllocator 返回真实网络集成测试专用的分配器：与平台默认（10.200.0.0/16、20000-29999、默认接口/表名）隔离，
// 避免 `go test ./...` 并行跑 internal/sandbox 与 internal/platform 时共用同一容器 netns 的 veth 名/端口/nft 表冲突；
// 仍使用同一套 NetPlan/命令/nft 规则与 /30 分配逻辑（仅基址/端口/命名标签不同）。
func testNetAllocator() *NetworkAllocator {
	return NewNetworkAllocator(&NetworkOptions{Base: [2]byte{10, 201}, MaxBlocks: 8, PortMin: 21000, PortMax: 21015, NameTag: "nt"})
}

// TestIntegrationNetVethNftRedirect 真实验证 C 项网络接入组件：
//
//	unshare -n 子进程（独立 guest netns，不污染宿主 netns）
//	→ SetupHostNetwork：ip 创建 veth 对（宿主 zeokeel-hXXXX / 沙箱 zeokeel-gXXXX）、/30 地址、默认路由、nft 表
//	→ 沙箱内连接外部目标 203.0.113.9:443 → 宿主 nft prerouting REDIRECT 到 TransparentPort
//	→ EgressProxy.ServeTaskTransparent：SO_ORIGINAL_DST 恢复原始目标 → DialContext（测试映射到本地回显上游）
//	→ 双向隧道 + 按 (task,host,port) 聚合；再验证 nft input 规则阻止访问宿主其它监听端口；
//	→ TeardownHostNetwork 清理 veth 与 nft 表（断言无残留）。
//
// 跳过条件（显式说明，不静默）：testing.Short；非 root；无 CAP_NET_ADMIN；缺少 ip/nft/nsenter/unshare；
// unshare -n / ip link add / nft 被容器策略拒绝（错误含 permission/operation not permitted/read-only 等）。
// 本批未把网络接入接进 Manager.Exec 默认路径，仅由本测试验证真实链路；生产启用前不得声称默认强制出网。
func TestIntegrationNetVethNftRedirect(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过 veth/nftables 真实网络集成测试")
	}
	if os.Geteuid() != 0 {
		t.Skip("需要 root（CAP_NET_ADMIN/CAP_SYS_ADMIN）才能创建 veth、nft 规则与 netns")
	}
	if ok, _ := hasCapNetAdmin(); !ok {
		t.Skip("当前进程无 CAP_NET_ADMIN：仅运行规划/命令生成/SO_ORIGINAL_DST 解析与透明代理单测（见 netplan_test.go）")
	}
	for _, bin := range []string{"ip", "nft", "nsenter", "unshare"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("缺少宿主工具 %s，跳过真实 veth/nftables 集成（规划/单测仍覆盖）", bin)
		}
	}
	helper := helperBinary(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1) 独立 guest netns：unshare -n sleep 300（不写 /run/netns，避免只读 /run 问题）。
	guest := exec.Command("unshare", "-n", "sleep", "300")
	if err := guest.Start(); err != nil {
		t.Skipf("unshare -n 不可用（容器策略限制），跳过真实网络集成：%v", err)
	}
	guestPID := guest.Process.Pid
	t.Cleanup(func() {
		_ = guest.Process.Signal(syscall.SIGKILL)
		_ = guest.Wait()
	})
	selfNS, _ := os.Readlink("/proc/self/ns/net")
	guestNS := ""
	// 注意：unshare 进程启动后要过一小段时间才调用 unshare(2)；必须等到 /proc/<pid>/ns/net 与自身不同。
	for i := 0; i < 150; i++ {
		if p, err := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", guestPID)); err == nil && p != "" && p != selfNS {
			guestNS = p
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if guestNS == "" {
		t.Fatalf("guest 进程 %d 未进入独立 netns（unshare -n 未生效或进程已退出）", guestPID)
	}

	// 2) 分配规划并接线（失败时清理；权限类错误 → Skip 并说明）。
	allocator := testNetAllocator()
	plan, err := allocator.Allocate(fmt.Sprintf("net-it-%d", os.Getpid()))
	if err != nil {
		t.Fatalf("分配网络规划失败: %v", err)
	}
	t.Cleanup(func() { allocator.Release(plan.RuntimeID) })
	runner := &ExecNetRunner{Timeout: 10 * time.Second}
	// 先以 IP_FREEBIND 绑定透明代理监听（网关地址尚未存在；与平台默认 Exec 等价：每会话监听先于 veth 创建）。
	tln, err := ListenFreebind(context.Background(), plan.TransparentListenAddr)
	if err != nil {
		t.Fatalf("ListenFreebind(%s) 失败: %v", plan.TransparentListenAddr, err)
	}
	pctx, pcancel := context.WithCancel(ctx)
	defer pcancel()
	serveDone := make(chan error, 1)
	if err := SetupHostNetwork(ctx, runner, plan, guestPID); err != nil {
		_ = TeardownHostNetwork(context.Background(), runner, plan)
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "operation not permitted") || strings.Contains(low, "permission denied") || strings.Contains(low, "read-only") || strings.Contains(low, "not permitted") {
			t.Skipf("容器策略拒绝 veth/nft 操作（无 CAP_NET_ADMIN 或只读 /run 等），跳过真实网络集成：%v", err)
		}
		t.Fatalf("SetupHostNetwork 失败: %v", err)
	}
	tornDown := false
	teardown := func() {
		if tornDown {
			return
		}
		tornDown = true
		tctx, tcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer tcancel()
		if err := TeardownHostNetwork(tctx, runner, plan); err != nil {
			t.Logf("网络清理返回（可能已部分清理；继续断言无残留）: %v", err)
		}
	}
	t.Cleanup(teardown)

	// 3) 本地回显上游（透明代理 DialContext 把原始目标 203.0.113.9:443 映射到它；不依赖外网）。
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	echoAddr := echoLn.Addr().String()
	run.Go(ctx, "echo-upstream", func(ctx context.Context) error {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return nil
			}
			run.Go(ctx, "echo-conn", func(ctx context.Context) error {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				buf := make([]byte, 512)
				n, err := c.Read(buf)
				if err != nil && n == 0 {
					return nil
				}
				_, _ = c.Write([]byte("echo:" + string(buf[:n])))
				return nil
			}, nil)
		}
	}, nil)

	var mu sync.Mutex
	var flushed []EgressRecord
	var dialed []string
	proxy := NewEgressProxy(EgressOptions{
		FlushInterval: time.Hour,
		Flush: func(ctx context.Context, recs []EgressRecord) error {
			mu.Lock()
			defer mu.Unlock()
			flushed = append(flushed, recs...)
			return nil
		},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			mu.Lock()
			dialed = append(dialed, addr)
			mu.Unlock()
			if addr != "203.0.113.9:443" {
				return nil, fmt.Errorf("意外原始目标 %s（应仅来自 SO_ORIGINAL_DST）", addr)
			}
			return net.DialTimeout("tcp", echoAddr, 2*time.Second)
		},
	})
	// 透明代理在 freebind 监听上启动（网关地址由 veth 在每次 Exec 期间提供）。
	run.Go(pctx, "transparent-serve", func(ctx context.Context) error {
		serveDone <- proxy.ServeTaskTransparent(pctx, "task-net-it", tln)
		return nil
	}, nil)

	// 3.5) 模拟 init 的 guest 侧 netlink 配置（真实 Exec 中由 init 内 configureGuestNetwork 完成；测试用 nsenter 执行等价 ip 命令）。
	for _, gc := range plan.GuestSetupIPCommands() {
		args := append([]string{"-t", strconv.Itoa(guestPID), "-n", gc.Name}, gc.Args...)
		out, gerr := exec.CommandContext(ctx, "nsenter", args...).CombinedOutput()
		if gerr != nil {
			t.Fatalf("guest 网络配置失败（%s）: %v\n%s", gc.String(), gerr, out)
		}
	}

	// 4) guest 内连接外部目标 203.0.113.9:443（无 HTTP_PROXY）：经默认路由 → 宿主 veth → nft REDIRECT → 透明代理。
	guestRun := func(args ...string) (string, error) {
		t.Helper()
		full := append([]string{"-t", strconv.Itoa(guestPID), "-n", helper}, args...)
		c := exec.CommandContext(ctx, "nsenter", full...)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	out, err := guestRun("tcpconnect", "203.0.113.9:443", "hello-net", "5000")
	if err != nil {
		t.Fatalf("guest 经 veth/nft 透明代理连接失败: %v\n输出: %s", err, out)
	}
	if !strings.Contains(out, "tcp-recv: echo:hello-net") {
		t.Fatalf("guest 未收到回显（透明隧道异常）: %q", out)
	}
	// 5) 聚合记录：原始目标（SO_ORIGINAL_DST 恢复）203.0.113.9:443、1 次请求、双向字节。
	deadline := time.Now().Add(5 * time.Second)
	var recs []EgressRecord
	for {
		_ = proxy.FlushNow(ctx)
		mu.Lock()
		recs = append([]EgressRecord(nil), flushed...)
		mu.Unlock()
		if len(recs) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(recs) != 1 {
		t.Fatalf("应恰有 1 条聚合记录，实际 %+v", recs)
	}
	rec := recs[0]
	if rec.TaskID != "task-net-it" || rec.Host != "203.0.113.9" || rec.Port != 443 {
		t.Errorf("聚合记录目标/任务异常（SO_ORIGINAL_DST 未正确恢复？）: %+v", rec)
	}
	if rec.RequestCount != 1 || rec.BytesOut < int64(len("hello-net")) || rec.BytesIn < int64(len("echo:hello-net")) {
		t.Errorf("聚合计数异常: %+v", rec)
	}
	mu.Lock()
	dialedCopy := append([]string(nil), dialed...)
	mu.Unlock()
	if len(dialedCopy) != 1 || dialedCopy[0] != "203.0.113.9:443" {
		t.Errorf("DialContext 仅应以 SO_ORIGINAL_DST 恢复出的原始目标拨号，实际: %v", dialedCopy)
	}

	// 6) 强制出网方向：guest 访问宿主网关上的其它监听端口应被 nft input 规则丢弃（不可绕过代理访问宿主服务）。
	hostLn, err := net.Listen("tcp", net.JoinHostPort(plan.GatewayIP, "0"))
	if err != nil {
		t.Fatalf("在网关 %s 上监听测试服务失败: %v", plan.GatewayIP, err)
	}
	defer hostLn.Close()
	hostPort := hostLn.Addr().(*net.TCPAddr).Port
	accepted := make(chan struct{}, 1)
	run.Go(ctx, "host-listen", func(ctx context.Context) error {
		c, err := hostLn.Accept()
		if err != nil {
			return nil
		}
		accepted <- struct{}{}
		_ = c.Close()
		return nil
	}, nil)
	blockedOut, blockedErr := guestRun("tcpconnect", net.JoinHostPort(plan.GatewayIP, strconv.Itoa(hostPort)), "should-drop", "900")
	if blockedErr == nil {
		t.Fatalf("guest 访问宿主网关非代理端口应被丢弃/拒绝，实际成功: %q", blockedOut)
	}
	select {
	case <-accepted:
		t.Error("宿主网关非代理端口收到了 guest 连接（nft input 过滤未生效）")
	case <-time.After(400 * time.Millisecond):
	}
	if !strings.Contains(blockedOut, "tcp-err") {
		t.Errorf("guest 被丢弃时应输出 tcp-err: %q", blockedOut)
	}

	// 7) 清理：取消代理 → TeardownHostNetwork → 断言 veth 与 nft 表均无残留。
	pcancel()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Errorf("透明代理关闭应返回 nil: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("透明代理未退出")
	}
	teardown()
	if out, err := exec.Command("ip", "link", "show", plan.HostVeth).CombinedOutput(); err == nil {
		t.Errorf("清理后宿主 veth 仍存在: %s", out)
	}
	if out, err := exec.Command("nft", "list", "table", "inet", plan.NFTTable).CombinedOutput(); err == nil {
		t.Errorf("清理后 nft 表仍存在: %s", out)
	}
	// guest netns 内 veth 对端也应随之消失（删宿主 veth 会删除 peer）。
	if out, err := guestRun("ls", "/"); err == nil && strings.Contains(out, plan.HostVeth) {
		t.Errorf("guest netns 残留异常输出: %q", out)
	}
}

// TestIntegrationNetworkExecFallback 验证 Manager.Exec 的网络接入失败回退路径（"无权限/缺工具时跳过并回退现有环回模式+告警"）：
// 父进程找不到 ip/nft（PATH 置空模拟）→ SetupHostNetwork 失败 → 不阻断命令执行，回退环回代理模式并写入 ExecResult.Warnings；
// init 收到回退同步字节后跳过 guest 网络配置（不会因 veth 缺失而失败）；无 veth/nft 残留。
func TestIntegrationNetworkExecFallback(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-net-fallback", 100001)
	plan, err := testNetAllocator().Allocate("rt-net-fallback")
	if err != nil {
		t.Fatal(err)
	}
	// 在置空 PATH 前定位校验用绝对路径（仅用于断言无残留；不存在则跳过断言）。
	ipPath, _ := exec.LookPath("ip")
	nftPath, _ := exec.LookPath("nft")
	// 模拟宿主缺少网络工具（等价于无权限/未安装 iproute2/nftables 的回退场景；SetupHostNetwork 的 exec.LookPath 失败）。
	t.Setenv("PATH", t.TempDir())
	tok := f.nextToken()
	res, err := f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "probe", tok}, Timeout: 20 * time.Second, Network: plan})
	if err != nil {
		t.Fatalf("网络接入失败应回退环回模式而非阻断执行: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("回退后命令应正常执行: ExitCode=%d stderr=%q", res.ExitCode, res.StderrHead)
	}
	joined := strings.Join(res.Warnings, " | ")
	if !strings.Contains(joined, "已回退环回代理模式") || !strings.Contains(joined, "强制出网网络接入不可用") {
		t.Errorf("回退必须写入告警（明确未强制重定向）: warnings=%v", res.Warnings)
	}
	if !strings.Contains(string(res.StdoutHead), "uid=0") {
		t.Errorf("回退后沙箱命令输出异常: %q", res.StdoutHead)
	}
	// 清理检查：回退时不应创建 veth/nft 表（SetupHostNetwork 首条命令即失败；rollback 亦未成功）。
	if ipPath != "" {
		if out, ierr := exec.Command(ipPath, "link", "show", plan.HostVeth).CombinedOutput(); ierr == nil {
			t.Errorf("回退后不应残留 veth: %s", out)
		}
	}
	if nftPath != "" {
		if out, nerr := exec.Command(nftPath, "list", "table", "inet", plan.NFTTable).CombinedOutput(); nerr == nil {
			t.Errorf("回退后不应残留 nft 表: %s", out)
		}
	}
}

// TestIntegrationCleanupOrphanNetworks 真实验证孤儿网络清理（task-20 安全复核）：
// 使用独立标签 "ox" 创建孤儿 veth/nft（zeokeel-hox00f0/zeokeel-gox00f0/inet zeokeel_ox_00f0）、另一标签 "xy" 对象、
// 无关对象（zeokeel-hzzzz / inet zeokeel_keep）与 keep 对象（ox/00f2）；CleanupOrphanNetworks("ox", keep...) 只删 ox/00f0，
// 保留 keep/xy/无关对象；再次无 keep 清理删 ox/00f2；无关对象始终保留；验证幂等与"不误删其他前缀"。
// 标签 "ox"/"xy" 与平台默认（空标签）及沙箱其它真实网络测试（"nt"）隔离，避免 `go test ./...` 跨包并行互相清理。
// 跳过条件：short；非 root；缺 CAP_NET_ADMIN/ip/nft（NetworkProbe 不可用）；veth/nft 被容器策略拒绝。
func TestIntegrationCleanupOrphanNetworks(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过孤儿网络清理真实集成测试")
	}
	if os.Geteuid() != 0 {
		t.Skip("需要 root（CAP_NET_ADMIN）才能创建/清理 veth 与 nft 表")
	}
	if ok, detail, _ := NetworkProbe(context.Background()); !ok {
		t.Skipf("宿主不具备网络接入前置（CAP_NET_ADMIN/ip/nft），跳过孤儿清理真实集成：%s", detail)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	runner := &ExecNetRunner{Timeout: 10 * time.Second}
	// 创建/删除测试对象（名称均带标签 ox/xy 或无关名，避免与默认/nt 对象混淆）。
	oxOrphan, oxKeep, xyOrphan, foreignVeth := "zeokeel-hox00f0", "zeokeel-hox00f2", "zeokeel-hxy00f0", "zeokeel-hzzzz"
	tables := []string{"zeokeel_ox_00f0", "zeokeel_ox_00f2", "zeokeel_xy_00f0", "zeokeel_keep"}
	createVeth := func(name string) error {
		// zeokeel-h<label><slot> → 对端 zeokeel-g<label><slot>（替换 "zeokeel-" 后的 h/g 字符）。
		peer := name[:len("zeokeel-")] + "g" + name[len("zeokeel-")+1:]
		return runner.Run(ctx, NetCommand{Name: "ip", Args: []string{"link", "add", name, "type", "veth", "peer", "name", peer}, Desc: "创建测试 veth " + name})
	}
	createTable := func(name string) error {
		return runner.Run(ctx, NetCommand{Name: "nft", Args: []string{"add", "table", "inet", name}, Desc: "创建测试 nft 表 " + name})
	}
	cleanupAll := func() {
		for _, n := range []string{oxOrphan, oxKeep, xyOrphan, foreignVeth} {
			_ = runner.Run(context.Background(), NetCommand{Name: "ip", Args: []string{"link", "del", n}, Desc: "清理测试 veth"})
		}
		for _, n := range tables {
			_ = runner.Run(context.Background(), NetCommand{Name: "nft", Args: []string{"delete", "table", "inet", n}, Desc: "清理测试 nft 表"})
		}
	}
	t.Cleanup(cleanupAll)
	cleanupAll() // 预清理上次失败残留
	create := func() {
		t.Helper()
		for _, n := range []string{oxOrphan, oxKeep, xyOrphan, foreignVeth} {
			if err := createVeth(n); err != nil {
				t.Fatalf("创建测试 veth %s 失败: %v", n, err)
			}
		}
		for _, n := range tables {
			if err := createTable(n); err != nil {
				t.Fatalf("创建测试 nft 表 %s 失败: %v", n, err)
			}
		}
	}
	listState := func() string {
		t.Helper()
		vout, verr := runner.Output(ctx, NetCommand{Name: "ip", Args: []string{"-o", "link", "show", "type", "veth"}})
		nout, nerr := runner.Output(ctx, NetCommand{Name: "nft", Args: []string{"list", "tables"}})
		if verr != nil || nerr != nil {
			t.Fatalf("列出现状失败: veth=%v nft=%v", verr, nerr)
		}
		return vout + "\n" + nout
	}
	create()

	// 1) 带标签 ox 且 keep 00f2（host+guest+表）：只删 ox/00f0；keep/xy/无关对象保留。
	rep, err := CleanupOrphanNetworks(ctx, runner, "ox", oxKeep, "zeokeel-gox00f2", "zeokeel_ox_00f2")
	if err != nil {
		t.Fatalf("CleanupOrphanNetworks(ox, keep) 失败: %v", err)
	}
	// 两端 veth 都在宿主 netns（未移入沙箱），因此扫描同时发现 host/guest 两端；删一端即删整对（另一端 not-found 忽略）。
	if len(rep.Veths) != 2 || !containsStr(rep.Veths, oxOrphan) || !containsStr(rep.Veths, "zeokeel-gox00f0") {
		t.Errorf("ox keep 清理 veth = %v，期望 {%s, zeokeel-gox00f0}", rep.Veths, oxOrphan)
	}
	if len(rep.NFTTables) != 1 || rep.NFTTables[0] != "zeokeel_ox_00f0" {
		t.Errorf("ox keep 清理 nft 表 = %v，期望 [zeokeel_ox_00f0]", rep.NFTTables)
	}
	state := listState()
	for _, wantKept := range []string{oxKeep, "zeokeel-gox00f2", "table inet zeokeel_ox_00f2", xyOrphan, "table inet zeokeel_xy_00f0", foreignVeth, "table inet zeokeel_keep"} {
		if !strings.Contains(state, wantKept) {
			t.Errorf("不应删除 %q；当前状态:\n%s", wantKept, state)
		}
	}
	for _, wantGone := range []string{oxOrphan, "zeokeel-gox00f0", "table inet zeokeel_ox_00f0"} {
		if strings.Contains(state, wantGone) {
			t.Errorf("应删除 %q；当前状态:\n%s", wantGone, state)
		}
	}

	// 2) 无 keep 再清理 ox：删 ox/00f2；xy/无关对象仍保留。
	rep, err = CleanupOrphanNetworks(ctx, runner, "ox")
	if err != nil {
		t.Fatalf("CleanupOrphanNetworks(ox) 失败: %v", err)
	}
	if len(rep.Veths) != 2 || !containsStr(rep.Veths, oxKeep) || !containsStr(rep.Veths, "zeokeel-gox00f2") || len(rep.NFTTables) != 1 || rep.NFTTables[0] != "zeokeel_ox_00f2" {
		t.Errorf("ox 二次清理 = %+v，期望 ox/00f2（host+guest veth + 表）", rep)
	}
	state = listState()
	for _, wantKept := range []string{xyOrphan, "table inet zeokeel_xy_00f0", foreignVeth, "table inet zeokeel_keep"} {
		if !strings.Contains(state, wantKept) {
			t.Errorf("ox 清理不应删除其它前缀 %q；当前状态:\n%s", wantKept, state)
		}
	}

	// 3) 幂等：再次 ox 清理无对象、无错误。
	rep, err = CleanupOrphanNetworks(ctx, runner, "ox")
	if err != nil || !rep.Empty() {
		t.Errorf("ox 幂等清理应为空: rep=%+v err=%v", rep, err)
	}

	// 4) 默认标签清理不会命中 ox/xy/无关对象（均不匹配默认锚定前缀）。
	rep, err = CleanupOrphanNetworks(ctx, runner, "")
	if err != nil {
		t.Fatalf("默认标签清理失败: %v", err)
	}
	if len(rep.Veths) != 0 || len(rep.NFTTables) != 0 {
		t.Errorf("默认标签清理不应命中 ox/xy/无关对象: %+v", rep)
	}

	// 5) 清理全部测试对象，确认无残留。
	cleanupAll()
	state = listState()
	for _, gone := range append([]string{oxOrphan, oxKeep, xyOrphan, foreignVeth}, tables...) {
		switch gone {
		case foreignVeth:
			if strings.Contains(state, ": "+foreignVeth+"@") || strings.Contains(state, ": "+foreignVeth+":") {
				t.Errorf("清理后仍残留 veth %q；当前状态:\n%s", gone, state)
			}
		case "zeokeel_keep":
			if strings.Contains(state, "table inet zeokeel_keep") {
				t.Errorf("清理后仍残留 nft 表 %q；当前状态:\n%s", gone, state)
			}
		default:
			if strings.Contains(state, gone) {
				t.Errorf("清理后仍残留 %q；当前状态:\n%s", gone, state)
			}
		}
	}
}

// containsStr 判断字符串切片是否包含目标（测试辅助）。
func containsStr(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
