package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 沙箱软件源（第 20.9.1 节，ADR-417、ADR-418）：
//   - 基础镜像在 /usr/local/lib/node_modules/npm/npmrc、/etc/pip.conf、/etc/uv/uv.toml 写好默认国内源；
//   - 平台每次在沙箱执行命令时按平台设置注入环境变量（覆盖镜像内默认值，旧镜像同样生效）；
//   - 管理员在"运行环境 → 软件源"页修改（platform.settings.update，走人工确认），企业可改为自己的私有源。
const (
	// SettingRuntimeMirrorNPM 是 npm 源（同时用于 npx 与 corepack 下载 pnpm/yarn）。值为 http(s) 地址字符串。
	SettingRuntimeMirrorNPM = "runtime.mirror.npm_registry"
	// SettingRuntimeMirrorPyPI 是 PyPI 源（simple 索引地址，pip / uv / uvx 共用）。值为 http(s) 地址字符串。
	SettingRuntimeMirrorPyPI = "runtime.mirror.pypi_index"

	// DefaultRuntimeNPMRegistry 是默认 npm 源：npmmirror（阿里云支持的国内 npm 镜像）。
	DefaultRuntimeNPMRegistry = "https://registry.npmmirror.com"
	// DefaultRuntimePyPIIndex 是默认 PyPI 源：阿里云 PyPI 镜像（选择理由见 ADR-417）。
	DefaultRuntimePyPIIndex = "https://mirrors.aliyun.com/pypi/simple/"

	runtimeMirrorMaxLen = 512
)

// RuntimeMirrors 是沙箱内生效的软件源。字段为空表示不注入（沿用镜像内的全局配置）。
type RuntimeMirrors struct {
	NPMRegistry string `json:"npmRegistry"`
	PyPIIndex   string `json:"pypiIndex"`
}

// DefaultRuntimeMirrors 返回默认国内源（与 deploy/rootfs/build-rootfs.sh 写进镜像的默认值一致）。
func DefaultRuntimeMirrors() RuntimeMirrors {
	return RuntimeMirrors{NPMRegistry: DefaultRuntimeNPMRegistry, PyPIIndex: DefaultRuntimePyPIIndex}
}

// runtimeMirrorProblem 校验软件源地址：http/https、带主机名、不含空白与引号（会写进环境变量与配置文件）、不超过 512 字符。
// 返回空串表示合法。
func runtimeMirrorProblem(s string) string {
	if strings.TrimSpace(s) == "" {
		return "不能为空"
	}
	if len(s) > runtimeMirrorMaxLen {
		return "不能超过 512 个字符"
	}
	if strings.ContainsAny(s, " \t\r\n\"'`\\") {
		return "不能包含空格、引号或换行"
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" {
		return "必须是 http:// 或 https:// 开头的完整地址"
	}
	return ""
}

// validateRuntimeMirrorSetting 校验软件源设置（settings.go 的 validateSetting 调用）；handled=false 表示不是本组键。
func validateRuntimeMirrorSetting(key string, v any) (bool, string) {
	if key != SettingRuntimeMirrorNPM && key != SettingRuntimeMirrorPyPI {
		return false, ""
	}
	s, ok := v.(string)
	if !ok {
		return true, "必须是地址字符串"
	}
	return true, runtimeMirrorProblem(strings.TrimSpace(s))
}

// runtimeMirrorsFrom 由平台设置得到生效的软件源：未设置或值非法时取默认国内源。
func runtimeMirrorsFrom(settings map[string]json.RawMessage) RuntimeMirrors {
	out := DefaultRuntimeMirrors()
	pick := func(key string, dst *string) {
		raw, ok := settings[key]
		if !ok {
			return
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return
		}
		s = strings.TrimSpace(s)
		if runtimeMirrorProblem(s) == "" {
			*dst = s
		}
	}
	pick(SettingRuntimeMirrorNPM, &out.NPMRegistry)
	pick(SettingRuntimeMirrorPyPI, &out.PyPIIndex)
	return out
}

// injectRuntimeMirrorEnv 为沙箱命令注入软件源环境变量；调用方显式给出的同名变量优先，空值不注入。
//   - npm：NPM_CONFIG_REGISTRY（npm/npx），COREPACK_NPM_REGISTRY（corepack 下载 pnpm/yarn）；
//   - PyPI：PIP_INDEX_URL（pip），UV_DEFAULT_INDEX（uv/uvx 当前写法）与 UV_INDEX_URL（旧写法，旧版 uv 与部分脚本仍读取）。
func injectRuntimeMirrorEnv(extra []string, m RuntimeMirrors) []string {
	have := make(map[string]bool, len(extra))
	for _, kv := range extra {
		if k, _, ok := strings.Cut(kv, "="); ok {
			have[k] = true
		}
	}
	out := append([]string(nil), extra...)
	add := func(k, v string) {
		if v == "" || have[k] {
			return
		}
		out = append(out, k+"="+v)
	}
	add("NPM_CONFIG_REGISTRY", m.NPMRegistry)
	add("COREPACK_NPM_REGISTRY", m.NPMRegistry)
	add("PIP_INDEX_URL", m.PyPIIndex)
	add("UV_DEFAULT_INDEX", m.PyPIIndex)
	add("UV_INDEX_URL", m.PyPIIndex)
	return out
}

// RuntimeMirrors 读取当前生效的沙箱软件源（平台设置覆盖默认国内源）。
// 读取失败时返回默认国内源与错误（调用方记日志，不阻断命令）。
func (s *Service) RuntimeMirrors(ctx context.Context) (RuntimeMirrors, error) {
	settings := map[string]json.RawMessage{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		for _, key := range []string{SettingRuntimeMirrorNPM, SettingRuntimeMirrorPyPI} {
			raw, err := store.GetSetting(ctx, tx, key)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			settings[key] = raw
		}
		return nil
	})
	if err != nil {
		return DefaultRuntimeMirrors(), err
	}
	return runtimeMirrorsFrom(settings), nil
}
