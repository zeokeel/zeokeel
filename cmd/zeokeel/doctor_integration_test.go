package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDoctor_HealthyDeployment(t *testing.T) {
	d := sharedDeploy(t)
	out, err := runCmd(t, &deps{environ: []string{}, defaultConfigPath: "/nonexistent"}, "doctor", "--config", d.configPath)
	require.NoError(t, err, out)
	for _, want := range []string{"KEK", "附件目录", "应用快照", "files.public_url"} {
		assert.Contains(t, out, want)
	}
	assert.NotContains(t, out, "[error]")
}

func TestDoctor_WrongKEKIsError(t *testing.T) {
	d := sharedDeploy(t)
	dir := t.TempDir()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	kek := filepath.Join(dir, "kek")
	require.NoError(t, os.WriteFile(kek, []byte(base64.StdEncoding.EncodeToString(k)), 0o600))
	cfg, err := os.ReadFile(d.configPath)
	require.NoError(t, err)
	p := filepath.Join(dir, "zeokeel.yaml")
	require.NoError(t, os.WriteFile(p, bytes.ReplaceAll(cfg, []byte(d.kekFile), []byte(kek)), 0o600))

	out, err := runCmd(t, &deps{environ: []string{}, defaultConfigPath: "/nonexistent"}, "doctor", "--config", p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "错误")
	var line string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "KEK") {
			line = l
		}
	}
	assert.Contains(t, line, "error", out)
}
