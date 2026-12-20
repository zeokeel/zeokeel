package sandbox

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
	"golang.org/x/sys/unix"
)

type fakeNetRunner struct {
	mu     sync.Mutex
	cmds   []NetCommand
	failAt int // 第 N 条命令失败（1-based；0 表示不失败）
	err    error
}

func (f *fakeNetRunner) Run(ctx context.Context, cmd NetCommand) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, cmd)
	if f.failAt > 0 && len(f.cmds) == f.failAt {
		if f.err != nil {
			return f.err
		}
		return errors.New("注入失败")
	}
	return nil
}

func (f *fakeNetRunner) snapshot() []NetCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]NetCommand(nil), f.cmds...)
}

func TestPortAllocator(t *testing.T) {
	t.Parallel()
	a, err := NewPortAllocator(20000, 20001)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := a.Allocate("task-a")
	if err != nil || p1 != 20000 {
		t.Fatalf("首个分配 = %d err=%v，期望 20000", p1, err)
	}
	p1b, err := a.Allocate("task-a")
	if err != nil || p1b != p1 {
		t.Fatalf("同 key 重复分配应幂等: %d/%v", p1b, err)
	}
	p2, err := a.Allocate("task-b")
	if err != nil || p2 != 20001 {
		t.Fatalf("第二个分配 = %d err=%v，期望 20001", p2, err)
	}
	if _, err := a.Allocate("task-c"); !errors.Is(err, ErrNetExhausted) {
		t.Fatalf("池满应返回 ErrNetExhausted: %v", err)
	}
	if n := a.InUse(); n != 2 {
		t.Fatalf("InUse = %d，期望 2", n)
	}
	a.Release("task-a")
	a.Release("task-a") // 幂等
	if _, ok := a.Lookup("task-a"); ok {
		t.Error("释放后不应还能查到 task-a")
	}
	p3, err := a.Allocate("task-c")
	if err != nil || p3 != 20000 {
		t.Fatalf("释放后应复用最小空闲端口 20000: %d/%v", p3, err)
	}
	if _, err := NewPortAllocator(0, 10); err == nil {
		t.Error("非法端口区间应报错")
	}
	if _, err := NewPortAllocator(10, 5); err == nil {
		t.Error("min>max 应报错")
	}
	if _, err := a.Allocate(""); err == nil {
		t.Error("空 key 应报错")
	}

	// 并发：区间 10 个端口，20 个并发 key → 恰好 10 成功、10 池满，端口互不重复。
	ca, err := NewPortAllocator(30000, 30009)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := run.WithContext(context.Background())
	var mu sync.Mutex
	got := map[int]string{}
	fails := 0
	for i := 0; i < 20; i++ {
		i := i
		g.Go(fmt.Sprintf("alloc-%d", i), func(ctx context.Context) error {
			p, err := ca.Allocate(fmt.Sprintf("k-%d", i))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if errors.Is(err, ErrNetExhausted) {
					fails++
				}
				return nil
			}
			if prev, dup := got[p]; dup {
				t.Errorf("端口 %d 被重复分配: %s 与 k-%d", p, prev, i)
			}
			got[p] = fmt.Sprintf("k-%d", i)
			return nil
		})
	}
	_ = g.Wait()
	if len(got) != 10 || fails != 10 {
		t.Fatalf("并发分配结果: 成功 %d 个，池满 %d 次，期望 10/10", len(got), fails)
	}
}

func TestNetworkAllocator(t *testing.T) {
	t.Parallel()
	a := NewNetworkAllocator(nil)
	if cap := a.Capacity(); cap != 5000 {
		t.Fatalf("默认容量 = %d，期望 5000（端口对 10000/2）", cap)
	}
	p1, err := a.Allocate("rt-1")
	if err != nil {
		t.Fatal(err)
	}
	assertPlan := func(name, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %q，期望 %q", name, got, want)
		}
	}
	assertPlan("HostVeth", p1.HostVeth, "zeokeel-h0000")
	assertPlan("GuestVeth", p1.GuestVeth, "zeokeel-g0000")
	assertPlan("HostIP", p1.HostIP, "10.200.0.1")
	assertPlan("GuestIP", p1.GuestIP, "10.200.0.2")
	assertPlan("GatewayIP", p1.GatewayIP, "10.200.0.1")
	assertPlan("ProxyListenAddr", p1.ProxyListenAddr, "10.200.0.1:20000")
	assertPlan("TransparentListenAddr", p1.TransparentListenAddr, "10.200.0.1:20001")
	assertPlan("ProxyURL", p1.ProxyURL, "http://10.200.0.1:20000")
	assertPlan("NFTTable", p1.NFTTable, "zeokeel_0000")
	if p1.PrefixLen != 30 || p1.ProxyPort != 20000 || p1.TransparentPort != 20001 || p1.BlockIndex != 0 {
		t.Errorf("端口/前缀/块号异常: %+v", p1)
	}
	if len(p1.HostVeth) > netVethNameMax || len(p1.GuestVeth) > netVethNameMax {
		t.Errorf("veth 名超过 15 字符: %q / %q", p1.HostVeth, p1.GuestVeth)
	}
	// 幂等：同 key 返回同一规划（副本）。
	p1b, err := a.Allocate("rt-1")
	if err != nil || *p1b != *p1 {
		t.Fatalf("同 key 重复分配应幂等: %+v / %v", p1b, err)
	}
	// 第二个 → 下一 /30 块与下一对端口。
	p2, err := a.Allocate("rt-2")
	if err != nil {
		t.Fatal(err)
	}
	assertPlan("rt2.HostIP", p2.HostIP, "10.200.0.5")
	assertPlan("rt2.GuestIP", p2.GuestIP, "10.200.0.6")
	assertPlan("rt2.ProxyPort", fmt.Sprint(p2.ProxyPort), "20002")
	assertPlan("rt2.TransparentPort", fmt.Sprint(p2.TransparentPort), "20003")
	assertPlan("rt2.NFTTable", p2.NFTTable, "zeokeel_0001")
	if a.InUse() != 2 {
		t.Fatalf("InUse = %d，期望 2", a.InUse())
	}
	// 释放后复用最小空闲块。
	a.Release("rt-1")
	a.Release("rt-1") // 幂等
	p3, err := a.Allocate("rt-3")
	if err != nil {
		t.Fatal(err)
	}
	if p3.BlockIndex != 0 || p3.HostIP != "10.200.0.1" || p3.ProxyPort != 20000 {
		t.Errorf("释放后应复用块 0: %+v", p3)
	}
	if _, err := a.Allocate(""); err == nil {
		t.Error("空 runtimeID 应报错")
	}

	// 跨 64 块进位：块 64 → 10.200.1.1 / zeokeel-h0040 / 端口 20000+128。
	for i := 0; i < 61; i++ {
		if _, err := a.Allocate(fmt.Sprintf("fill-%d", i)); err != nil {
			t.Fatalf("填充分配失败: %v", err)
		}
	}
	// 现在已用：rt-2(块1), rt-3(块0), fill-0..60(块2..62?) —— 找下一个空闲块（应为块 63 或 64）；
	// 直接验证任意分配到的块号与规划一致（用独立 allocator 精确测块 64）。
	b := NewNetworkAllocator(nil)
	for i := 0; i < 64; i++ {
		if _, err := b.Allocate(fmt.Sprintf("k%d", i)); err != nil {
			t.Fatalf("分配 %d 失败: %v", i, err)
		}
	}
	p64, err := b.Allocate("k64")
	if err != nil {
		t.Fatal(err)
	}
	assertPlan("block64.HostIP", p64.HostIP, "10.200.1.1")
	assertPlan("block64.GuestIP", p64.GuestIP, "10.200.1.2")
	assertPlan("block64.HostVeth", p64.HostVeth, "zeokeel-h0040")
	assertPlan("block64.GuestVeth", p64.GuestVeth, "zeokeel-g0040")
	assertPlan("block64.NFTTable", p64.NFTTable, "zeokeel_0040")
	assertPlan("block64.ProxyPort", fmt.Sprint(p64.ProxyPort), "20128")
	assertPlan("block64.TransparentPort", fmt.Sprint(p64.TransparentPort), "20129")
	assertPlan("block64.ProxyURL", p64.ProxyURL, "http://10.200.1.1:20128")

	// 自定义小容量：容量 = min(块数, 端口对数)；耗尽/释放/复用。
	small := NewNetworkAllocator(&NetworkOptions{Base: [2]byte{10, 201}, MaxBlocks: 10, PortMin: 21000, PortMax: 21003})
	if small.Capacity() != 2 {
		t.Fatalf("小容量 = %d，期望 2（端口对 2）", small.Capacity())
	}
	s1, err := small.Allocate("s1")
	if err != nil {
		t.Fatal(err)
	}
	if s1.HostIP != "10.201.0.1" || s1.ProxyPort != 21000 || s1.TransparentPort != 21001 || s1.NFTTable != "zeokeel_0000" {
		t.Errorf("自定义基址规划异常: %+v", s1)
	}
	if _, err := small.Allocate("s2"); err != nil {
		t.Fatal(err)
	}
	if _, err := small.Allocate("s3"); !errors.Is(err, ErrNetExhausted) {
		t.Fatalf("容量耗尽应返回 ErrNetExhausted: %v", err)
	}
	small.Release("s1")
	if s3, err := small.Allocate("s3"); err != nil || s3.HostIP != "10.201.0.1" {
		t.Fatalf("释放后应复用 s1 的地址: %+v %v", s3, err)
	}
	// 块数与端口数取更小者：MaxBlocks=1、端口 10 个 → 容量 1。
	one := NewNetworkAllocator(&NetworkOptions{Base: [2]byte{10, 202}, MaxBlocks: 1, PortMin: 22000, PortMax: 22009})
	if one.Capacity() != 1 {
		t.Fatalf("容量 = %d，期望 1", one.Capacity())
	}
	// NameTag：附加到 veth/nft 表名（测试并行/多实例命名空间隔离）；地址与端口不变；非法字符被丢弃。
	tagged := NewNetworkAllocator(&NetworkOptions{Base: [2]byte{10, 203}, MaxBlocks: 4, PortMin: 23000, PortMax: 23007, NameTag: "Nt!"})
	tp, err := tagged.Allocate("rt-tag")
	if err != nil {
		t.Fatal(err)
	}
	assertName := func(name, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %q，期望 %q", name, got, want)
		}
	}
	assertName("tagged HostVeth", tp.HostVeth, "zeokeel-hnt0000")
	assertName("tagged GuestVeth", tp.GuestVeth, "zeokeel-gnt0000")
	assertName("tagged NFTTable", tp.NFTTable, "zeokeel_nt_0000")
	assertName("tagged HostIP", tp.HostIP, "10.203.0.1")
	assertName("tagged ProxyPort", fmt.Sprint(tp.ProxyPort), "23000")
	if len(tp.HostVeth) > netVethNameMax || len(tp.GuestVeth) > netVethNameMax {
		t.Errorf("带标签 veth 名超过 15 字符: %q / %q", tp.HostVeth, tp.GuestVeth)
	}
	if err := validateNetworkSpec(tp); err != nil {
		t.Errorf("带标签规划应通过校验: %v", err)
	}
	// 默认无标签：保持 zeokeel-hXXXX/zeokeel-gXXXX/zeokeel_XXXX（兼容既有测试/部署清理脚本）。
	def, err := NewNetworkAllocator(nil).Allocate("rt-def")
	if err != nil {
		t.Fatal(err)
	}
	assertName("default HostVeth", def.HostVeth, "zeokeel-h0000")
	assertName("default NFTTable", def.NFTTable, "zeokeel_0000")
}

func TestNetPlanCommandsAndNFT(t *testing.T) {
	t.Parallel()
	a := NewNetworkAllocator(nil)
	plan, err := a.Allocate("rt-cmd")
	if err != nil {
		t.Fatal(err)
	}
	// nft 规则：独立表；prerouting redirect（排除网关地址）；input 仅允许两个代理端口；forward drop。
	nft := plan.NFTConfig()
	for _, want := range []string{
		"table inet zeokeel_0000 {",
		"type nat hook prerouting priority dstnat; policy accept;",
		`iifname "zeokeel-h0000" ip daddr != 10.200.0.1 meta l4proto tcp redirect to :20001`,
		"type filter hook input priority filter; policy accept;",
		`iifname "zeokeel-h0000" meta l4proto tcp tcp dport { 20001, 20000 } accept`,
		`iifname "zeokeel-h0000" drop`,
		"type filter hook forward priority filter; policy accept;",
	} {
		if !strings.Contains(nft, want) {
			t.Errorf("nft 配置缺少 %q:\n%s", want, nft)
		}
	}
	// 规则里出现的 iifname 必须仅为本沙箱 host veth（不误伤其它沙箱/宿主流量）。
	if n := strings.Count(nft, "iifname "); n != 4 {
		t.Errorf("iifname 出现次数 = %d，期望 4（prerouting/input accept/input drop/forward drop）", n)
	}
	if strings.Contains(nft, plan.GuestVeth) {
		t.Error("宿主 nft 规则不应引用沙箱内 veth 名（移动后仅在沙箱 netns 可见）")
	}

	// 宿主侧接线命令（默认 Exec 由父进程执行）：veth 创建 → 宿主地址/up → 移入 netns → nft。
	// guest 侧（lo/地址/up/默认路由）由 init 用 netlink 配置（不依赖 rootfs 内 ip/nsenter）；GuestSetupIPCommands 供测试/诊断。
	cmds := plan.HostSetupCommands(4321)
	if len(cmds) != 5 {
		t.Fatalf("宿主接线命令数 = %d，期望 5", len(cmds))
	}
	got := make([]string, 0, len(cmds))
	for _, c := range cmds {
		got = append(got, c.String())
	}
	want := []string{
		"ip link add zeokeel-h0000 type veth peer name zeokeel-g0000",
		"ip addr add 10.200.0.1/30 dev zeokeel-h0000",
		"ip link set zeokeel-h0000 up",
		"netlink link set zeokeel-g0000 netns-pid 4321",
		"nft -f - <nft-config>",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("宿主命令[%d] = %q，期望 %q", i, got[i], want[i])
		}
	}
	if cmds[4].Stdin != nft {
		t.Error("nft 命令 stdin 应为 NFTConfig()")
	}
	// guest 侧等价命令（测试/nsenter 诊断；init 内由 netlink 完成）。
	gcmds := plan.GuestSetupIPCommands()
	if len(gcmds) != 4 {
		t.Fatalf("guest 配置命令数 = %d，期望 4", len(gcmds))
	}
	gwant := []string{
		"ip link set lo up",
		"ip addr add 10.200.0.2/30 dev zeokeel-g0000",
		"ip link set zeokeel-g0000 up",
		"ip route add default via 10.200.0.1 dev zeokeel-g0000",
	}
	for i := range gwant {
		if gcmds[i].String() != gwant[i] {
			t.Errorf("guest 命令[%d] = %q，期望 %q", i, gcmds[i].String(), gwant[i])
		}
	}
	teardown := plan.HostTeardownCommands()
	if len(teardown) != 2 || teardown[0].String() != "nft delete table inet zeokeel_0000" || teardown[1].String() != "ip link del zeokeel-h0000" {
		t.Errorf("清理命令异常: %v", teardown)
	}

	// SetupHostNetwork 成功路径：按顺序执行全部 5 条宿主命令。
	okRunner := &fakeNetRunner{}
	if err := SetupHostNetwork(context.Background(), okRunner, plan, 4321); err != nil {
		t.Fatalf("SetupHostNetwork 失败: %v", err)
	}
	if n := len(okRunner.snapshot()); n != 5 {
		t.Fatalf("执行命令数 = %d，期望 5", n)
	}
	// 第 4 条（移入 netns）失败：应回滚执行清理命令（nft delete + ip link del），返回含阶段说明的错误。
	failRunner := &fakeNetRunner{failAt: 4}
	err = SetupHostNetwork(context.Background(), failRunner, plan, 4321)
	if err == nil || !strings.Contains(err.Error(), "移入沙箱 netns") {
		t.Fatalf("失败应返回含阶段描述的错误: %v", err)
	}
	fcmds := failRunner.snapshot()
	if len(fcmds) != 6 { // 3 成功 + 1 失败 + 2 回滚
		t.Fatalf("失败回滚命令数 = %d，期望 6（3+1+2）", len(fcmds))
	}
	if fcmds[4].Name != "nft" || fcmds[4].Args[0] != "delete" || fcmds[5].Name != "ip" || fcmds[5].Args[0] != "link" || fcmds[5].Args[1] != "del" {
		t.Errorf("回滚命令异常: %v / %v", fcmds[4], fcmds[5])
	}
	// 第一条（创建 veth）失败：仅回滚 2 条（nft 删表会失败但被忽略；ip link del 失败被忽略）。
	failFirst := &fakeNetRunner{failAt: 1}
	if err := SetupHostNetwork(context.Background(), failFirst, plan, 4321); err == nil || !strings.Contains(err.Error(), "创建 veth 对") {
		t.Fatalf("首条失败错误异常: %v", err)
	}
	if n := len(failFirst.snapshot()); n != 3 {
		t.Fatalf("首条失败后命令数 = %d，期望 3（1+2 回滚）", n)
	}

	// 参数校验。
	if err := SetupHostNetwork(context.Background(), nil, plan, 1); err == nil {
		t.Error("runner 为空应报错")
	}
	if err := SetupHostNetwork(context.Background(), okRunner, nil, 1); err == nil {
		t.Error("plan 为空应报错")
	}
	if err := SetupHostNetwork(context.Background(), okRunner, plan, 0); err == nil {
		t.Error("PID 非法应报错")
	}
	bad := *plan
	bad.NFTTable = ""
	if err := SetupHostNetwork(context.Background(), okRunner, &bad, 1); err == nil {
		t.Error("规划不完整应报错")
	}

	// TeardownHostNetwork：两条都尽力执行；非"已不存在"错误合并返回。
	tf := &fakeNetRunner{failAt: 1, err: errors.New("permission denied")}
	terr := TeardownHostNetwork(context.Background(), tf, plan)
	if terr == nil || !strings.Contains(terr.Error(), "删除本沙箱 nftables 表") {
		t.Fatalf("Teardown 应返回合并错误: %v", terr)
	}
	if n := len(tf.snapshot()); n != 2 {
		t.Fatalf("Teardown 应尽力执行 2 条命令，实际 %d", n)
	}
	// "已不存在"类错误（沙箱 netns 退出后对端 veth 被内核连带删除、nft 表已删）应忽略，保证清理幂等。
	for _, nf := range []string{"Cannot find device \"zeokeel-h0000\"", "No such file or directory", "No such device", "No such table", "Error: Could not process rule: No such file or directory"} {
		tn := &fakeNetRunner{failAt: 1, err: errors.New(nf)}
		if err := TeardownHostNetwork(context.Background(), tn, plan); err != nil {
			t.Errorf("not-found 错误 %q 应被忽略，实际: %v", nf, err)
		}
		if n := len(tn.snapshot()); n != 2 {
			t.Errorf("not-found 时仍应执行两条清理命令，实际 %d", n)
		}
	}
	if err := TeardownHostNetwork(context.Background(), nil, plan); err != nil {
		t.Errorf("nil runner Teardown 应为 nil: %v", err)
	}
}

// TestValidateNetworkSpec 覆盖网络规划字段校验（父进程 normalize 与 init 解码共用；防注入非法接口名/网段/表名）。
func TestValidateNetworkSpec(t *testing.T) {
	plan, err := NewNetworkAllocator(nil).Allocate("rt-v")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateNetworkSpec(plan); err != nil {
		t.Fatalf("分配器生成的规划应合法: %v", err)
	}
	if err := validateNetworkSpec(nil); err != nil {
		t.Errorf("nil 规划应合法: %v", err)
	}
	mut := func(f func(*NetPlan)) *NetPlan {
		cp := *plan
		f(&cp)
		return &cp
	}
	bad := []struct {
		name string
		p    *NetPlan
		want string
	}{
		{"hostVeth 过长", mut(func(p *NetPlan) { p.HostVeth = "zeokeel-h000000000" }), "hostVeth"},
		{"guestVeth 非法字符", mut(func(p *NetPlan) { p.GuestVeth = "zeokeel g" }), "guestVeth"},
		{"host/guest 同名", mut(func(p *NetPlan) { p.GuestVeth = p.HostVeth }), "不能相同"},
		{"hostIP 非法", mut(func(p *NetPlan) { p.HostIP = "not-ip" }), "hostIp"},
		{"gateway 不等于 host", mut(func(p *NetPlan) { p.GatewayIP = "10.200.0.6" }), "gatewayIp"},
		{"prefix 非 30", mut(func(p *NetPlan) { p.PrefixLen = 24 }), "prefixLen"},
		{"不同 /30", mut(func(p *NetPlan) { p.GuestIP = "10.200.0.6" }), "/30"},
		{"地址 .3 非法", mut(func(p *NetPlan) { p.HostIP = "10.200.0.3"; p.GatewayIP = "10.200.0.3" }), ".1"},
		{"端口非法", mut(func(p *NetPlan) { p.ProxyPort = 0 }), "代理端口"},
		{"两端口相同", mut(func(p *NetPlan) { p.TransparentPort = p.ProxyPort }), "不能相同"},
		{"表名为空", mut(func(p *NetPlan) { p.NFTTable = "" }), "nftTable"},
		{"表名非法字符", mut(func(p *NetPlan) { p.NFTTable = "zeokeel;drop" }), "nftTable"},
	}
	for _, tc := range bad {
		err := validateNetworkSpec(tc.p)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err=%v，应包含 %q", tc.name, err, tc.want)
		}
	}
}

// TestNetworkProbe 校验 NetworkProbe 与当前宿主能力一致（本机 CAP_NET_ADMIN+ip/nft 可用 → 可用；否则明确列出缺失项）。
func TestNetworkProbe(t *testing.T) {
	ok, detail, missing := NetworkProbe(context.Background())
	if detail == "" {
		t.Error("NetworkProbe 应返回可读详情")
	}
	if ok {
		if len(missing) != 0 {
			t.Errorf("可用时 missing 应为空: %v", missing)
		}
		for _, s := range []string{"CAP_NET_ADMIN", "ip", "nft"} {
			if !strings.Contains(detail, s) {
				t.Errorf("detail 应说明 %s: %q", s, detail)
			}
		}
	} else {
		if len(missing) == 0 {
			t.Errorf("不可用时应列出缺失项: %q", detail)
		}
		if !strings.Contains(detail, "处置") {
			t.Errorf("不可用时 detail 应给出处置提示: %q", detail)
		}
	}
	// 本机测试环境（root+CAP_NET_ADMIN+ip/nft，见真实集成测试）：应判定可用；若环境受限则只验证返回一致。
	if os.Geteuid() == 0 {
		if _, err := exec.LookPath("ip"); err == nil {
			if _, err := exec.LookPath("nft"); err == nil {
				if hasCap, _ := hasCapNetAdmin(); hasCap && !ok {
					t.Errorf("root+CAP_NET_ADMIN+ip/nft 时 NetworkProbe 应可用: detail=%q missing=%v", detail, missing)
				}
			}
		}
	}
}

// TestNetworkAllocatorConcurrentAndExhaustion 覆盖并发分配互不重复、容量耗尽与释放复用（容量/端口耗尽加固）。
func TestNetworkAllocatorConcurrentAndExhaustion(t *testing.T) {
	t.Parallel()
	a := NewNetworkAllocator(&NetworkOptions{Base: [2]byte{10, 203}, MaxBlocks: 64, PortMin: 23000, PortMax: 23005}) // 端口对 3 → 容量 3
	if a.Capacity() != 3 {
		t.Fatalf("容量 = %d，期望 3", a.Capacity())
	}
	g, _ := run.WithContext(context.Background())
	var mu sync.Mutex
	plans := map[int]string{}
	allocatedKeys := make([]string, 0, 3)
	fails := 0
	for i := 0; i < 10; i++ {
		i := i
		g.Go(fmt.Sprintf("net-alloc-%d", i), func(ctx context.Context) error {
			p, err := a.Allocate(fmt.Sprintf("rt-%d", i))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if errors.Is(err, ErrNetExhausted) {
					fails++
				}
				return nil
			}
			if prev, dup := plans[p.BlockIndex]; dup {
				t.Errorf("块 %d 被重复分配: %s 与 rt-%d", p.BlockIndex, prev, i)
			}
			key := fmt.Sprintf("rt-%d", i)
			plans[p.BlockIndex] = key
			allocatedKeys = append(allocatedKeys, key)
			if p.ProxyPort < 23000 || p.TransparentPort > 23005 || p.TransparentPort != p.ProxyPort+1 {
				t.Errorf("端口对异常: %+v", p)
			}
			return nil
		})
	}
	_ = g.Wait()
	if len(plans) != 3 || fails != 7 {
		t.Fatalf("并发结果: 成功 %d，耗尽 %d，期望 3/7", len(plans), fails)
	}
	if a.InUse() != 3 {
		t.Fatalf("InUse = %d，期望 3", a.InUse())
	}
	if _, err := a.Allocate("rt-extra"); !errors.Is(err, ErrNetExhausted) {
		t.Fatalf("容量耗尽应返回 ErrNetExhausted: %v", err)
	}
	// 释放其中两个（并发下成功的 key 不确定，取实际分配到的两个）→ 可再分配两个（复用最小空闲块/端口）；重复释放幂等。
	requireLen := len(allocatedKeys)
	if requireLen != 3 {
		t.Fatalf("并发成功 key 数 = %d，期望 3: %v", requireLen, allocatedKeys)
	}
	a.Release(allocatedKeys[0])
	a.Release(allocatedKeys[0])
	a.Release(allocatedKeys[1])
	if a.InUse() != 1 {
		t.Fatalf("释放后 InUse = %d，期望 1", a.InUse())
	}
	p1, err := a.Allocate("rt-a")
	if err != nil {
		t.Fatalf("释放后应可再分配: %v", err)
	}
	p2, err := a.Allocate("rt-b")
	if err != nil {
		t.Fatalf("释放后应可再分配: %v", err)
	}
	if p1.BlockIndex == p2.BlockIndex || p1.ProxyPort == p2.ProxyPort {
		t.Errorf("复用分配冲突: %+v / %+v", p1, p2)
	}
	wantPair := map[string]string{"10.203.0.1": "10.203.0.2", "10.203.0.5": "10.203.0.6", "10.203.0.9": "10.203.0.10"}
	for _, p := range []*NetPlan{p1, p2} {
		wantGuest, ok := wantPair[p.HostIP]
		if !ok {
			t.Errorf("复用块地址异常: %+v", p)
			continue
		}
		if p.HostIP != p.GatewayIP || p.GuestIP != wantGuest {
			t.Errorf("地址对异常: %+v（期望 guest=%s）", p, wantGuest)
		}
	}
}

func TestParseOriginalDstSockaddr(t *testing.T) {
	t.Parallel()
	mk4 := func(port uint16, ip [4]byte) []byte {
		b := make([]byte, 16)
		binary.LittleEndian.PutUint16(b[0:2], unix.AF_INET)
		binary.BigEndian.PutUint16(b[2:4], port)
		copy(b[4:8], ip[:])
		return b
	}
	mk6 := func(port uint16, ip [16]byte) []byte {
		b := make([]byte, 28)
		binary.LittleEndian.PutUint16(b[0:2], unix.AF_INET6)
		binary.BigEndian.PutUint16(b[2:4], port)
		copy(b[8:24], ip[:])
		return b
	}
	host, port, err := ParseOriginalDstSockaddr(mk4(443, [4]byte{93, 184, 216, 34}))
	if err != nil || host != "93.184.216.34" || port != 443 {
		t.Fatalf("IPv4 解析 = %q:%d err=%v", host, port, err)
	}
	host, port, err = ParseOriginalDstSockaddr(mk4(80, [4]byte{203, 0, 113, 9}))
	if err != nil || host != "203.0.113.9" || port != 80 {
		t.Fatalf("IPv4 解析 = %q:%d err=%v", host, port, err)
	}
	var v6 [16]byte
	v6[0], v6[1], v6[2], v6[3] = 0x20, 0x01, 0x0d, 0xb8
	v6[15] = 0x01
	host, port, err = ParseOriginalDstSockaddr(mk6(8443, v6))
	if err != nil || host != "2001:db8::1" || port != 8443 {
		t.Fatalf("IPv6 解析 = %q:%d err=%v", host, port, err)
	}
	badCases := []struct {
		name string
		raw  []byte
	}{
		{"太短", []byte{1, 2, 3}},
		{"未知地址族", func() []byte { b := mk4(80, [4]byte{1, 2, 3, 4}); binary.LittleEndian.PutUint16(b[0:2], 99); return b }()},
		{"端口为 0", mk4(0, [4]byte{1, 2, 3, 4})},
		{"IPv4 未指定地址", mk4(80, [4]byte{0, 0, 0, 0})},
		{"IPv6 太短", mk6(80, v6)[:20]},
		{"IPv6 未指定地址", mk6(80, [16]byte{})},
	}
	for _, tc := range badCases {
		if _, _, err := ParseOriginalDstSockaddr(tc.raw); !errors.Is(err, ErrOriginalDstUnavailable) {
			t.Errorf("%s: err=%v，应包裹 ErrOriginalDstUnavailable", tc.name, err)
		}
	}
	// 本机目标判定（透明代理拒绝环回/未指定/链路本地/组播）。
	for _, h := range []string{"127.0.0.1", "127.8.8.8", "::1", "0.0.0.0", "169.254.1.1", "224.0.0.1", "fe80::1", "ff02::1"} {
		if !isLocalOnlyTarget(h) {
			t.Errorf("%s 应判定为本机/不可转发目标", h)
		}
	}
	// 黑名单去重：同一地址只保留一项（审计/维护避免重复项）。
	seenMeta := map[string]bool{}
	for _, m := range cloudMetadataIPs {
		if m == nil {
			continue
		}
		if seenMeta[m.String()] {
			t.Errorf("cloudMetadataIPs 重复项: %s", m.String())
		}
		seenMeta[m.String()] = true
	}
	// 云元数据地址黑名单（task-20 加固）：链路本地已覆盖，另补阿里云/ECS/Oracle/AWS IPv6 等非链路本地地址。
	for _, h := range []string{
		"169.254.169.254", "169.254.170.2", "100.100.100.200", "192.0.0.192", "fd00:ec2::254",
	} {
		if !isLocalOnlyTarget(h) {
			t.Errorf("云元数据地址 %s 应被拒绝", h)
		}
		if !isCloudMetadataTarget(net.ParseIP(h)) {
			t.Errorf("isCloudMetadataTarget(%s) 应为 true", h)
		}
	}
	for _, h := range []string{"203.0.113.9", "93.184.216.34", "2001:db8::1", "10.0.0.5", "100.100.100.201", "fd00:ec2::253", "192.0.0.193"} {
		if isLocalOnlyTarget(h) {
			t.Errorf("%s 不应判定为本机/元数据目标", h)
		}
	}
}

// TestOriginalDstOnPlainConnection：普通直连（未经 nftables REDIRECT）的 SO_ORIGINAL_DST 行为：
// 内核/conntrack 可能返回"当前目的地址"（环回），也可能返回不可用错误；无论如何，透明代理的 isLocalOnlyTarget
// 会把环回/未指定目标拒绝（直连透明端口不会成为转向宿主本地服务的跳板）。这里断言两种合法结果之一。
func TestOriginalDstOnPlainConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run.Go(ctx, "accept-once", func(ctx context.Context) error {
		c, err := ln.Accept()
		if err != nil {
			return nil
		}
		accepted <- c
		return nil
	}, nil)
	c, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	sc := (<-accepted).(*net.TCPConn)
	defer sc.Close()
	host, port, err := OriginalDst(sc)
	switch {
	case err != nil:
		if !errors.Is(err, ErrOriginalDstUnavailable) {
			t.Fatalf("普通连接 SO_ORIGINAL_DST 错误应包裹 ErrOriginalDstUnavailable，实际: %v", err)
		}
	case !isLocalOnlyTarget(host):
		t.Fatalf("普通直连（未经重定向）若返回目标，应为本地环回地址（将被透明代理拒绝），实际 %s:%d", host, port)
	}
	if _, _, err := OriginalDst(nil); !errors.Is(err, ErrOriginalDstUnavailable) {
		t.Errorf("nil 连接应返回 ErrOriginalDstUnavailable: %v", err)
	}
}

// TestEgressProxyTransparentTunnel 单测透明代理实现（注入原始目标解析器，不依赖 veth/nft）：
// 原始目标恢复 → DialContext 拨号 → 双向隧道 → 按 (task,host,port) 聚合；解析失败/本机目标拒绝；拨号失败也计 1 次请求。
func TestEgressProxyTransparentTunnel(t *testing.T) {
	// 回显上游：读到 EOF 或一行后回复 "echo:"+内容。
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	echoAddr := echoLn.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run.Go(ctx, "echo-upstream", func(ctx context.Context) error {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return nil
			}
			run.Go(ctx, "echo-conn", func(ctx context.Context) error {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				buf := make([]byte, 256)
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
	var resolveCalls atomic.Int64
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
				return nil, fmt.Errorf("意外原始目标 %s", addr)
			}
			return net.DialTimeout("tcp", echoAddr, 2*time.Second)
		},
	})
	// 第 1 条连接正常隧道；第 2 条解析失败；第 3 条解析为本机环回（应拒绝）；第 4 条解析为不可达目标（拨号失败仍计 1 次请求）。
	resolve := func(c *net.TCPConn) (string, int, error) {
		n := resolveCalls.Add(1)
		switch n {
		case 1:
			return "203.0.113.9", 443, nil
		case 2:
			return "", 0, errors.New("无原始目标")
		case 3:
			return "127.0.0.1", 80, nil
		default:
			return "198.51.100.7", 8080, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveDone := make(chan error, 1)
	run.Go(ctx, "transparent-serve", func(ctx context.Context) error {
		serveDone <- proxy.serveTaskTransparent(ctx, "task-t", ln, resolve)
		return nil
	}, nil)
	// 等待服务就绪（listener 已绑定；Accept 在 goroutine 中；直接连接即可）。
	addr := ln.Addr().String()
	call := func(payload string) string {
		t.Helper()
		c, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatalf("连接透明代理失败: %v", err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := c.Write([]byte(payload)); err != nil {
			t.Fatalf("写入失败: %v", err)
		}
		buf := make([]byte, 256)
		n, _ := c.Read(buf)
		return string(buf[:n])
	}
	if got := call("ping"); got != "echo:ping" {
		t.Fatalf("透明隧道回显 = %q，期望 echo:ping", got)
	}
	// 第 2/3 条：连接被拒绝并关闭（读返回 EOF，无回显）。
	if got := call("x"); got != "" {
		t.Errorf("解析失败/本机目标连接应被关闭，实际读到 %q", got)
	}
	if got := call("y"); got != "" {
		t.Errorf("本机目标连接应被关闭，实际读到 %q", got)
	}
	// 第 4 条：拨号失败（DialContext 对非 203.0.113.9:443 返回错误）→ 也记录 1 次请求（字节 0）。
	if got := call("z"); got != "" {
		t.Errorf("拨号失败连接应被关闭，实际读到 %q", got)
	}
	// 轮询 flush 拿到记录（等到第 4 条的记录落定）。
	deadline := time.Now().Add(3 * time.Second)
	var recs []EgressRecord
	for {
		mu.Lock()
		recs = append([]EgressRecord(nil), flushed...)
		mu.Unlock()
		if len(recs) >= 2 || time.Now().After(deadline) {
			break
		}
		_ = proxy.FlushNow(ctx)
		time.Sleep(20 * time.Millisecond)
	}
	_ = proxy.FlushNow(ctx)
	mu.Lock()
	recs = append([]EgressRecord(nil), flushed...)
	dialedCopy := append([]string(nil), dialed...)
	mu.Unlock()
	byKey := map[string]EgressRecord{}
	for _, r := range recs {
		byKey[r.Host+":"+fmt.Sprint(r.Port)] = r
	}
	okRec, ok := byKey["203.0.113.9:443"]
	if !ok {
		t.Fatalf("缺少成功隧道的聚合记录: %+v", recs)
	}
	if okRec.TaskID != "task-t" || okRec.RequestCount != 1 || okRec.BytesOut < int64(len("ping")) || okRec.BytesIn < int64(len("echo:ping")) {
		t.Errorf("透明隧道聚合记录异常: %+v", okRec)
	}
	failRec, ok := byKey["198.51.100.7:8080"]
	if !ok {
		t.Fatalf("拨号失败也应记录 1 次请求: %+v", recs)
	}
	if failRec.RequestCount != 1 || failRec.BytesOut != 0 || failRec.BytesIn != 0 {
		t.Errorf("拨号失败记录异常: %+v", failRec)
	}
	if _, bad := byKey["127.0.0.1:80"]; bad {
		t.Error("本机目标不应被拨号/记录")
	}
	// 只应拨号成功目标的原始地址；解析失败/本机目标/拨号失败均不得拨号。
	for _, d := range dialedCopy {
		if d != "203.0.113.9:443" && d != "198.51.100.7:8080" {
			t.Errorf("拨号了不应拨号的目标: %q", d)
		}
	}
	if len(dialedCopy) != 2 {
		t.Errorf("拨号次数 = %d，期望 2（成功 + 拨号失败目标）: %v", len(dialedCopy), dialedCopy)
	}
	// 关闭：ctx 取消 → 服务返回 nil。
	cancel()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Errorf("ServeTaskTransparent 关闭应返回 nil: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeTaskTransparent 未在 ctx 取消后退出")
	}
}

// TestEgressProxyTransparentImmediateFirstPacket 是 ServeTaskTransparent 的"首包"回归用例：
// 客户端连接后**立即**一次性写入 16KiB 首包（不等任何握手/读），上游读满后回 ack；验证透明代理不丢首包、
// 不因 Accept 前数据已到达而阻塞/截断，字节计数包含首包。真实网络路径（guest 连接后立即写 payload）另见
// TestIntegrationNetVethNftRedirect / TestRuntimeRealSandboxNetworkRedirect。
func TestEgressProxyTransparentImmediateFirstPacket(t *testing.T) {
	const n = 16 * 1024
	payload := make([]byte, n)
	for i := range payload {
		payload[i] = byte('a' + i%26)
	}
	ack := fmt.Sprintf("ack:%d", n)
	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upLn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run.Go(ctx, "first-packet-upstream", func(ctx context.Context) error {
		c, err := upLn.Accept()
		if err != nil {
			return nil
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, n)
		if _, rerr := io.ReadFull(c, buf); rerr != nil {
			return nil
		}
		_, _ = c.Write([]byte(ack))
		return nil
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
			return net.DialTimeout("tcp", upLn.Addr().String(), 2*time.Second)
		},
	})
	resolve := func(c *net.TCPConn) (string, int, error) { return "203.0.113.11", 8443, nil }
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveDone := make(chan error, 1)
	run.Go(ctx, "first-packet-serve", func(ctx context.Context) error {
		serveDone <- proxy.serveTaskTransparent(ctx, "task-fp", ln, resolve)
		return nil
	}, nil)
	c, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("连接透明代理失败: %v", err)
	}
	_ = c.SetDeadline(time.Now().Add(6 * time.Second))
	// 首包：连接建立后立即一次写出整个 16KiB（不等回显、无分片 sleep）。
	if _, werr := c.Write(payload); werr != nil {
		t.Fatalf("写入首包失败: %v", werr)
	}
	got := make([]byte, len(ack))
	if _, rerr := io.ReadFull(c, got); rerr != nil {
		t.Fatalf("读取 ack 失败（首包可能丢失/代理阻塞）: %v", rerr)
	}
	if string(got) != ack {
		t.Fatalf("ack = %q，期望 %q", got, ack)
	}
	_ = c.Close()
	deadline := time.Now().Add(3 * time.Second)
	var recs []EgressRecord
	for {
		_ = proxy.FlushNow(ctx)
		mu.Lock()
		recs = append([]EgressRecord(nil), flushed...)
		mu.Unlock()
		if len(recs) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(recs) != 1 {
		t.Fatalf("应恰有 1 条首包隧道聚合记录，实际 %+v", recs)
	}
	rec := recs[0]
	if rec.TaskID != "task-fp" || rec.Host != "203.0.113.11" || rec.Port != 8443 || rec.RequestCount != 1 {
		t.Errorf("首包隧道聚合记录异常: %+v", rec)
	}
	if rec.BytesOut < int64(n) {
		t.Errorf("BytesOut = %d，应至少包含 16KiB 首包（%d）", rec.BytesOut, n)
	}
	if rec.BytesIn < int64(len(ack)) {
		t.Errorf("BytesIn = %d，应包含 ack（%d）", rec.BytesIn, len(ack))
	}
	mu.Lock()
	d := append([]string(nil), dialed...)
	mu.Unlock()
	if len(d) != 1 || d[0] != "203.0.113.11:8443" {
		t.Errorf("拨号目标异常（应为 SO_ORIGINAL_DST 恢复的原始目标）: %v", d)
	}
	cancel()
	select {
	case <-serveDone:
	case <-time.After(5 * time.Second):
		t.Fatal("透明代理未在取消后退出")
	}
}

//
// ---- 孤儿网络对象清理（崩溃残留 veth/nft）单测 ----
//

// fakeNetState 是 CleanupOrphanNetworks 的 fake runner（NetRunner + Output）：按行维护 live veth/nft 对象，
// 删除命令会同步更新状态（便于验证幂等/二次扫描为空），并记录所有命令供断言。
type fakeNetState struct {
	mu          sync.Mutex
	vethLines   []string
	nftLines    []string
	cmds        []NetCommand
	outCmds     []NetCommand
	listVethErr error
	listNFTErr  error
	runErr      map[string]error
}

func (f *fakeNetState) listVethCmd() string {
	return (NetCommand{Name: "ip", Args: []string{"-o", "link", "show", "type", "veth"}}).String()
}
func (f *fakeNetState) listNFTCmd() string {
	return (NetCommand{Name: "nft", Args: []string{"list", "tables"}}).String()
}

func (f *fakeNetState) Output(ctx context.Context, cmd NetCommand) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outCmds = append(f.outCmds, cmd)
	switch cmd.String() {
	case f.listVethCmd():
		if f.listVethErr != nil {
			return "", f.listVethErr
		}
		return strings.Join(f.vethLines, "\n") + "\n", nil
	case f.listNFTCmd():
		if f.listNFTErr != nil {
			return "", f.listNFTErr
		}
		return strings.Join(f.nftLines, "\n") + "\n", nil
	default:
		return "", fmt.Errorf("未预期的扫描命令: %s", cmd.String())
	}
}

func (f *fakeNetState) Run(ctx context.Context, cmd NetCommand) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, cmd)
	if err := f.runErr[cmd.String()]; err != nil {
		return err
	}
	switch cmd.Name {
	case "nft":
		if len(cmd.Args) >= 4 && cmd.Args[0] == "delete" && cmd.Args[1] == "table" && cmd.Args[2] == "inet" {
			target := "table inet " + cmd.Args[3]
			kept := make([]string, 0, len(f.nftLines))
			found := false
			for _, l := range f.nftLines {
				if strings.TrimSpace(l) == target {
					found = true
					continue
				}
				kept = append(kept, l)
			}
			if !found {
				return fmt.Errorf("Error: Could not process rule: No such file or directory")
			}
			f.nftLines = kept
			return nil
		}
	case "ip":
		if len(cmd.Args) >= 3 && cmd.Args[0] == "link" && cmd.Args[1] == "del" {
			name := cmd.Args[2]
			kept := make([]string, 0, len(f.vethLines))
			found := false
			for _, l := range f.vethLines {
				// 行形如 "3: zeokeel-h0000@zeokeel-g0000: <...>"；按 ": <name>@" 或 ": <name>:" 匹配接口名。
				if strings.Contains(l, ": "+name+"@") || strings.Contains(l, ": "+name+":") {
					found = true
					continue
				}
				kept = append(kept, l)
			}
			if !found {
				return fmt.Errorf("Cannot find device %q", name)
			}
			f.vethLines = kept
			return nil
		}
	}
	return nil
}

func (f *fakeNetState) cmdStrings() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.cmds))
	for _, c := range f.cmds {
		out = append(out, c.String())
	}
	return out
}

func (f *fakeNetState) outCmdStrings() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.outCmds))
	for _, c := range f.outCmds {
		out = append(out, c.String())
	}
	return out
}

func newFakeNetState() *fakeNetState {
	return &fakeNetState{
		vethLines: []string{
			"1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN mode DEFAULT group default qlen 1000",
			"2: eth0@if3: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP mode DEFAULT group default",
			"3: zeokeel-h0000@zeokeel-g0000: <BROADCAST,MULTICAST> mtu 1500 qdisc noop state DOWN mode DEFAULT group default qlen 1000",
			"4: zeokeel-g0000@zeokeel-h0000: <BROADCAST,MULTICAST> mtu 1500 qdisc noop state DOWN mode DEFAULT group default qlen 1000",
			"5: zeokeel-h00f0@if9: <BROADCAST,MULTICAST> mtu 1500 qdisc noop state DOWN mode DEFAULT group default qlen 1000",
			"6: zeokeel-hnt00f0@zeokeel-gnt00f0: <BROADCAST,MULTICAST> mtu 1500 qdisc noop state DOWN mode DEFAULT group default qlen 1000",
			"7: zeokeel-gnt00f0@zeokeel-hnt00f0: <BROADCAST,MULTICAST> mtu 1500 qdisc noop state DOWN mode DEFAULT group default qlen 1000",
			"8: zeokeel-hzzzz@zeokeel-gzzzz: <BROADCAST,MULTICAST> mtu 1500 qdisc noop state DOWN mode DEFAULT group default qlen 1000",
			"9: zeokeel-h00f2@zeokeel-g00f2: <BROADCAST,MULTICAST> mtu 1500 qdisc noop state DOWN mode DEFAULT group default qlen 1000",
			"10: zeokeel-g00f2@zeokeel-h00f2: <BROADCAST,MULTICAST> mtu 1500 qdisc noop state DOWN mode DEFAULT group default qlen 1000",
		},
		nftLines: []string{
			"table inet zeokeel_0000",
			"table inet zeokeel_00f0",
			"table inet zeokeel_nt_00f0",
			"table inet zeokeel_00f2",
			"table inet zeokeel_keep",
			"table ip zeokeel_0001",
			"table inet other",
		},
	}
}

// TestCleanupOrphanNetworks 覆盖孤儿清理的核心安全性质（fake runner）：
//   - 默认标签只匹配锚定的 zeokeel-[hg][0-9a-f]{4} / inet zeokeel_[0-9a-f]{4}；带标签 nt 的 zeokeel-hnt* / zeokeel_nt_*、
//     非法/无关名（zeokeel-hzzzz、zeokeel_keep、other、ip 族表）一律不删；
//   - 带标签 nt 只匹配 nt 对象，不删默认/其它前缀；
//   - keep（含 veth 配对端）保护活动规划对应对象；
//   - 先删 nft 表再删 veth；重复调用幂等（第二次为空、无新删除命令）；"已不存在"忽略；
//   - 列表失败/删除失败错误合并上报但不阻断其它清理；runner 不支持 Output / nil 报错。
func TestCleanupOrphanNetworks(t *testing.T) {
	ctx := context.Background()
	defaultWants := []string{"zeokeel-h0000", "zeokeel-g0000", "zeokeel-h00f0"}
	for _, name := range []string{"zeokeel-hnt00f0", "zeokeel-gnt00f0", "zeokeel-hzzzz", "zeokeel-h00f2", "zeokeel-g00f2", "lo", "eth0"} {
		for _, w := range defaultWants {
			if name == w {
				t.Fatalf("测试数据错误: %s 同时是默认期望", name)
			}
		}
	}

	// 1) 默认标签（无 keep）：清理全部默认对象 0000/00f0/00f2，不碰 nt/zzzz/keep/other/ip 族。
	st := newFakeNetState()
	rep, err := CleanupOrphanNetworks(ctx, st, "")
	if err != nil {
		t.Fatalf("默认清理失败: %v", err)
	}
	assertSlices := func(label string, got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s = %v，期望 %v", label, got, want)
			return
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s = %v，期望 %v", label, got, want)
				return
			}
		}
	}
	assertSlices("默认清理 veth", rep.Veths, []string{"zeokeel-h0000", "zeokeel-g0000", "zeokeel-h00f0", "zeokeel-h00f2", "zeokeel-g00f2"})
	assertSlices("默认清理 nft 表", rep.NFTTables, []string{"zeokeel_0000", "zeokeel_00f0", "zeokeel_00f2"})
	// 先 nft 后 veth。
	cmds := st.cmdStrings()
	wantCmds := []string{
		"nft delete table inet zeokeel_0000",
		"nft delete table inet zeokeel_00f0",
		"nft delete table inet zeokeel_00f2",
		"ip link del zeokeel-h0000",
		"ip link del zeokeel-g0000",
		"ip link del zeokeel-h00f0",
		"ip link del zeokeel-h00f2",
		"ip link del zeokeel-g00f2",
	}
	assertSlices("默认清理命令", cmds, wantCmds)
	// 扫描命令：先列 nft 表再列 veth（随后先删表再删 veth）。
	assertSlices("扫描命令", st.outCmdStrings(), []string{"nft list tables", "ip -o link show type veth"})
	// 状态：nt/zzzz/keep/other/ip 族保留；默认 0000/00f0/00f2 已删。
	remaining := strings.Join(st.vethLines, "\n") + "\n" + strings.Join(st.nftLines, "\n")
	for _, wantKept := range []string{"zeokeel-hnt00f0", "zeokeel-gnt00f0", "zeokeel-hzzzz", "zeokeel_nt_00f0", "zeokeel_keep", "table ip zeokeel_0001", "table inet other"} {
		if !strings.Contains(remaining, wantKept) {
			t.Errorf("不应删除 %q；剩余:\n%s", wantKept, remaining)
		}
	}
	for _, wantGone := range []string{"zeokeel-h0000", "zeokeel-g0000", "zeokeel-h00f0", "zeokeel-h00f2", "zeokeel-g00f2", "table inet zeokeel_0000", "table inet zeokeel_00f0", "table inet zeokeel_00f2"} {
		if strings.Contains(remaining, wantGone) {
			t.Errorf("应删除 %q；剩余:\n%s", wantGone, remaining)
		}
	}
	// 2) 幂等：再次默认清理 → 无对象、无新删除命令。
	beforeCmds := len(st.cmdStrings())
	rep, err = CleanupOrphanNetworks(ctx, st, "")
	if err != nil || !rep.Empty() {
		t.Errorf("二次清理应无对象: rep=%+v err=%v", rep, err)
	}
	if got := len(st.cmdStrings()); got != beforeCmds {
		t.Errorf("幂等清理不应产生删除命令: %d → %d", beforeCmds, got)
	}
	thirdCmds := len(st.cmdStrings())
	rep, err = CleanupOrphanNetworks(ctx, st, "")
	if err != nil || !rep.Empty() {
		t.Errorf("第三次清理应无对象: rep=%+v err=%v", rep, err)
	}
	if got := len(st.cmdStrings()); got != thirdCmds {
		t.Errorf("幂等清理不应产生删除命令: %d → %d", thirdCmds, got)
	}

	// 3) keep：默认标签下保留 keep 主机侧（自动连同配对端 guest + 对应表）→ 仅清 0000；不误删 00f0 之外的 keep 对象。
	stKeep := newFakeNetState()
	rep, err = CleanupOrphanNetworks(ctx, stKeep, "", "zeokeel-h00f2", "zeokeel_00f2")
	if err != nil {
		t.Fatalf("keep 清理失败: %v", err)
	}
	assertSlices("keep veth", rep.Veths, []string{"zeokeel-h0000", "zeokeel-g0000", "zeokeel-h00f0"})
	assertSlices("keep nft 表", rep.NFTTables, []string{"zeokeel_0000", "zeokeel_00f0"})
	remainingKeep := strings.Join(stKeep.vethLines, "\n") + "\n" + strings.Join(stKeep.nftLines, "\n")
	for _, wantKept := range []string{"zeokeel-h00f2", "zeokeel-g00f2", "table inet zeokeel_00f2"} {
		if !strings.Contains(remainingKeep, wantKept) {
			t.Errorf("keep 对象 %q 不应被删除", wantKept)
		}
	}

	// 4) 带标签 nt：只清 nt 的 00f0；默认 0000/00f0/00f2 与 zzzz 全部保留。
	stTag := newFakeNetState()
	rep, err = CleanupOrphanNetworks(ctx, stTag, "Nt!") // 规范化 → nt
	if err != nil {
		t.Fatalf("nt 清理失败: %v", err)
	}
	assertSlices("nt veth", rep.Veths, []string{"zeokeel-hnt00f0", "zeokeel-gnt00f0"})
	assertSlices("nt nft 表", rep.NFTTables, []string{"zeokeel_nt_00f0"})
	remainingTag := strings.Join(stTag.vethLines, "\n") + "\n" + strings.Join(stTag.nftLines, "\n")
	for _, wantKept := range []string{"zeokeel-h0000", "zeokeel-g0000", "zeokeel-h00f0", "zeokeel-hzzzz", "table inet zeokeel_0000", "table inet zeokeel_00f0", "table inet zeokeel_keep"} {
		if !strings.Contains(remainingTag, wantKept) {
			t.Errorf("nt 清理不应删除 %q", wantKept)
		}
	}
	for _, wantGone := range []string{"zeokeel-hnt00f0", "zeokeel-gnt00f0", "table inet zeokeel_nt_00f0"} {
		if strings.Contains(remainingTag, wantGone) {
			t.Errorf("nt 清理应删除 %q", wantGone)
		}
	}

	// 5) 列表失败：nft list 失败仍清理 veth；错误合并返回。
	stErr := newFakeNetState()
	stErr.listNFTErr = errors.New("permission denied")
	rep, err = CleanupOrphanNetworks(ctx, stErr, "")
	if err == nil || !strings.Contains(err.Error(), "列出 nft 表失败") {
		t.Errorf("nft 列表失败应返回错误: %v", err)
	}
	if len(rep.Veths) == 0 || !strings.Contains(strings.Join(stErr.cmdStrings(), " | "), "ip link del zeokeel-h0000") {
		t.Errorf("nft 列表失败时仍应清理 veth: rep=%+v cmds=%v", rep, stErr.cmdStrings())
	}
	// 两个列表都失败 → 两个错误都在。
	stErr2 := newFakeNetState()
	stErr2.listNFTErr = errors.New("nft missing")
	stErr2.listVethErr = errors.New("ip missing")
	if _, err := CleanupOrphanNetworks(ctx, stErr2, ""); err == nil || !strings.Contains(err.Error(), "列出 nft 表失败") || !strings.Contains(err.Error(), "列出宿主 veth 失败") {
		t.Errorf("双列表失败应合并两个错误: %v", err)
	}
	// 6) 删除失败（非 not-found）：上报错误，但继续尝试其余清理。
	stRunErr := newFakeNetState()
	stRunErr.runErr = map[string]error{"nft delete table inet zeokeel_0000": errors.New("permission denied")}
	rep, err = CleanupOrphanNetworks(ctx, stRunErr, "")
	if err == nil || !strings.Contains(err.Error(), "删除孤儿 nft 表 zeokeel_0000 失败") {
		t.Errorf("非 not-found 删除失败应上报: %v", err)
	}
	if !strings.Contains(strings.Join(stRunErr.cmdStrings(), " | "), "ip link del zeokeel-h0000") {
		t.Errorf("删除失败后仍应继续清理其余对象: %v", stRunErr.cmdStrings())
	}
	if len(rep.Veths) == 0 || len(rep.NFTTables) == 0 {
		t.Errorf("report 应列出发现对象: %+v", rep)
	}
	// 7) not-found 类错误（并发/重复清理）忽略：模拟删除时对象已被删。
	stGone := newFakeNetState()
	stGone.runErr = map[string]error{
		"nft delete table inet zeokeel_0000": errors.New("Error: Could not process rule: No such file or directory"),
		"ip link del zeokeel-h0000":          errors.New(`Cannot find device "zeokeel-h0000"`),
	}
	if _, err := CleanupOrphanNetworks(ctx, stGone, ""); err != nil {
		t.Errorf("not-found 类删除错误应忽略: %v", err)
	}
	// 8) runner 不支持 Output / nil：报错不 panic。
	if _, err := CleanupOrphanNetworks(ctx, &fakeNetRunner{}, ""); err == nil || !strings.Contains(err.Error(), "不支持读取命令输出") {
		t.Errorf("不支持 Output 的 runner 应报错: %v", err)
	}
	if _, err := CleanupOrphanNetworks(ctx, nil, ""); err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Errorf("nil runner 应报错: %v", err)
	}
}
