package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(s), 0o644))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// TestDSLConvert：zeokeel dsl convert --to <版本> <目录> 递归转换目录下的 DSL 文件（*.yaml、*.yml），
// 只改 apiVersion 的版本、组名保持输入中的组名，就地改写有变化的文件并打印（第 5.2.2 节、第 15 章命令表）。
func TestDSLConvert(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "application.yaml")
	obj := filepath.Join(dir, "objects", "customer.yml")
	cur := filepath.Join(dir, "roles", "sales.yaml")
	other := filepath.Join(dir, "scripts", "calc.js")
	writeFile(t, app, "apiVersion: acme.example.com/v1alpha1  # 注释\nkind: Application\nmetadata: {name: crm}\nspec: {}\n")
	writeFile(t, obj, "apiVersion: acme.example.com/v1alpha1\nkind: Object\nmetadata: {name: customer}\n---\napiVersion: acme.example.com/v1alpha1\nkind: Role\nmetadata: {name: x}\n")
	writeFile(t, cur, "apiVersion: acme.example.com/v1\nkind: Role\nmetadata: {name: sales}\n")
	writeFile(t, other, "apiVersion: acme.example.com/v1alpha1")

	out, err := runCmd(t, nil, "dsl", "convert", "--to", "v1", dir)
	require.NoError(t, err, out)
	assert.Equal(t, "apiVersion: acme.example.com/v1  # 注释\nkind: Application\nmetadata: {name: crm}\nspec: {}\n", readFile(t, app))
	assert.Equal(t, "apiVersion: acme.example.com/v1\nkind: Object\nmetadata: {name: customer}\n---\napiVersion: acme.example.com/v1\nkind: Role\nmetadata: {name: x}\n", readFile(t, obj))
	assert.Equal(t, "apiVersion: acme.example.com/v1alpha1", readFile(t, other), "非 DSL 文件不动")
	assert.Contains(t, out, "已转换 application.yaml")
	assert.Contains(t, out, "已转换 "+filepath.Join("objects", "customer.yml"))
	assert.NotContains(t, out, "sales.yaml", "无变化的文件不改写")
	assert.Contains(t, out, "共转换 2 个文件")

	// 反向转换
	out, err = runCmd(t, nil, "dsl", "convert", "--to", "v1alpha1", dir)
	require.NoError(t, err, out)
	assert.Contains(t, out, "共转换 3 个文件")
	assert.Contains(t, readFile(t, cur), "acme.example.com/v1alpha1\n")
}

// TestDSLConvertErrors：目录不存在、文件中有不受支持的版本或语法错误时报错退出，且不改写任何文件。
func TestDSLConvertErrors(t *testing.T) {
	_, err := runCmd(t, nil, "dsl", "convert", "--to", "v1", filepath.Join(t.TempDir(), "missing"))
	require.Error(t, err)

	dir := t.TempDir()
	good := filepath.Join(dir, "a.yaml")
	writeFile(t, good, "apiVersion: acme.example.com/v1alpha1\nkind: Role\nmetadata: {name: a}\n")
	writeFile(t, filepath.Join(dir, "b.yaml"), "apiVersion: acme.example.com/v0\nkind: Role\nmetadata: {name: b}\n")
	_, err = runCmd(t, nil, "dsl", "convert", "--to", "v1", dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "b.yaml")
	assert.Contains(t, readFile(t, good), "v1alpha1", "出错时不改写任何文件")
}
