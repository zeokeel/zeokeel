package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// newOpsApp 以第 6.19.1 节第 1–4 步建一个应用（status 由调用方指定；disabled 不参与 doctor 的快照检查）。
func newOpsApp(t *testing.T, d *testDeploy, key, status string) store.AppNames {
	t.Helper()
	ctx := context.Background()
	n, err := store.AppNamesFor(key)
	require.NoError(t, err)
	mig, err := pgxpool.New(ctx, d.migratorDSN)
	require.NoError(t, err)
	defer mig.Close()
	require.NoError(t, store.CreateAppRoles(ctx, mig, key))
	require.NoError(t, store.CreateAppSchemas(ctx, mig, key))
	require.NoError(t, store.GrantAppPrivileges(ctx, mig, key))
	require.NoError(t, store.MigratorTx(ctx, mig, store.MigratorTxOptions{Role: n.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return sysdb.CreateSystemTables(ctx, tx, key, time.Now())
	}))
	superExec(t, d, `INSERT INTO platform.app (id, key, name, status, created_by, created_at) VALUES ($1, $2, $2, $3, $4, now())`,
		uuid.New(), key, status, store.SystemUserID)
	return n
}

func superExec(t *testing.T, d *testDeploy, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer c.Close(ctx)
	_, err = c.Exec(ctx, sql, args...)
	require.NoError(t, err, sql)
}

func superQuery[T any](t *testing.T, d *testDeploy, sql string, args ...any) T {
	t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer c.Close(ctx)
	var v T
	require.NoError(t, c.QueryRow(ctx, sql, args...).Scan(&v), sql)
	return v
}

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// putLocalFile 写入本地附件目录并登记 files 行。
func putLocalFile(t *testing.T, d *testDeploy, n store.AppNames, app string, body []byte, status string, store_ bool) string {
	t.Helper()
	sha := hexSum(body)
	if store_ {
		ls, err := files.NewLocalStore(filepath.Join(d.dir, "files"))
		require.NoError(t, err)
		require.NoError(t, ls.Put(context.Background(), files.ObjectKey{App: app, SHA256: sha}, bytes.NewReader(body), int64(len(body))))
	}
	superExec(t, d, `INSERT INTO `+n.SysSchema+`.files (id, sha256, size, mime, name, object_id, field_id, backend, status, uploaded_by, created_at)
VALUES ($1, $2, $3, 'text/plain', 'a.txt', 'obj_x', 'fld_x', 'local', $4, $5, now())`, uuid.New(), sha, len(body), status, store.SystemUserID)
	return sha
}

// memS3 是最小的 S3 兼容端点（路径风格 PUT / GET / HEAD）。
type memS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (m *memS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		m.objects[r.URL.Path] = b
	case http.MethodGet, http.MethodHead:
		b, ok := m.objects[r.URL.Path]
		if !ok {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(b)
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// withConfig 复制部署配置并按 edit 修改，返回新配置路径。
func withConfig(t *testing.T, d *testDeploy, edit func(string) string) string {
	t.Helper()
	b, err := os.ReadFile(d.configPath)
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "zeokeel.yaml")
	require.NoError(t, os.WriteFile(p, []byte(edit(string(b))), 0o600))
	return p
}

var cliDeps = func() *deps { return &deps{environ: []string{}, defaultConfigPath: "/nonexistent"} }

// 第 13.1.1 节：files migrate --from local --to s3 逐个复制并校验哈希，files.backend 改为 s3；有失败项时非零退出。
func TestFilesMigrate_LocalToS3(t *testing.T) {
	d := sharedDeploy(t)
	key := uniqueKey("fmig")
	n := newOpsApp(t, d, key, "disabled")
	good := putLocalFile(t, d, n, key, []byte("migrate me"), "ready", true)
	lost := putLocalFile(t, d, n, key, []byte("lost before migrate"), "ready", false)

	s3 := &memS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(s3)
	defer srv.Close()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ak"), []byte("AKID\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sk"), []byte("SECRET\n"), 0o600))
	cfg := withConfig(t, d, func(s string) string {
		return strings.Replace(s, "files:\n", "files:\n  s3:\n    endpoint: "+srv.URL+"\n    region: us-east-1\n    bucket: bkt\n    prefix: p\n    force_path_style: true\n"+
			"    access_key_id_file: "+filepath.Join(dir, "ak")+"\n    secret_access_key_file: "+filepath.Join(dir, "sk")+"\n", 1)
	})

	out, err := runCmd(t, cliDeps(), "files", "migrate", "--config", cfg, "--from", "local", "--to", "s3")
	require.Error(t, err, out)
	assert.Contains(t, err.Error(), "1 个对象迁移失败")
	assert.Contains(t, out, key)
	assert.Contains(t, out, lost)
	s3.mu.Lock()
	_, ok := s3.objects["/bkt/p/apps/"+key+"/"+good[:2]+"/"+good]
	s3.mu.Unlock()
	assert.True(t, ok, "对象应复制到 S3")
	assert.Equal(t, "s3", superQuery[string](t, d, `SELECT backend FROM `+n.SysSchema+`.files WHERE sha256 = $1`, good))
	assert.Equal(t, "local", superQuery[string](t, d, `SELECT backend FROM `+n.SysSchema+`.files WHERE sha256 = $1`, lost))

	// 去掉丢失的文件后重复执行：已复制的对象跳过，成功退出。
	superExec(t, d, `DELETE FROM `+n.SysSchema+`.files WHERE sha256 = $1`, lost)
	out, err = runCmd(t, cliDeps(), "files", "migrate", "--config", cfg, "--from", "local", "--to", "s3")
	require.NoError(t, err, out)
	assert.Contains(t, out, "跳过 1")
	assert.Contains(t, out, "完成后请把配置 files.backend 切换为 s3")
}

// 第 15.5 节：doctor --after-restore 检查 ready 状态的文件在存储中都存在，缺失为错误并逐个应用列出。
func TestDoctor_AfterRestore(t *testing.T) {
	d := sharedDeploy(t)
	key := uniqueKey("drst")
	n := newOpsApp(t, d, key, "disabled")
	// 本测试故意留下存储中缺失的附件记录：结束后删除，避免影响共享部署中后续的 files migrate、doctor（-count>1）
	t.Cleanup(func() { superExec(t, d, `DELETE FROM `+n.SysSchema+`.files`) })
	putLocalFile(t, d, n, key, []byte("still here"), "ready", true)
	lost := putLocalFile(t, d, n, key, []byte("gone after restore"), "ready", false)
	putLocalFile(t, d, n, key, []byte("orphan gone"), "orphan", false)

	line := func(out string) string {
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, "附件完整性") {
				return l
			}
		}
		return ""
	}
	out, err := runCmd(t, cliDeps(), "doctor", "--config", d.configPath, "--after-restore")
	require.Error(t, err)
	assert.Contains(t, line(out), "error", out)
	assert.Contains(t, out, key+"：")
	assert.Contains(t, out, lost)

	superExec(t, d, `DELETE FROM `+n.SysSchema+`.files WHERE sha256 = $1`, lost)
	out, _ = runCmd(t, cliDeps(), "doctor", "--config", d.configPath, "--after-restore")
	assert.NotContains(t, out, key+"：", out)

	// 不带 --after-restore 时不检查。
	out, _ = runCmd(t, cliDeps(), "doctor", "--config", d.configPath)
	assert.Empty(t, line(out))
}

func writeKEKAt(t *testing.T, p string) {
	t.Helper()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	require.NoError(t, os.WriteFile(p, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600))
}

// 第 4.4 节：rotate-kek 用新 KEK（配置中版本号最大的一项）在一个事务中重新包裹全部 DEK 并更新 kek_version。
func TestRotateKEK(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()
	super, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer super.Close(ctx)
	before, err := store.ListDataKeys(ctx, super)
	require.NoError(t, err)
	t.Cleanup(func() { // 恢复共享部署的数据密钥（其他测试仍使用原配置）
		for _, k := range before { // 新连接：super 已由 defer 关闭
			superExec(t, d, `UPDATE platform.data_key SET ciphertext = $2, kek_version = $3 WHERE id = $1`, k.ID, k.Ciphertext, k.KEKVersion)
		}
	})
	dir := t.TempDir()
	newKEK := filepath.Join(dir, "kek_v2")
	writeKEKAt(t, newKEK)
	other := filepath.Join(dir, "kek_other")
	writeKEKAt(t, other)
	dual := withConfig(t, d, func(s string) string {
		return strings.Replace(s, "  kek_file: "+d.kekFile, "  kek_files:\n    - {version: 1, file: "+d.kekFile+"}\n    - {version: 2, file: "+newKEK+"}", 1)
	})

	// 新 KEK 不在配置中（前提：全部实例已滚动更新为同时含新旧版本的配置）。
	_, err = runCmd(t, cliDeps(), "rotate-kek", "--config", d.configPath, "--new-kek-file", newKEK)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "security.kek_files")
	// 新 KEK 文件与配置中最大版本的 KEK 不一致。
	_, err = runCmd(t, cliDeps(), "rotate-kek", "--config", dual, "--new-kek-file", other)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "不一致")
	after, err := store.ListDataKeys(ctx, super)
	require.NoError(t, err)
	assert.Equal(t, before, after, "失败时不修改")

	out, err := runCmd(t, cliDeps(), "rotate-kek", "--config", dual, "--new-kek-file", newKEK)
	require.NoError(t, err, out)
	assert.Contains(t, out, "已用 KEK 版本 2 重新加密")
	keys, err := store.ListDataKeys(ctx, super)
	require.NoError(t, err)
	require.Len(t, keys, len(before))
	only, err := crypto.LoadKEKRing([]crypto.KEKFile{{Version: 2, File: newKEK}})
	require.NoError(t, err)
	old, err := crypto.LoadKEKRing([]crypto.KEKFile{{Version: 1, File: d.kekFile}})
	require.NoError(t, err)
	for i, k := range keys {
		assert.Equal(t, 2, k.KEKVersion, k.ID)
		dek, err := only.OpenDataKey(crypto.DataKeyRecord{ID: k.ID, Purpose: k.Purpose, Ciphertext: k.Ciphertext, KEKVersion: k.KEKVersion})
		require.NoError(t, err, k.ID)
		want, err := old.OpenDataKey(crypto.DataKeyRecord{ID: before[i].ID, Purpose: before[i].Purpose, Ciphertext: before[i].Ciphertext, KEKVersion: before[i].KEKVersion})
		require.NoError(t, err)
		assert.Equal(t, want, dek, "DEK 本身不变")
	}

	// 只含新 KEK 的配置下 doctor 的 KEK 检查通过；重复执行无需轮换。
	only2 := withConfig(t, d, func(s string) string {
		return strings.Replace(s, "  kek_file: "+d.kekFile, "  kek_files:\n    - {version: 2, file: "+newKEK+"}", 1)
	})
	out, _ = runCmd(t, cliDeps(), "doctor", "--config", only2)
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "KEK") {
			assert.NotContains(t, l, "error", out)
		}
	}
	out, err = runCmd(t, cliDeps(), "rotate-kek", "--config", dual, "--new-kek-file", newKEK)
	require.NoError(t, err, out)
	assert.Contains(t, out, "无需轮换")
}

// 第 15.2 节：user reset-password 以 zeokeel_admin 重置密码（--password-file 或交互输入两次），清除登录失败计数并吊销会话。
func TestUserResetPassword(t *testing.T) {
	d := sharedDeploy(t)
	dir := t.TempDir()
	admin := []string{"--admin-url", d.adminURL, "--admin-db-password-file", filepath.Join(d.dir, "admin_db_pw")}
	t.Cleanup(func() { // 恢复首个管理员的密码（其他测试用它登录）
		pw := filepath.Join(dir, "restore")
		_ = os.WriteFile(pw, []byte(d.adminPass+"\n"), 0o600)
		_, _ = runCmd(t, cliDeps(), append([]string{"user", "reset-password", "admin", "--password-file", pw}, admin...)...)
	})
	userID := superQuery[string](t, d, `SELECT id::text FROM platform.users WHERE username = 'admin'`)
	superExec(t, d, `INSERT INTO platform.web_session (id_hash, user_id, auth_time, auth_methods, created_at, last_seen, expires_at)
VALUES ('reset-test', $1, now(), '{pwd}', now(), now(), now() + interval '1 hour')`, userID)
	superExec(t, d, `INSERT INTO platform.login_failure (key, count, window_start, locked_until) VALUES ('user:admin', 5, now(), now() + interval '15 minutes')
ON CONFLICT (key) DO UPDATE SET locked_until = EXCLUDED.locked_until`)
	// 账号密码登录被关闭时，重置密码同时重新打开它（所有登录方式都不可用时的兜底，ADR-423）
	superExec(t, d, `INSERT INTO platform.setting (key, value, updated_at) VALUES ('auth.password_login', 'false', now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`)

	short := filepath.Join(dir, "short")
	require.NoError(t, os.WriteFile(short, []byte("abc\n"), 0o600))
	_, err := runCmd(t, cliDeps(), append([]string{"user", "reset-password", "admin", "--password-file", short}, admin...)...)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "至少")
	_, err = runCmd(t, cliDeps(), append([]string{"user", "reset-password", "nobody", "--password-file", short}, admin...)...)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "不存在")
	_, err = runCmd(t, cliDeps(), "user", "reset-password", "admin", "--password-file", short)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--admin-url")

	pw := filepath.Join(dir, "pw")
	require.NoError(t, os.WriteFile(pw, []byte("brand-new-password-1\n"), 0o600))
	out, err := runCmd(t, cliDeps(), append([]string{"user", "reset-password", "Admin", "--password-file", pw}, admin...)...)
	require.NoError(t, err, out)
	assert.Contains(t, out, "已重置")
	hash := superQuery[string](t, d, `SELECT password_hash FROM platform.users WHERE username = 'admin'`)
	ok, err := crypto.VerifyPassword("brand-new-password-1", hash)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, 0, superQuery[int](t, d, `SELECT count(*)::int FROM platform.web_session WHERE user_id = $1`, userID))
	assert.Equal(t, 0, superQuery[int](t, d, `SELECT count(*)::int FROM platform.login_failure WHERE key = 'user:admin'`))
	assert.Equal(t, "true", superQuery[string](t, d, `SELECT value::text FROM platform.setting WHERE key = 'auth.password_login'`))
	assert.Contains(t, out, "账号密码登录")

	// 交互输入：两次不一致时报错；一致时重置。
	dd := cliDeps()
	dd.stdin = strings.NewReader("interactive-pass-22\nmismatch-pass-2222\n")
	_, err = runCmd(t, dd, append([]string{"user", "reset-password", "admin"}, admin...)...)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "不一致")
	dd = cliDeps()
	dd.stdin = strings.NewReader("interactive-pass-22\ninteractive-pass-22\n")
	_, err = runCmd(t, dd, append([]string{"user", "reset-password", "admin"}, admin...)...)
	require.NoError(t, err)
	hash = superQuery[string](t, d, `SELECT password_hash FROM platform.users WHERE username = 'admin'`)
	ok, _ = crypto.VerifyPassword("interactive-pass-22", hash)
	assert.True(t, ok)
}
