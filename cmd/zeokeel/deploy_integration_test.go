package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	mrand "math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/brand"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/test/pgtest"
)

// testDeploy 是本测试进程共用的、经 zeokeel init 初始化的部署（平台角色是集群级对象，只能初始化一次）。
type testDeploy struct {
	dir         string
	configPath  string
	kekFile     string
	superDSN    string // 超级用户，连接 zeokeel 库
	adminURL    string // zeokeel_admin
	adminUser   string
	adminPass   string
	runtimeDSN  string
	migratorDSN string
	initOut     string
}

const testAdminDBPassword = "cmd-test-admin-db"

// testAPIGroup 是 init 写入的组名（ADR-456：品牌固定）。
var testAPIGroup = brand.APIGroup

var (
	deployOnce sync.Once
	deploy     *testDeploy
	deployErr  error
)

// writeKEK 写入随机 KEK 文件（Base64 的 32 字节）。
func writeKEK(t testing.TB, dir string) string {
	t.Helper()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	p := filepath.Join(dir, "kek")
	require.NoError(t, os.WriteFile(p, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600))
	return p
}

func dsnFor(super, user, password string) string {
	u, _ := url.Parse(super)
	u.User = url.UserPassword(user, password)
	if password == "" {
		u.User = url.User(user)
	}
	u.Path = "/zeokeel"
	return u.String()
}

// deployConfig 生成连接测试部署的配置文件内容。
func deployConfig(super, dir, kek string) string {
	ru, _ := url.Parse(dsnFor(super, store.RoleRuntime, ""))
	ru.User = url.User(store.RoleRuntime)
	mu, _ := url.Parse(dsnFor(super, store.RoleMigrator, ""))
	mu.User = url.User(store.RoleMigrator)
	return `
server:
  listen: "127.0.0.1:0"
  public_url: "http://zeokeel.test"
  shutdown_timeout: 2s
database:
  url: "` + ru.String() + `"
  runtime_password_file: ` + filepath.Join(dir, "runtime_pw") + `
  migrator_url: "` + mu.String() + `"
  migrator_password_file: ` + filepath.Join(dir, "migrator_pw") + `
security:
  kek_file: ` + kek + `
files:
  local:
    dir: ` + filepath.Join(dir, "files") + `
observability:
  log_level: debug
`
}

// sharedDeploy 返回本进程共用的部署：PrepareCluster（超级用户）后执行真实的 zeokeel init 命令。
// runSuffix 返回 6 位十六进制的随机后缀（应用 key 只允许小写字母与数字，最长 24 位）。
func runSuffix() string { return fmt.Sprintf("%06x", mrand.Uint32()&0xffffff) }

// uniqueKey 返回共享部署中每次运行唯一的应用 key（prefix + 随机后缀）：已删除应用的 key 不可复用，
// 固定 key 的测试不能 -count>1。
func uniqueKey(prefix string) string { return prefix + runSuffix() }

func sharedDeploy(t *testing.T) *testDeploy {
	t.Helper()
	if testing.Short() {
		t.Skip("集成测试")
	}
	super := pgtest.SuperuserDSN(t)
	deployOnce.Do(func() {
		deploy, deployErr = newDeploy(t, super)
	})
	require.NoError(t, deployErr)
	return deploy
}

func newDeploy(t *testing.T, super string) (*testDeploy, error) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, super)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	if err := store.PrepareCluster(ctx, conn, store.PrepareOptions{AdminPassword: testAdminDBPassword}); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "zeokeel-cmd-test-")
	if err != nil {
		return nil, err
	}
	d := &testDeploy{dir: dir, superDSN: dsnFor(super, "", ""), adminUser: "Admin", adminPass: "correct-horse-battery"}
	su, _ := url.Parse(super)
	su.Path = "/zeokeel"
	d.superDSN = su.String()
	d.adminURL = dsnFor(super, store.RoleAdmin, "")
	d.kekFile = writeKEK(t, dir)
	d.configPath = filepath.Join(dir, "zeokeel.yaml")
	if err := os.WriteFile(d.configPath, []byte(deployConfig(super, dir, d.kekFile)), 0o600); err != nil {
		return nil, err
	}
	dbpwFile := filepath.Join(dir, "admin_db_pw")
	if err := os.WriteFile(dbpwFile, []byte(testAdminDBPassword+"\n"), 0o600); err != nil {
		return nil, err
	}
	pwFile := filepath.Join(dir, "admin_pw")
	if err := os.WriteFile(pwFile, []byte(d.adminPass+"\n"), 0o600); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	dp := &deps{stdout: &out, stderr: &out, defaultConfigPath: "/nonexistent/zeokeel.yaml", environ: []string{}}
	root := newRootCmd(dp)
	root.SetArgs([]string{"init", "--config", d.configPath,
		"--admin-url", d.adminURL, "--admin-db-password-file", dbpwFile, "--admin-username", d.adminUser, "--admin-password-file", pwFile,
		"--migrator-password-file", filepath.Join(dir, "migrator_pw"),
		"--runtime-password-file", filepath.Join(dir, "runtime_pw")})
	if err := root.ExecuteContext(ctx); err != nil {
		return nil, err
	}
	d.initOut = out.String()
	rpw, err := os.ReadFile(filepath.Join(dir, "runtime_pw"))
	if err != nil {
		return nil, err
	}
	mpw, err := os.ReadFile(filepath.Join(dir, "migrator_pw"))
	if err != nil {
		return nil, err
	}
	d.runtimeDSN = dsnFor(super, store.RoleRuntime, string(bytes.TrimSpace(rpw)))
	d.migratorDSN = dsnFor(super, store.RoleMigrator, string(bytes.TrimSpace(mpw)))
	return d, nil
}
