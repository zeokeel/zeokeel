package main

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// doctor 的 egress-subnet 检查（ADR-249）：网段被本机网卡占用、端口池被占用时给业务化处置。
func TestCheckRuntimeNetConflicts(t *testing.T) {
	cfg, _ := sandbox.ParseNetworkConfig("", "")
	state, detail := checkRuntimeNetConflicts(cfg, nil, nil)
	assert.Equal(t, "ok", state)
	assert.Contains(t, detail, "10.200.0.0/16")
	assert.Contains(t, detail, "20000-29999")
	assert.Contains(t, detail, "5000")

	// 公司内网 / docker 网桥占用了网段：error，处置是改 runtime.egress.subnet
	state, detail = checkRuntimeNetConflicts(cfg, []sandbox.IfaceAddr{{Name: "docker0", Prefix: netip.MustParsePrefix("10.200.8.1/24")}}, nil)
	assert.Equal(t, "error", state)
	assert.Contains(t, detail, "docker0")
	assert.Contains(t, detail, "runtime.egress.subnet")

	// zeokeel 会话网卡在用同一网段：可能是本实例，也可能是同机另一实例 → warn
	state, detail = checkRuntimeNetConflicts(cfg, []sandbox.IfaceAddr{{Name: "zeokeel-h0000", Prefix: netip.MustParsePrefix("10.200.0.1/30")}},
		[]netip.AddrPort{netip.MustParseAddrPort("10.200.0.1:20000")})
	assert.Equal(t, "warn", state)
	assert.Contains(t, detail, "同一台机器")
	assert.Contains(t, detail, "互不重叠")

	// 端口池被其它程序占用：warn，处置是改 runtime.egress.port_range
	state, detail = checkRuntimeNetConflicts(cfg, nil, []netip.AddrPort{netip.MustParseAddrPort("0.0.0.0:20005")})
	assert.Equal(t, "warn", state)
	assert.Contains(t, detail, "0.0.0.0:20005")
	assert.Contains(t, detail, "runtime.egress.port_range")
}
