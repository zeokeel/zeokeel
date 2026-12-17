package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

func TestInit_CreatesDeployment(t *testing.T) {
	d := sharedDeploy(t)
	ctx := context.Background()

	// 第 7 步：密码写入文件（0600），终端不输出密码。
	for _, f := range []string{"runtime_pw", "migrator_pw"} {
		st, err := os.Stat(filepath.Join(d.dir, f))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), st.Mode().Perm(), f)
		pw, _ := os.ReadFile(filepath.Join(d.dir, f))
		assert.NotContains(t, d.initOut, string(pw))
	}
	assert.Contains(t, d.initOut, "初始化完成")

	// runtime 能以写入的密码登录。
	rt, err := pgx.Connect(ctx, d.runtimeDSN)
	require.NoError(t, err)
	defer rt.Close(ctx)

	super, err := pgx.Connect(ctx, d.superDSN)
	require.NoError(t, err)
	defer super.Close(ctx)

	// 设置：api_group。
	g, err := store.GetSettingString(ctx, super, store.SettingAPIGroup)
	require.NoError(t, err)
	assert.Equal(t, testAPIGroup, g)

	// 数据密钥：dek_platform_hmac 与签名私钥使用的 DEK，均能用配置中的 KEK 解密。
	keys, err := store.ListDataKeys(ctx, super)
	require.NoError(t, err)
	ids := map[string]bool{}
	ring, err := crypto.LoadKEKRing([]crypto.KEKFile{{Version: 1, File: d.kekFile}})
	require.NoError(t, err)
	for _, k := range keys {
		ids[k.ID] = true
		_, err := ring.OpenDataKey(crypto.DataKeyRecord{ID: k.ID, Purpose: k.Purpose, Ciphertext: k.Ciphertext, KEKVersion: k.KEKVersion})
		assert.NoError(t, err, k.ID)
	}
	assert.True(t, ids[crypto.PlatformHMACKeyID])
	assert.True(t, ids[dekPlatformSecrets])

	// 令牌签名密钥（active）与首方客户端 web-console。
	var n int
	require.NoError(t, super.QueryRow(ctx, `SELECT count(*) FROM platform.signing_key WHERE status = 'active'`).Scan(&n))
	assert.Equal(t, 1, n)
	require.NoError(t, super.QueryRow(ctx, `SELECT count(*) FROM platform.oauth_client WHERE id = 'web-console'`).Scan(&n))
	assert.Equal(t, 1, n)

	// 首个管理员：用户名转小写，密码 argon2id，拥有 platform_admin。
	var hash string
	require.NoError(t, super.QueryRow(ctx, `SELECT password_hash FROM platform.users WHERE username = 'admin'`).Scan(&hash))
	ok, err := crypto.VerifyPassword(d.adminPass, hash)
	require.NoError(t, err)
	assert.True(t, ok)

	// 同集群单部署：再次 init 被拒绝。
	_, err = runCmd(t, &deps{environ: []string{}, defaultConfigPath: "/nonexistent"}, "init", "--config", d.configPath,
		"--api-group", testAPIGroup, "--admin-url", d.adminURL, "--admin-db-password-file", filepath.Join(d.dir, "admin_db_pw"), "--admin-username", "x",
		"--admin-password-file", filepath.Join(d.dir, "admin_pw"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "已存在 zeokeel 部署")
}

func TestInit_PrintsPasswordsWhenNoFiles(t *testing.T) {
	// 不指定密码文件时输出到终端（只显示一次）。用独立的 writer 验证格式，不连接数据库。
	var b strings.Builder
	printPasswords(&b, initPasswords{Migrator: "m-secret", Runtime: "r-secret"}, "", "")
	assert.Contains(t, b.String(), "zeokeel_migrator")
	assert.Contains(t, b.String(), "m-secret")
	assert.Contains(t, b.String(), "r-secret")
}
