package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/store"
)

// runCmd 执行命令，返回标准输出与错误。
func runCmd(t *testing.T, d *deps, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	if d == nil {
		d = &deps{}
	}
	if d.stdout == nil {
		d.stdout = &out
	}
	if d.stderr == nil {
		d.stderr = &out
	}
	root := newRootCmd(d)
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	if b, ok := d.stdout.(*bytes.Buffer); ok {
		return b.String(), err
	}
	return "", err
}

func findCmd(t *testing.T, root *cobra.Command, path string) *cobra.Command {
	t.Helper()
	c, _, err := root.Find(strings.Fields(path))
	require.NoError(t, err, path)
	require.Equal(t, path, strings.TrimPrefix(c.CommandPath(), "zeokeel "), "命令 %s 不存在", path)
	return c
}

func TestCommandTree(t *testing.T) {
	root := newRootCmd(&deps{})
	assert.NotNil(t, root.PersistentFlags().Lookup("config"))

	flags := map[string][]string{
		"serve":               {"listen"},
		"init":                {"api-group", "admin-url", "admin-db-password-file", "admin-username", "admin-password-file", "migrator-password-file", "runtime-password-file"},
		"upgrade":             {"dry-run", "admin-url", "admin-db-password-file"},
		"doctor":              {"after-restore"},
		"version":             nil,
		"dsl validate":        {"api-group"},
		"dsl convert":         {"to"},
		"dsl schema":          {"out"},
		"dsl export":          {"out"},
		"app export":          {"out"},
		"app import":          {"key"},
		"files migrate":       {"from", "to"},
		"rotate-kek":          {"new-kek-file"},
		"user reset-password": nil,
	}
	for path, fs := range flags {
		c := findCmd(t, root, path)
		assert.NotEmpty(t, c.Short, path)
		for _, f := range fs {
			assert.NotNil(t, c.Flags().Lookup(f), "%s 缺少 --%s", path, f)
		}
	}
}

func TestVersion(t *testing.T) {
	old := [3]string{version, commit, buildTime}
	defer func() { version, commit, buildTime = old[0], old[1], old[2] }()
	version, commit, buildTime = "1.2.3", "abc1234", "2026-12-01T00:00:00Z"

	out, err := runCmd(t, nil, "version")
	require.NoError(t, err)
	for _, want := range []string{"zeokeel 1.2.3", "abc1234", "2026-12-01T00:00:00Z", "go1.", "PostgreSQL", "19", "v1alpha1", "v1"} {
		assert.Contains(t, out, want)
	}
}

func TestBuildInfo_FallsBackToDebugBuildInfo(t *testing.T) {
	old := [3]string{version, commit, buildTime}
	defer func() { version, commit, buildTime = old[0], old[1], old[2] }()
	version, commit, buildTime = "", "", ""
	bi := readBuildInfo()
	assert.NotEmpty(t, bi.Version, "未注入时从 debug.ReadBuildInfo 取得（测试中为 dev 或 (devel)）")
	assert.NotEmpty(t, bi.Commit)
	assert.NotEmpty(t, bi.BuildTime)
	assert.True(t, strings.HasPrefix(bi.GoVersion, "go"))
}

func TestValidateAPIGroup(t *testing.T) {
	ok := []string{"paas.example.com", "a.b", "x-1.example.com", strings.Repeat("a", 59) + ".com"}
	for _, s := range ok {
		assert.NoError(t, validateAPIGroup(s), s)
	}
	bad := []string{
		"", "localhost", "Paas.example.com", "paas_x.example.com", "paas.example.com.",
		".example.com", "a..com", "-a.example.com", "a-.example.com", "paas.例子.com",
		strings.Repeat("a", 60) + ".com", // 64 字符
	}
	for _, s := range bad {
		err := validateAPIGroup(s)
		assert.Error(t, err, s)
		if err != nil {
			assert.Contains(t, err.Error(), "API 组名", s)
		}
	}
}

func TestInit_Arguments(t *testing.T) {
	_, err := runCmd(t, nil, "init")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--api-group")

	_, err = runCmd(t, nil, "init", "--api-group", "Bad")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "API 组名")

	_, err = runCmd(t, &deps{environ: []string{}}, "init", "--api-group", "paas.example.com", "--admin-username", "admin")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--admin-url", "需要 zeokeel_admin 的连接地址")

	_, err = runCmd(t, &deps{environ: []string{}}, "init", "--api-group", "paas.example.com",
		"--admin-url", "postgres://zeokeel_admin:secret@localhost/zeokeel")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "不得包含密码", "--admin-url 含密码时拒绝执行（第 15.2 节）")
}

func TestAdminDBPassword(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "pw")
	require.NoError(t, os.WriteFile(f, []byte("s3cret\n"), 0o600))
	pw, err := adminDBPassword(f, nil, nil, io.Discard, false)
	require.NoError(t, err)
	assert.Equal(t, "s3cret", pw)

	pw, err = adminDBPassword("", nil, bufio.NewReader(strings.NewReader("typed\n")), io.Discard, true)
	require.NoError(t, err)
	assert.Equal(t, "typed", pw, "省略密码文件时交互输入")

	_, err = adminDBPassword("", nil, bufio.NewReader(strings.NewReader("")), io.Discard, false)
	require.Error(t, err, "非交互环境报错")
	assert.Contains(t, err.Error(), "--admin-db-password-file")
}

func TestConnConfigWithPassword(t *testing.T) {
	c, err := adminConnConfig("postgres://zeokeel_admin@localhost:5432/zeokeel?sslmode=disable", "p@ss")
	require.NoError(t, err)
	assert.Equal(t, "p@ss", c.Password)
	assert.Equal(t, "zeokeel_admin", c.User)
	_, err = adminConnConfig("postgres://zeokeel_admin:x@localhost/zeokeel", "p")
	require.Error(t, err)
}

func TestValidateAppKey(t *testing.T) {
	for _, s := range []string{"crm", "oa", "a1", strings.Repeat("a", 24)} {
		assert.NoError(t, validateAppKey(s), s)
	}
	for _, s := range []string{"", "a", "1crm", "Crm", "crm_x", strings.Repeat("a", 25), "platform", "zeokeel", "sys", "bi"} {
		assert.Error(t, validateAppKey(s), s)
	}
}

func TestOtherCommands_ArgumentValidation(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"dsl", "validate"}, "目录"},
		{[]string{"dsl", "validate", "d", "--api-group", "X"}, "API 组名"},
		{[]string{"dsl", "convert", "d"}, "--to"},
		{[]string{"dsl", "convert", "d", "--to", "v9"}, "不支持的 DSL 版本"},
		{[]string{"dsl", "convert", "--to", "v1"}, "目录"},
		{[]string{"dsl", "schema"}, "--out"},
		{[]string{"dsl", "export", "crm"}, "--out"},
		{[]string{"dsl", "export", "Bad", "--out", "o"}, "应用 key"},
		{[]string{"app", "export", "crm"}, "--out"},
		{[]string{"app", "export", "--out", "f"}, "<key>"},
		{[]string{"app", "import"}, "文件"},
		{[]string{"app", "import", "f", "--key", "platform"}, "保留名"},
		{[]string{"files", "migrate", "--from", "local"}, "--to"},
		{[]string{"files", "migrate", "--from", "local", "--to", "ftp"}, "local 或 s3"},
		{[]string{"files", "migrate", "--from", "s3", "--to", "s3"}, "不能相同"},
		{[]string{"rotate-kek"}, "--new-kek-file"},
		{[]string{"user", "reset-password"}, "用户名"},
		{[]string{"user", "reset-password", "a", "b"}, "用户名"},
		{[]string{"version", "extra"}, "不接受参数"},
		{[]string{"serve", "--nope"}, "参数错误"},
	}
	for _, c := range cases {
		_, err := runCmd(t, nil, c.args...)
		require.Error(t, err, c.args)
		assert.Contains(t, err.Error(), c.want, c.args)
		assert.NotContains(t, err.Error(), "尚未实现", c.args)
	}
}

// upgrade 已实现：连接前读取 zeokeel_admin 密码文件，文件不存在时报错（不再返回 "尚未实现"）。
func TestUpgrade_ReadsAdminPasswordFile(t *testing.T) {
	_, err := runCmd(t, nil, "upgrade", "--dry-run", "--admin-url", "postgres://zeokeel_admin@localhost/zeokeel",
		"--admin-db-password-file", filepath.Join(t.TempDir(), "missing"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "zeokeel_admin 密码文件")
	assert.NotContains(t, err.Error(), "尚未实现")
}

func TestExecute_PrintsErrorAndExitCode(t *testing.T) {
	var out, errOut bytes.Buffer
	code := execute(context.Background(), &deps{stdout: &out, stderr: &errOut}, []string{"init"})
	assert.Equal(t, 1, code)
	assert.Contains(t, errOut.String(), "错误：")
	code = execute(context.Background(), &deps{stdout: &out, stderr: &errOut}, []string{"version"})
	assert.Equal(t, 0, code)
}

func TestMainDeps_UsesProductionHooks(t *testing.T) {
	h := mainDeps().hooks
	for name, step := range map[string]serveStep{
		"openDatabase": h.openDatabase, "loadKeys": h.loadKeys, "registerInstance": h.registerInstance,
		"loadSnapshots": h.loadSnapshots, "buildRegistry": h.buildRegistry, "startListener": h.startListener,
		"startWorkers": h.startWorkers, "mountRoutes": h.mountRoutes,
	} {
		assert.NotNil(t, step, name)
	}
}

func TestMissingPlatformDataKeys(t *testing.T) {
	assert.Equal(t, []string{"dek_platform_hmac", "dek_platform_secrets"}, missingPlatformDataKeys(nil))
	assert.Empty(t, missingPlatformDataKeys([]store.DataKey{{ID: "dek_platform_hmac"}, {ID: "dek_platform_secrets"}, {ID: "dek_app_crm"}}))
	assert.Equal(t, []string{"dek_platform_secrets"}, missingPlatformDataKeys([]store.DataKey{{ID: "dek_platform_hmac"}}))
}

func TestUpgrade_AdminConnFlags(t *testing.T) {
	_, err := runCmd(t, nil, "upgrade")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--admin-url")

	_, err = runCmd(t, nil, "upgrade", "--admin-url", "postgres://zeokeel_admin:secret@localhost/zeokeel")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "不得包含密码")
}
