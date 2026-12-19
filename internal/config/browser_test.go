package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// browser.extension_key_file：浏览器插件签名私钥（企业统一部署，ADR-475）；可经环境变量设置，日志与诊断输出中脱敏。
func TestLoad_BrowserExtensionKeyFile(t *testing.T) {
	env := []string{
		"ZEOKEEL_SERVER__PUBLIC_URL=https://zeokeel.example.com",
		"ZEOKEEL_DATABASE__URL=postgres://zeokeel_runtime@db:5432/zeokeel",
		"ZEOKEEL_DATABASE__MIGRATOR_URL=postgres://zeokeel_migrator@db:5432/zeokeel",
		"ZEOKEEL_SECURITY__KEK_FILE=/run/secrets/kek",
		"ZEOKEEL_BROWSER__EXTENSION_KEY_FILE=/run/secrets/ext_key",
	}
	c, err := Load(Options{Environ: env, DefaultPath: "/nonexistent"})
	require.NoError(t, err)
	assert.Equal(t, "/run/secrets/ext_key", c.Browser.ExtensionKeyFile)
	assert.NotContains(t, c.String(), "/run/secrets/ext_key")
	assert.Equal(t, RedactedValue, c.Redacted()["browser"].(map[string]any)["extension_key_file"])
}
