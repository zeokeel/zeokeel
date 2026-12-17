package sandbox

import (
	"net/netip"
	"strings"
	"testing"
)

// 会话网段与端口池可配置（ADR-249）：同机多实例与测试各用一段，不再与默认 10.200.0.0/16、20000-29999 冲突。

func TestParseNetworkConfig(t *testing.T) {
	t.Parallel()
	o, err := ParseNetworkConfig("", "")
	if err != nil {
		t.Fatal(err)
	}
	if o.Subnet.String() != "10.200.0.0/16" || o.PortMin != 20000 || o.PortMax != 29999 {
		t.Fatalf("默认值 = %+v", o)
	}
	o, err = ParseNetworkConfig("172.30.4.0/22", "31000-31099")
	if err != nil {
		t.Fatal(err)
	}
	if o.Subnet.String() != "172.30.4.0/22" || o.PortMin != 31000 || o.PortMax != 31099 {
		t.Fatalf("自定义 = %+v", o)
	}
	for _, c := range []struct{ subnet, ports, want string }{
		{"10.200.0.0/8", "", "前缀长度"},
		{"10.200.0.0/25", "", "前缀长度"},
		{"fd00::/16", "", "IPv4"},
		{"10.200.1.0/16", "", "网络地址"},
		{"bad", "", "网段"},
		{"", "30000", "端口池"},
		{"", "30000-29999", "端口池"},
		{"", "0-100", "端口池"},
		{"", "65000-65536", "端口池"},
		{"", "30000-30000", "至少"},
	} {
		if _, err := ParseNetworkConfig(c.subnet, c.ports); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("ParseNetworkConfig(%q,%q) 错误 = %v，应包含 %q", c.subnet, c.ports, err, c.want)
		}
	}
}

func TestNetworkAllocatorSubnet(t *testing.T) {
	t.Parallel()
	// /22 = 256 个 /30 块；端口 100 个 = 50 对 → 容量 50
	a := NewNetworkAllocator(&NetworkOptions{Subnet: netip.MustParsePrefix("172.30.4.0/22"), PortMin: 31000, PortMax: 31099})
	if a.Capacity() != 50 {
		t.Fatalf("容量 = %d，期望 50", a.Capacity())
	}
	p, err := a.Allocate("rt-a")
	if err != nil {
		t.Fatal(err)
	}
	if p.HostIP != "172.30.4.1" || p.GuestIP != "172.30.4.2" || p.ProxyPort != 31000 || p.TransparentPort != 31001 {
		t.Fatalf("首块规划 = %+v", p)
	}
	for i := 1; i < 64; i++ {
		_, _ = a.Allocate("x" + string(rune('A'+i)))
	}
	// 第 65 块（序号 64）跨到下一个 /24：172.30.5.1；容量 50 内只到序号 49，换一个端口更大的分配器验证跨段
	b := NewNetworkAllocator(&NetworkOptions{Subnet: netip.MustParsePrefix("172.30.4.0/22"), PortMin: 40000, PortMax: 40999})
	if b.Capacity() != 256 {
		t.Fatalf("块数限制容量 = %d，期望 256", b.Capacity())
	}
	var last *NetPlan
	for i := 0; i < 65; i++ {
		last, err = b.Allocate("b" + strings.Repeat("x", i))
		if err != nil {
			t.Fatal(err)
		}
	}
	if last.HostIP != "172.30.5.1" {
		t.Fatalf("序号 64 的网关 = %s，期望 172.30.5.1", last.HostIP)
	}
	// /24 = 64 块
	c := NewNetworkAllocator(&NetworkOptions{Subnet: netip.MustParsePrefix("10.201.7.0/24")})
	if c.Capacity() != 64 {
		t.Fatalf("/24 容量 = %d，期望 64", c.Capacity())
	}
	if p, _ := c.Allocate("c"); p.HostIP != "10.201.7.1" {
		t.Fatalf("/24 首块 = %s", p.HostIP)
	}
	if got := c.Subnet().String(); got != "10.201.7.0/24" {
		t.Fatalf("Subnet() = %s", got)
	}
	if got := NewNetworkAllocator(nil).Subnet().String(); got != "10.200.0.0/16" {
		t.Fatalf("默认 Subnet() = %s", got)
	}
}

func TestEgressDenyPolicyForSubnet(t *testing.T) {
	t.Parallel()
	p := DefaultEgressDenyPolicyFor(netip.MustParsePrefix("172.30.4.0/22"))
	p.hostIface = false
	if !p.Denied(netip.MustParseAddr("172.30.5.9"), 31000) {
		t.Error("配置的沙箱网段应拒绝")
	}
	if p.Denied(netip.MustParseAddr("10.200.0.5"), 443) {
		t.Error("改了网段后 10.200.0.0/16 不再属于沙箱网段，不应拒绝（可能是企业内网）")
	}
	if !p.Denied(netip.MustParseAddr("127.0.0.1"), 80) {
		t.Error("环回仍须拒绝")
	}
}

func TestCheckNetworkConflicts(t *testing.T) {
	t.Parallel()
	subnet := netip.MustParsePrefix("10.200.0.0/16")
	ifaces := []IfaceAddr{
		{Name: "eth0", Prefix: netip.MustParsePrefix("192.168.1.10/24")},
		{Name: "zeokeel-h0000", Prefix: netip.MustParsePrefix("10.200.0.1/30")},
		{Name: "docker0", Prefix: netip.MustParsePrefix("10.200.8.1/24")},
		{Name: "lo", Prefix: netip.MustParsePrefix("127.0.0.1/8")},
	}
	listens := []netip.AddrPort{
		netip.MustParseAddrPort("0.0.0.0:8080"),
		netip.MustParseAddrPort("0.0.0.0:20005"),
		netip.MustParseAddrPort("10.200.0.1:20000"),
		netip.MustParseAddrPort("127.0.0.1:29999"),
	}
	cs := CheckNetworkConflicts(subnet, 20000, 29999, ifaces, listens)
	var kinds []string
	for _, c := range cs {
		kinds = append(kinds, c.Kind+":"+c.What)
	}
	want := []string{"subnet-foreign:docker0", "subnet-sandbox:zeokeel-h0000", "port:0.0.0.0:20005", "port:127.0.0.1:29999", "port-sandbox:10.200.0.1:20000"}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("冲突 = %v，期望 %v", kinds, want)
	}
	// 网段包含在接口网段内（接口 /8 覆盖了沙箱网段）也算冲突
	cs = CheckNetworkConflicts(subnet, 20000, 20001, []IfaceAddr{{Name: "ens3", Prefix: netip.MustParsePrefix("10.1.2.3/8")}}, nil)
	if len(cs) != 1 || cs[0].Kind != "subnet-foreign" {
		t.Fatalf("宽网段覆盖 = %+v", cs)
	}
	if cs := CheckNetworkConflicts(netip.MustParsePrefix("10.201.0.0/16"), 31000, 31999, ifaces, listens); len(cs) != 0 {
		t.Fatalf("改用独立网段与端口池后应无冲突: %+v", cs)
	}
}

func TestParseProcNetTCPListen(t *testing.T) {
	t.Parallel()
	in := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:4E20 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1 1 0000000000000000 100 0 0 10 0
   1: 0100C80A:4E21 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 2 1 0000000000000000 100 0 0 10 0
   2: 0100007F:4E22 0100007F:9C40 01 00000000:00000000 00:00000000 00000000     0        0 3 1 0000000000000000 100 0 0 10 0
`
	got := ParseProcNetTCPListen(in)
	if len(got) != 2 || got[0].String() != "127.0.0.1:20000" || got[1].String() != "10.200.0.1:20001" {
		t.Fatalf("解析 = %v（只取 LISTEN 状态 0A）", got)
	}
}
