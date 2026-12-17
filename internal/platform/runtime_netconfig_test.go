package platform

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 平台测试的会话网段与端口池（ADR-249）：与默认 10.200.0.0/16、20000-29999（试用/生产实例）以及
// internal/sandbox 测试（10.201.0.0/16、21000 起）都不重叠，真实网络测试在同机有运行实例时也能通过。
const (
	testRuntimeSubnet    = "10.204.0.0/16"
	testRuntimePortRange = "34000-34999"
	testRuntimeGateway   = "10.204.0.1"
)

func useTestRuntimeNetwork(st *RuntimeSettings) {
	st.EgressSubnet = testRuntimeSubnet
	st.EgressPortRange = testRuntimePortRange
}

func TestSandboxEngineNetworkConfig(t *testing.T) {
	base := t.TempDir()
	st := DefaultRuntimeSettings()
	st.Enabled = true
	st.RootfsDir = filepath.Join(base, "rootfs")
	st.UsersDir = filepath.Join(base, "users")
	st.CgroupRoot = filepath.Join(base, "cgroup")
	st.OwnerInstance = uuid.Must(uuid.NewV7())

	def, err := NewSandboxEngine(st, nil, SandboxEngineOptions{DisableCgroup: true})
	require.NoError(t, err)
	defer func() { _ = def.Close(context.Background()) }()
	assert.Equal(t, "10.200.0.0/16", def.netAlloc.Subnet().String(), "默认保持现值")
	lo, hi := def.netAlloc.PortRange()
	assert.Equal(t, [2]int{20000, 29999}, [2]int{lo, hi})

	useTestRuntimeNetwork(&st)
	eng, err := NewSandboxEngine(st, nil, SandboxEngineOptions{DisableCgroup: true})
	require.NoError(t, err)
	defer func() { _ = eng.Close(context.Background()) }()
	assert.Equal(t, testRuntimeSubnet, eng.netAlloc.Subnet().String())
	lo, hi = eng.netAlloc.PortRange()
	assert.Equal(t, [2]int{34000, 34999}, [2]int{lo, hi})
	p, err := eng.netAlloc.Allocate("x")
	require.NoError(t, err)
	assert.Equal(t, testRuntimeGateway, p.GatewayIP)

	bad := st
	bad.EgressSubnet = "10.204.0.0/8"
	_, err = NewSandboxEngine(bad, nil, SandboxEngineOptions{DisableCgroup: true})
	assert.ErrorContains(t, err, "前缀长度")
	assert.Error(t, bad.Validate())
}
