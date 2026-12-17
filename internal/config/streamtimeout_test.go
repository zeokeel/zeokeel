package config

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// security.outbound_max_stream_timeout 未配置（或为 0）时自动取值：启用助手时 10m（生成完整应用的一次模型调用通常需要数分钟），
// 否则 30s（与非流式出站请求相同）。显式配置的值原样生效（第 15.1.2 节、第 19 章）。
func TestLoad_OutboundMaxStreamTimeoutAuto(t *testing.T) {
	missing := func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing.yaml") }
	cases := []struct {
		name string
		env  []string
		want time.Duration
	}{
		{"未启用助手", nil, 30 * time.Second},
		{"启用助手", []string{"ZEOKEEL_ASSISTANT__ENABLED=true"}, 10 * time.Minute},
		{"显式 0 等同未配置", []string{"ZEOKEEL_ASSISTANT__ENABLED=true", "ZEOKEEL_SECURITY__OUTBOUND_MAX_STREAM_TIMEOUT=0s"}, 10 * time.Minute},
		{"显式配置优先", []string{"ZEOKEEL_ASSISTANT__ENABLED=true", "ZEOKEEL_SECURITY__OUTBOUND_MAX_STREAM_TIMEOUT=45s"}, 45 * time.Second},
		{"未启用助手的显式配置", []string{"ZEOKEEL_SECURITY__OUTBOUND_MAX_STREAM_TIMEOUT=2m"}, 2 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Load(Options{Environ: append(minimalEnv(), tc.env...), DefaultPath: missing(t)})
			require.NoError(t, err)
			assert.Equal(t, tc.want, c.Security.OutboundMaxStreamTimeout)
		})
	}
}
