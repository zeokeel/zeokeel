package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

const scriptDoc = `apiVersion: zeokeel.com/v1
kind: Script
metadata:
  name: calc
  title: 计算
spec:
  language: javascript
  # 源码
  source: |
    function main(input) {
      return { ok: true };
    }
  timeoutMs: 500
`

func crmSource(t *testing.T, group string) []byte {
	t.Helper()
	src, err := templateSource("crm", "crm", group)
	require.NoError(t, err)
	return src
}

func TestExportPath(t *testing.T) {
	cases := map[dsl.Kind]string{
		dsl.KindApplication: "application.yaml",
		dsl.KindNavigation:  "navigation.yaml",
		dsl.KindObject:      "objects/customer.yaml",
		dsl.KindRole:        "roles/customer.yaml",
		dsl.KindWorkflow:    "workflows/customer.yaml",
		dsl.KindApproval:    "approvals/customer.yaml",
		dsl.KindAction:      "actions/customer.yaml",
		dsl.KindScript:      "scripts/customer.yaml",
		dsl.KindForm:        "forms/customer.yaml",
		dsl.KindView:        "views/customer.yaml",
		dsl.KindPrompt:      "prompts/customer.yaml",
		dsl.KindConnector:   "connectors/customer.yaml",
	}
	for k, want := range cases {
		got, err := exportPath(k, "customer")
		require.NoError(t, err, k)
		assert.Equal(t, filepath.FromSlash(want), got, k)
	}
	for _, name := range []string{"", "..", "a/b", `a\b`, ".x"} {
		_, err := exportPath(dsl.KindObject, name)
		assert.Error(t, err, name)
	}
}

func TestSplitScriptSource(t *testing.T) {
	yml, js, ok := splitScriptSource(scriptDoc, "calc")
	require.True(t, ok)
	assert.Equal(t, "function main(input) {\n  return { ok: true };\n}\n", js)
	assert.Contains(t, yml, "  sourceFile: calc.js\n")
	assert.NotContains(t, yml, "source: |")
	assert.Contains(t, yml, "# 源码", "保留注释")
	assert.Contains(t, yml, "timeoutMs: 500", "保留其余键")

	back, err := joinScriptSource(yml, func(name string) ([]byte, error) {
		require.Equal(t, "calc.js", name)
		return []byte(js), nil
	})
	require.NoError(t, err)
	docs, ds := dsl.Parse([]byte(back))
	require.False(t, ds.HasErrors(), ds)
	spec := docs[0].Value.(map[string]any)["spec"].(map[string]any)
	assert.Equal(t, js, spec["source"])
	assert.NotContains(t, spec, "sourceFile")
	assert.Equal(t, strings.Count(yml, "\n"), strings.Count(back, "\n"), "行数不变，诊断行号与文件一致")

	_, _, ok = splitScriptSource("apiVersion: zeokeel.com/v1\nkind: Script\nmetadata:\n  name: x\nspec:\n  language: javascript\n", "x")
	assert.False(t, ok, "没有 source 时保持原样")
}

func TestWriteDSLDir_AndReadBack(t *testing.T) {
	src := append(crmSource(t, "zeokeel.com"), []byte("---\n"+scriptDoc)...)
	dir := filepath.Join(t.TempDir(), "out")
	files, err := writeDSLDir(dir, src)
	require.NoError(t, err)
	assert.Contains(t, files, "application.yaml")
	assert.Contains(t, files, filepath.FromSlash("objects/customer.yaml"))
	assert.Contains(t, files, filepath.FromSlash("scripts/calc.yaml"))
	assert.Contains(t, files, filepath.FromSlash("scripts/calc.js"))
	b, err := os.ReadFile(filepath.Join(dir, "scripts", "calc.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(b), "sourceFile: calc.js")

	_, err = writeDSLDir(dir, src)
	require.Error(t, err, "目录非空时拒绝写入")
	assert.Contains(t, err.Error(), "不是空目录")

	in, err := readDSLInput(dir)
	require.NoError(t, err)
	docs, ds := dsl.Parse(in.src)
	require.False(t, ds.HasErrors(), ds)
	want, _ := dsl.Parse(src)
	require.Len(t, docs, len(want))
	assert.Equal(t, dsl.KindApplication, docs[0].Kind(), "Application 在最前")
	names := map[string]bool{}
	for _, d := range docs {
		names[string(d.Kind())+"/"+d.Name()] = true
	}
	for _, d := range want {
		assert.True(t, names[string(d.Kind())+"/"+d.Name()], d.Name())
	}
}

func TestDSLValidate(t *testing.T) {
	dir := t.TempDir()
	_, err := writeDSLDir(filepath.Join(dir, "ok"), crmSource(t, "corp.example.org"))
	require.NoError(t, err)

	var out bytes.Buffer
	require.NoError(t, runDSLValidate(&out, filepath.Join(dir, "ok"), ""), out.String())
	assert.Contains(t, out.String(), "校验通过")

	out.Reset()
	err = runDSLValidate(&out, filepath.Join(dir, "ok"), "zeokeel.com")
	require.Error(t, err, "指定 --api-group 时只接受该组名")
	assert.Contains(t, out.String(), "application.yaml:")

	out.Reset()
	require.NoError(t, runDSLValidate(&out, filepath.Join(dir, "ok"), "corp.example.org"), out.String())

	// 单个多文档文件也接受。
	single := filepath.Join(dir, "app.yaml")
	require.NoError(t, os.WriteFile(single, crmSource(t, "zeokeel.com"), 0o600))
	out.Reset()
	require.NoError(t, runDSLValidate(&out, single, ""), out.String())

	// 错误：诊断带文件名与文件内行号，非零退出。
	p := filepath.Join(dir, "ok", "objects", "customer.yaml")
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p, append(b, []byte("bogusTopLevelKey: 1\n")...), 0o600))
	out.Reset()
	err = runDSLValidate(&out, filepath.Join(dir, "ok"), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "错误")
	assert.Contains(t, out.String(), filepath.FromSlash("objects/customer.yaml")+":1:", out.String())

	_, err = readDSLInput(filepath.Join(dir, "missing"))
	require.Error(t, err)
	empty := filepath.Join(dir, "empty")
	require.NoError(t, os.Mkdir(empty, 0o700))
	err = runDSLValidate(&out, empty, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "没有 DSL 文件")
}

func TestDSLValidate_FeaturesAll(t *testing.T) {
	// 离线校验按全部功能（FeaturesAll）：M1 之外的 kind（Script）也接受。
	dir := t.TempDir()
	src := append(crmSource(t, "zeokeel.com"), []byte("---\n"+scriptDoc)...)
	_, err := writeDSLDir(filepath.Join(dir, "d"), src)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, runDSLValidate(&out, filepath.Join(dir, "d"), ""), out.String())
}

func TestDSLInputLocate(t *testing.T) {
	in := &dslInput{files: []dslFile{{"a.yaml", 1}, {"b.yaml", 5}, {"c.yaml", 12}}}
	for line, want := range map[int]string{1: "a.yaml:1", 4: "a.yaml:4", 5: "b.yaml:1", 11: "b.yaml:7", 30: "c.yaml:19"} {
		f, l := in.locate(line)
		assert.Equal(t, want, f+":"+strconv.Itoa(l))
	}
}

func TestDSLValidateCommand(t *testing.T) {
	dir := t.TempDir()
	_, err := writeDSLDir(filepath.Join(dir, "d"), crmSource(t, "zeokeel.com"))
	require.NoError(t, err)
	// ADR-456：命令行接受任意组名（导入兼容），不再有 --api-group。
	out, err := runCmd(t, nil, "dsl", "validate", filepath.Join(dir, "d"))
	require.NoError(t, err, out)
	assert.Contains(t, out, "校验通过")
}

func TestWriteSchemaFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "schemas")
	var out bytes.Buffer
	require.NoError(t, writeSchemaFiles(&out, dir, "corp.example.org"))
	b, err := os.ReadFile(filepath.Join(dir, "object.schema.json"))
	require.NoError(t, err)
	assert.Contains(t, string(b), "corp.example.org")
	ents, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, ents, len(dsl.AllKinds))
	assert.Contains(t, out.String(), "object.schema.json")
}

// ADR-505：离线校验同样按本应用能力的定义检查流程参数（与服务端保存时的结论一致）。
func TestDSLValidateFlowArgs(t *testing.T) {
	dir := t.TempDir()
	_, err := writeDSLDir(filepath.Join(dir, "ok"), crmSource(t, "zeokeel.com"))
	require.NoError(t, err)
	flow := `apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: zz_scan, title: 扫描客户}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: zz-scan, version: '1.0.0'}
  evaluate: {language: cel}
  schedule: {cron: '0 2 * * *'}
  do:
    - find:
        call: zeokeel:1.0.0@default
        with:
          capability: crm.customer.query
          args: {limit: 500}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ok", "workflows", "zz_scan.yaml"), []byte(flow), 0o600))
	var out bytes.Buffer
	err = runDSLValidate(&out, filepath.Join(dir, "ok"), "")
	require.Error(t, err, out.String())
	assert.Contains(t, out.String(), filepath.FromSlash("workflows/zz_scan.yaml")+":", out.String())
	assert.Contains(t, out.String(), "200", out.String())
}
