package platform

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 沙箱软件源（ADR-417、ADR-418）：默认国内源；管理员可在"运行环境"页改为企业私有源，
// 平台每次在沙箱执行命令时注入 NPM_CONFIG_REGISTRY / COREPACK_NPM_REGISTRY / PIP_INDEX_URL / UV_INDEX_URL / UV_DEFAULT_INDEX。

func TestRuntimeMirrorDefaults(t *testing.T) {
	d := DefaultRuntimeMirrors()
	assert.Equal(t, "https://registry.npmmirror.com", d.NPMRegistry)
	assert.Equal(t, "https://mirrors.aliyun.com/pypi/simple/", d.PyPIIndex)
	assert.Equal(t, "runtime.mirror.npm_registry", SettingRuntimeMirrorNPM)
	assert.Equal(t, "runtime.mirror.pypi_index", SettingRuntimeMirrorPyPI)
}

func TestValidateRuntimeMirrorSetting(t *testing.T) {
	for _, key := range []string{SettingRuntimeMirrorNPM, SettingRuntimeMirrorPyPI} {
		for _, good := range []any{
			"https://registry.npmmirror.com", "https://mirrors.aliyun.com/pypi/simple/",
			"http://nexus.corp.local:8081/repository/npm-group/", "https://pypi.org/simple",
		} {
			handled, msg := validateRuntimeMirrorSetting(key, good)
			assert.True(t, handled, key)
			assert.Empty(t, msg, "%s 应接受 %v", key, good)
		}
		for _, bad := range []any{
			"", "  ", "ftp://mirror.example.com/", "registry.npmmirror.com", "https://", "https://a b.com/",
			"https://x.com/\nevil", "https://x.com/\"", 42.0, true, nil, "https://" + strings.Repeat("a", 600) + ".com/",
		} {
			handled, msg := validateRuntimeMirrorSetting(key, bad)
			assert.True(t, handled, key)
			assert.NotEmpty(t, msg, "%s 应拒绝 %#v", key, bad)
		}
	}
	handled, _ := validateRuntimeMirrorSetting("runtime.other", "x")
	assert.False(t, handled, "其他键不归本函数处理")
}

// validateSetting（settings.update 的入口）必须接入软件源校验。
func TestValidateSettingRuntimeMirror(t *testing.T) {
	require.NoError(t, validateSetting(SettingRuntimeMirrorNPM, json.RawMessage(`"https://registry.npmmirror.com"`)))
	require.Error(t, validateSetting(SettingRuntimeMirrorPyPI, json.RawMessage(`"ftp://x"`)))
	require.Error(t, validateSetting(SettingRuntimeMirrorPyPI, json.RawMessage(`123`)))
}

func TestRuntimeMirrorsFromSettings(t *testing.T) {
	assert.Equal(t, DefaultRuntimeMirrors(), runtimeMirrorsFrom(nil), "未设置取默认国内源")
	got := runtimeMirrorsFrom(map[string]json.RawMessage{
		SettingRuntimeMirrorNPM:  json.RawMessage(`"https://nexus.corp.local/npm/"`),
		SettingRuntimeMirrorPyPI: json.RawMessage(`"ftp://bad"`), // 非法值（例如手工改库）回退默认，不注入坏地址
	})
	assert.Equal(t, "https://nexus.corp.local/npm/", got.NPMRegistry)
	assert.Equal(t, DefaultRuntimeMirrors().PyPIIndex, got.PyPIIndex)
	got = runtimeMirrorsFrom(map[string]json.RawMessage{SettingRuntimeMirrorPyPI: json.RawMessage(`" https://pypi.org/simple "`)})
	assert.Equal(t, "https://pypi.org/simple", got.PyPIIndex, "首尾空白去掉")
}

func TestInjectRuntimeMirrorEnv(t *testing.T) {
	m := RuntimeMirrors{NPMRegistry: "https://npm.corp/", PyPIIndex: "https://pypi.corp/simple/"}
	env := envMap(injectRuntimeMirrorEnv([]string{"KEEP=1"}, m))
	assert.Equal(t, "1", env["KEEP"])
	assert.Equal(t, "https://npm.corp/", env["NPM_CONFIG_REGISTRY"])
	assert.Equal(t, "https://npm.corp/", env["COREPACK_NPM_REGISTRY"], "corepack 下载 pnpm/yarn 也走同一 npm 源")
	assert.Equal(t, "https://pypi.corp/simple/", env["PIP_INDEX_URL"])
	assert.Equal(t, "https://pypi.corp/simple/", env["UV_INDEX_URL"])
	assert.Equal(t, "https://pypi.corp/simple/", env["UV_DEFAULT_INDEX"])

	// 调用方显式给出的同名变量优先（例如命令型 MCP 的环境变量里自带私有源）。
	explicit := injectRuntimeMirrorEnv([]string{"NPM_CONFIG_REGISTRY=https://mine/", "PIP_INDEX_URL=https://mypypi/"}, m)
	ev := envMap(explicit)
	assert.Equal(t, "https://mine/", ev["NPM_CONFIG_REGISTRY"])
	assert.Equal(t, "https://mypypi/", ev["PIP_INDEX_URL"])
	assert.Equal(t, "https://pypi.corp/simple/", ev["UV_DEFAULT_INDEX"])
	n := 0
	for _, kv := range explicit {
		if strings.HasPrefix(kv, "NPM_CONFIG_REGISTRY=") {
			n++
		}
	}
	assert.Equal(t, 1, n, "同名变量只保留一份")

	// 空值（未知原因）不注入，沿用镜像内的全局配置。
	assert.Equal(t, []string{"A=1"}, injectRuntimeMirrorEnv([]string{"A=1"}, RuntimeMirrors{}))
}

// Node 自带的 fetch（corepack 下载 pnpm/yarn、不少用 fetch 的 MCP 服务）默认不读 HTTP(S)_PROXY；沙箱没有 DNS、只能走代理，
// 注入出网代理时同时注入 NODE_USE_ENV_PROXY=1（Node 24 起支持），否则首次运行 pnpm 报 getaddrinfo EAI_AGAIN（ADR-417 真实沙箱验证发现）。
func TestInjectRuntimeProxyEnvNodeUsesProxy(t *testing.T) {
	env := envMap(injectRuntimeProxyEnv(nil, "http://10.200.0.1:3128", ""))
	assert.Equal(t, "1", env["NODE_USE_ENV_PROXY"])
	env = envMap(injectRuntimeProxyEnv([]string{"NODE_USE_ENV_PROXY=0"}, "http://10.200.0.1:3128", ""))
	assert.Equal(t, "0", env["NODE_USE_ENV_PROXY"], "调用方显式给出的优先")
	_, ok := envMap(injectRuntimeProxyEnv(nil, "", ""))["NODE_USE_ENV_PROXY"]
	assert.False(t, ok, "没有代理时不注入")
}
