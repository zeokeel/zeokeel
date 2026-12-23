package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// zeokeel dsl validate 的输出带上结构化诊断的候选、建议与修复操作（ADR-510 "兼容" 一条）。
func TestDSLValidatePrintsSuggestions(t *testing.T) {
	dir := t.TempDir()
	_, err := writeDSLDir(filepath.Join(dir, "app"), crmSource(t, "zeokeel.com"))
	require.NoError(t, err)
	p := filepath.Join(dir, "app", "views", "customer_table.yaml")
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	src := strings.Replace(string(b), "{field: updated_at, dir: desc}", "{field: updatd_at, dir: desc}", 1)
	require.NotEqual(t, string(b), src, "样本视图应按 updated_at 排序")
	require.NoError(t, os.WriteFile(p, []byte(src), 0o600))
	var out bytes.Buffer
	require.Error(t, runDSLValidate(&out, filepath.Join(dir, "app"), ""))
	s := out.String()
	assert.Contains(t, s, "views/customer_table.yaml:", s)
	assert.Contains(t, s, "\n    可选：", s)
	assert.Contains(t, s, "\n    建议：updated_at\n", s)
	assert.Contains(t, s, "\n    修复：replace /spec/sort/0/field = \"updated_at\"\n", s)
}
