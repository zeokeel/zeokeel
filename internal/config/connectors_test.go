package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// connectors.dir（第 23.5.1.1 节，ADR-382）。
func TestConnectorsDirDefaultAndEnv(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "/var/lib/zeokeel/connectors", c.Connectors.Dir)

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_CONNECTORS__DIR=/srv/conn"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "/srv/conn", c.Connectors.Dir)
}

func TestConnectorsDirValidate(t *testing.T) {
	_, err := Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_CONNECTORS__DIR=relative/dir"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connectors.dir")
}

// connectors.bundle：镜像内置的连接器包（ADR-492），默认 /app/connectors.tar；文件不存在时启动不导入。
func TestConnectorsBundleDefaultEnvAndValidate(t *testing.T) {
	c, err := Load(Options{Environ: minimalEnv(), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "/app/connectors.tar", c.Connectors.Bundle)

	c, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_CONNECTORS__BUNDLE=/srv/c.tar"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.NoError(t, err)
	assert.Equal(t, "/srv/c.tar", c.Connectors.Bundle)

	_, err = Load(Options{Environ: append(minimalEnv(), "ZEOKEEL_CONNECTORS__BUNDLE=c.tar"), DefaultPath: filepath.Join(t.TempDir(), "missing.yaml")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connectors.bundle")
}
